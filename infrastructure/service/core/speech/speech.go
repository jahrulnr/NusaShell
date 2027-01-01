// Package corespeech is the text-to-speech family: the /audio/speech
// surface OpenAI, OpenRouter, and compatible hosts share, and Gemini's
// generateContent with audio output. The surface follows the provider's
// API family.
package corespeech

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// geminiVoice is the prebuilt voice a Gemini speech model reads with
// when the call names none — the surface requires one.
const geminiVoice = "Kore"

// openAIVoice is OpenAI's default for the same reason.
const openAIVoice = "alloy"

type Service struct{ c *coremedia.Client }

func New(c *coremedia.Client) *Service { return &Service{c: c} }

func (s *Service) Speak(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.SpeechRequest) (dservice.Media, error) {
	if strings.TrimSpace(req.Text) == "" {
		return dservice.Media{}, apperror.New(400, "speech needs text to read", nil)
	}
	limit := wire.MaxAttachmentBytes(enum.ModalityAudio)
	family := prov.APIFamily()
	switch family {
	case enum.APIAnthropic:
		return dservice.Media{}, apperror.New(400, "this provider's API has no speech surface", nil)
	case enum.APIGemini:
		voice := req.Voice
		if voice == "" {
			voice = geminiVoice
		}
		text := req.Text
		if req.Instructions != "" {
			// The surface reads delivery guidance from the prompt itself.
			text = req.Instructions + ": " + req.Text
		}
		body, err := coremedia.JSON(map[string]any{
			"contents": []any{map[string]any{"role": "user", "parts": []coremedia.GeminiPart{{Text: text}}}},
			"generationConfig": map[string]any{
				"responseModalities": []string{"AUDIO"},
				"speechConfig": map[string]any{
					"voiceConfig": map[string]any{"prebuiltVoiceConfig": map[string]string{"voiceName": voice}},
				},
			},
		})
		if err != nil {
			return dservice.Media{}, err
		}
		resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
			Method: http.MethodPost, Path: coremedia.GeminiURL(prov, model.ID(), "generateContent"),
			Body: body, ContentType: "application/json", Family: enum.APIGemini, Limit: limit * 4 / 3, Log: "speech",
		})
		if err != nil {
			return dservice.Media{}, err
		}
		parts, said, err := coremedia.DecodeGemini(resp.Body)
		if err != nil {
			return dservice.Media{}, err
		}
		for _, p := range parts {
			if p.InlineData == nil || !strings.HasPrefix(p.InlineData.MIMEType, "audio/") {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(p.InlineData.Data)
			if err != nil {
				return dservice.Media{}, apperror.New(502, "provider answered undecodable audio", err)
			}
			if coremedia.IsPCM(p.InlineData.MIMEType) {
				return dservice.Media{MediaType: "audio/wav", Data: coremedia.WAV(raw, coremedia.PCMRate(p.InlineData.MIMEType), 1)}, nil
			}
			return dservice.Media{MediaType: coremedia.MediaType(p.InlineData.MIMEType, raw), Data: raw}, nil
		}
		if said != "" {
			return dservice.Media{}, apperror.New(502, "the model answered with text instead of speech", nil)
		}
		return dservice.Media{}, apperror.New(502, "the provider answered no audio", nil)
	}

	if enum.Mistral.MatchesEndpoint(prov.Endpoint()) {
		// Mistral names the voice voice_id, takes no delivery or speed
		// setting, and answers JSON with base64 audio rather than the
		// bytes themselves.
		if req.Instructions != "" || req.Speed != nil {
			return dservice.Media{}, apperror.New(400, "Mistral speech takes a voice, but no delivery or speed setting", nil)
		}
		fields := map[string]any{"model": model.ID(), "input": req.Text, "response_format": "mp3"}
		if req.Voice != "" {
			fields["voice_id"] = req.Voice
		}
		body, err := coremedia.JSON(fields)
		if err != nil {
			return dservice.Media{}, err
		}
		resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
			Method: http.MethodPost, Path: "audio/speech", Body: body, ContentType: "application/json",
			Family: family, Limit: limit*4/3 + 1<<10, Log: "speech",
		})
		if err != nil {
			return dservice.Media{}, err
		}
		if err := coremedia.EnvelopeError(resp.Body); err != nil {
			return dservice.Media{}, err
		}
		var answer struct {
			AudioData string `json:"audio_data"`
		}
		if err := json.Unmarshal(resp.Body, &answer); err != nil {
			return dservice.Media{}, apperror.New(502, "provider answered undecodable audio data", err)
		}
		data := answer.AudioData
		if i := strings.Index(data, ","); strings.HasPrefix(data, "data:") && i >= 0 {
			data = data[i+1:]
		}
		audio, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return dservice.Media{}, apperror.New(502, "provider answered undecodable audio data", err)
		}
		if len(audio) == 0 {
			return dservice.Media{}, apperror.New(502, "the provider answered no audio", nil)
		}
		mt := coremedia.MediaType("", audio)
		if !strings.HasPrefix(mt, "audio/") {
			mt = "audio/mpeg"
		}
		return dservice.Media{MediaType: mt, Data: audio}, nil
	}

	voice := req.Voice
	if voice == "" && enum.OpenAI.MatchesEndpoint(prov.Endpoint()) {
		voice = openAIVoice
	}
	// Local servers (llama.cpp) answer only in wav/pcm, and a text-speech
	// model's speech leg is usually one; everything else keeps the mp3 ask.
	format := "mp3"
	if model.ModelType() == enum.ModelTypeTextSpeech || model.OptionalContent()["speech.format"] == "wav" {
		format = "wav"
	}
	body, err := coremedia.JSON(struct {
		Model          string   `json:"model"`
		Input          string   `json:"input"`
		Voice          string   `json:"voice,omitempty"`
		Instructions   string   `json:"instructions,omitempty"`
		Speed          *float64 `json:"speed,omitempty"`
		ResponseFormat string   `json:"response_format"`
	}{model.ID(), req.Text, voice, req.Instructions, req.Speed, format})
	if err != nil {
		return dservice.Media{}, err
	}
	resp, err := s.c.Do(ctx, prov, key, coremedia.Request{
		Method: http.MethodPost, Path: "audio/speech", Body: body, ContentType: "application/json",
		Family: family, Limit: limit, Log: "speech",
	})
	if err != nil {
		return dservice.Media{}, err
	}
	declared := resp.Header.Get("Content-Type")
	if strings.Contains(declared, "json") {
		// An error dressed as success, or a host that wraps the audio.
		if err := coremedia.EnvelopeError(resp.Body); err != nil {
			return dservice.Media{}, err
		}
		return dservice.Media{}, apperror.New(502, "the provider answered no audio", nil)
	}
	if coremedia.IsPCM(declared) {
		return dservice.Media{MediaType: "audio/wav", Data: coremedia.WAV(resp.Body, coremedia.PCMRate(declared), 1)}, nil
	}
	if len(resp.Body) == 0 {
		return dservice.Media{}, apperror.New(502, "the provider answered no audio", nil)
	}
	mt := coremedia.MediaType(declared, resp.Body)
	if !strings.HasPrefix(mt, "audio/") {
		mt = "audio/mpeg" // asked for mp3; a bare octet-stream is that
	}
	return dservice.Media{MediaType: mt, Data: resp.Body}, nil
}
