// Package coremusic is the music-generation family: Gemini's
// generateContent with an audio response modality, and the
// OpenAI-compatible chat completions stream the OpenRouter music
// cookbook documents. The surface follows the provider's API family;
// families with no music surface refuse.
package coremusic

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/media"
	coreaudio "github.com/jahrulnr/nusashell/infrastructure/service/core/audio"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

type Service struct{ c *coremedia.Client }

func New(c *coremedia.Client) *Service { return &Service{c: c} }

func (s *Service) Generate(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.MusicRequest) (dservice.MusicResult, error) {
	if strings.TrimSpace(req.Prompt) == "" && strings.TrimSpace(req.Lyrics) == "" {
		return dservice.MusicResult{}, apperror.New(400, "music needs a prompt or lyrics", nil)
	}
	if !model.HasAudioOutput() {
		return dservice.MusicResult{}, apperror.New(400, fmt.Sprintf("the model %s does not declare audio output", model.ID()), nil)
	}
	limit := wire.MaxAttachmentBytes(enum.ModalityAudio)
	switch prov.APIFamily() {
	case enum.APIAnthropic:
		return dservice.MusicResult{}, apperror.New(400, "this provider's API has no music generation", nil)
	case enum.APIGemini:
		return s.gemini(ctx, prov, key, model, req, limit)
	default:
		return s.chat(ctx, prov, key, model, req, limit)
	}
}

// promptText folds the request into the one text every music surface
// reads: the prompt, then the lyrics, then the duration target. Neither
// surface carries separate lyrics or length fields — both ride in the
// prompt, the way the provider docs steer them.
func promptText(req dservice.MusicRequest) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(req.Prompt))
	if lyrics := strings.TrimSpace(req.Lyrics); lyrics != "" {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("Lyrics:\n" + lyrics)
	}
	if req.DurationSeconds > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "Target duration: %d seconds.", req.DurationSeconds)
	}
	return b.String()
}

// referenceType names the picture's media type, sniffed when the caller
// left it empty.
func referenceType(req dservice.MusicRequest) string {
	if req.ReferenceMediaType != "" {
		return req.ReferenceMediaType
	}
	return coremedia.MediaType("", req.ReferenceImage)
}

// gemini is the generateContent surface: one text part (plus an
// inline_data image when the call carries a reference), an AUDIO+TEXT
// response modality, and the audio back as base64 inlineData parts.
// A blocked prompt or a finish that produced no audio is an error —
// the surface reports blocks inside a 200.
func (s *Service) gemini(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.MusicRequest, limit int64) (dservice.MusicResult, error) {
	parts := []any{map[string]any{"text": promptText(req)}}
	if len(req.ReferenceImage) > 0 {
		parts = append(parts, map[string]any{"inline_data": map[string]any{
			"mime_type": referenceType(req),
			"data":      base64.StdEncoding.EncodeToString(req.ReferenceImage),
		}})
	}
	body, err := coremedia.JSON(map[string]any{
		"contents":         []any{map[string]any{"role": "user", "parts": parts}},
		"generationConfig": map[string]any{"responseModalities": []string{"AUDIO", "TEXT"}},
	})
	if err != nil {
		return dservice.MusicResult{}, err
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: coremedia.GeminiURL(prov, model.ID(), "generateContent"),
		Body: body, ContentType: "application/json", Family: enum.APIGemini, Limit: limit * 4 / 3, Log: "music",
	})
	if err != nil {
		return dservice.MusicResult{}, err
	}
	out, _, err := coremedia.DecodeGemini(resp.Body)
	if err != nil {
		return dservice.MusicResult{}, err
	}
	var audio []byte
	declared := ""
	for _, p := range out {
		if p.InlineData == nil || !strings.HasPrefix(p.InlineData.MIMEType, "audio/") {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
		if err != nil {
			return dservice.MusicResult{}, apperror.New(502, "provider answered undecodable audio", err)
		}
		audio = append(audio, raw...)
		if declared == "" {
			declared = p.InlineData.MIMEType
		}
	}
	if len(audio) == 0 {
		return dservice.MusicResult{}, apperror.New(502, "the provider answered no audio", nil)
	}
	return dservice.MusicResult{Audio: audio, MediaType: coremedia.MediaType(declared, audio)}, nil
}

// chatChunk is the slice of a chat.completion.chunk the music stream
// reads: the audio deltas, and an error envelope a stream can carry
// mid-flight.
type chatChunk struct {
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Choices []struct {
		Delta struct {
			Audio struct {
				Data string `json:"data"`
			} `json:"audio"`
		} `json:"delta"`
	} `json:"choices"`
}

// chat is the OpenAI-compatible surface the OpenRouter music cookbook
// documents: modalities ["audio","text"], stream true, and no audio
// parameter — music models may reject voice/format. The audio arrives
// as base64 delta.audio.data chunks; a host that answers a unary
// completion instead carries it as message.audio.data.
func (s *Service) chat(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.MusicRequest, limit int64) (dservice.MusicResult, error) {
	var content any = promptText(req)
	if len(req.ReferenceImage) > 0 {
		content = []any{
			map[string]any{"type": "text", "text": promptText(req)},
			map[string]any{"type": "image_url", "image_url": map[string]any{
				"url": "data:" + referenceType(req) + ";base64," + base64.StdEncoding.EncodeToString(req.ReferenceImage),
			}},
		}
	}
	body, err := coremedia.JSON(map[string]any{
		"model":      model.ID(),
		"modalities": []string{"audio", "text"},
		"stream":     true,
		"messages":   []any{map[string]any{"role": "user", "content": content}},
	})
	if err != nil {
		return dservice.MusicResult{}, err
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: "chat/completions", Body: body, ContentType: "application/json",
		Family: enum.APIOpenAI, Limit: limit * 2, Log: "music",
	})
	if err != nil {
		return dservice.MusicResult{}, err
	}
	if err := coremedia.EnvelopeError(resp.Body); err != nil {
		return dservice.MusicResult{}, err
	}
	// The audio arrives as base64 delta.audio.data chunks on the stream;
	// a host that answers a unary completion instead carries it as
	// message.audio.data.
	var chunks []string
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		var msg struct {
			Choices []struct {
				Message struct {
					Audio struct {
						Data string `json:"data"`
					} `json:"audio"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(resp.Body, &msg); err != nil {
			return dservice.MusicResult{}, apperror.New(502, "the provider answered no audio stream", err)
		}
		if len(msg.Choices) > 0 && msg.Choices[0].Message.Audio.Data != "" {
			chunks = append(chunks, msg.Choices[0].Message.Audio.Data)
		}
	} else {
		scanner := wire.ScanSSE(bytes.NewReader(resp.Body))
		for scanner.Scan() {
			data := wire.SSEData(scanner.Bytes())
			if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
				continue
			}
			var chunk chatChunk
			if err := json.Unmarshal(data, &chunk); err != nil {
				return dservice.MusicResult{}, apperror.New(502, "malformed upstream stream", err)
			}
			if chunk.Error != nil {
				return dservice.MusicResult{}, apperror.New(502, "the provider ended the stream with an error: "+chunk.Error.Message, nil)
			}
			for _, c := range chunk.Choices {
				if c.Delta.Audio.Data != "" {
					chunks = append(chunks, c.Delta.Audio.Data)
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return dservice.MusicResult{}, apperror.New(502, "could not read the audio stream", err)
		}
	}
	raw, err := coreaudio.DecodeChunks(chunks)
	if err != nil {
		return dservice.MusicResult{}, err
	}
	if len(raw) == 0 {
		return dservice.MusicResult{}, apperror.New(502, "the provider answered no audio", nil)
	}
	mt := media.SniffMediaType(raw, "")
	switch mt {
	case "audio/wave", "audio/x-wav", "audio/vnd.wave":
		mt = "audio/wav"
	}
	return dservice.MusicResult{Audio: raw, MediaType: mt}, nil
}
