package coremusic

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
)

var (
	mp3 = []byte("ID3\x04\x00\x00\x00\x00\x00\x00audio")
	wav = []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x44\xac\x00\x00\x88\x58\x01\x00\x02\x00\x10\x00data\x00\x00\x00\x00")
)

func provider(t *testing.T, endpoint string, style enum.Style) *aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider("p", "", endpoint, style)
	if err != nil {
		t.Fatal(err)
	}
	p.SetCredential(valueobject.NewAPIKeyCredential("k"))
	return &p
}

// musicModel declares the audio output the adapter requires.
func musicModel(id string) entity.Model {
	m, _ := entity.NewModel(id)
	m.SetModelType(enum.ModelTypeMusic)
	m.SetInputModalities([]enum.Modality{enum.ModalityText, enum.ModalityImage})
	m.SetOutputModalities([]enum.Modality{enum.ModalityText, enum.ModalityAudio})
	return m
}

func status(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	return apperror.As(err).StatusCode()
}

// The Gemini surface: generateContent with an AUDIO+TEXT response
// modality, the prompt as text, a reference image as inline_data, and
// the track collected from every audio inlineData part.
func TestGeminiMusicRequestAndDecode(t *testing.T) {
	var gotPath, gotKey string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey = r.URL.Path, r.Header.Get("x-goog-api-key")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("bad request body: %v", err)
		}
		// Interleaved lyrics text and the audio part, as the docs warn.
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[
			{"text":"[Verse]\nla la"},
			{"inlineData":{"mimeType":"audio/mpeg","data":"`+base64.StdEncoding.EncodeToString(mp3[:5])+`"}},
			{"inlineData":{"mimeType":"audio/mpeg","data":"`+base64.StdEncoding.EncodeToString(mp3[5:])+`"}}
		]}}]}`)
	}))
	defer srv.Close()

	got, err := New(coremedia.New(coremedia.Options{})).Generate(context.Background(),
		provider(t, srv.URL+"/v1beta", enum.StyleGenerateContent), "k", musicModel("lyria-3.5"),
		dservice.MusicRequest{
			Prompt: "lo-fi beat", Lyrics: "[Verse]\nla la", DurationSeconds: 30,
			ReferenceImage: []byte("PNG"), ReferenceMediaType: "image/png",
		})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1beta/models/lyria-3.5:generateContent" || gotKey != "k" {
		t.Fatalf("path %q key %q", gotPath, gotKey)
	}
	cfg, _ := gotBody["generationConfig"].(map[string]any)
	if !reflect.DeepEqual(cfg["responseModalities"], []any{"AUDIO", "TEXT"}) {
		t.Fatalf("responseModalities = %v", cfg["responseModalities"])
	}
	contents, _ := gotBody["contents"].([]any)
	parts, _ := contents[0].(map[string]any)["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("parts = %v", parts)
	}
	text, _ := parts[0].(map[string]any)["text"].(string)
	for _, want := range []string{"lo-fi beat", "Lyrics:\n[Verse]\nla la", "Target duration: 30 seconds."} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt text missing %q: %q", want, text)
		}
	}
	inline, _ := parts[1].(map[string]any)["inline_data"].(map[string]any)
	if inline["mime_type"] != "image/png" || inline["data"] != base64.StdEncoding.EncodeToString([]byte("PNG")) {
		t.Fatalf("inline_data = %v", inline)
	}
	if !bytes.Equal(got.Audio, mp3) || got.MediaType != "audio/mpeg" {
		t.Fatalf("got %s % x", got.MediaType, got.Audio)
	}
}

// A safety block arrives inside a 200: the block reason is the error,
// never empty audio.
func TestGeminiMusicBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT","blockReasonMessage":"no"}}`)
	}))
	defer srv.Close()
	_, err := New(coremedia.New(coremedia.Options{})).Generate(context.Background(),
		provider(t, srv.URL+"/v1beta", enum.StyleGenerateContent), "k", musicModel("lyria-3.5"),
		dservice.MusicRequest{Prompt: "cover a song"})
	if status(t, err) != 400 || !strings.Contains(err.Error(), "PROHIBITED_CONTENT") {
		t.Fatalf("err = %v", err)
	}
}

// Text-only answers — lyrics with no track — are a failure, not a result.
func TestGeminiMusicNoAudio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"[Verse]"}]},"finishReason":"STOP"}]}`)
	}))
	defer srv.Close()
	_, err := New(coremedia.New(coremedia.Options{})).Generate(context.Background(),
		provider(t, srv.URL+"/v1beta", enum.StyleGenerateContent), "k", musicModel("lyria-3.5"),
		dservice.MusicRequest{Prompt: "a song"})
	if status(t, err) != 502 {
		t.Fatalf("err = %v", err)
	}
}

// The OpenRouter surface: chat completions with modalities
// ["audio","text"], stream true, and no audio parameter — music models
// may reject voice/format. The track arrives as base64 SSE deltas.
func TestChatMusicStreamsAudio(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("bad request body: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		full := base64.StdEncoding.EncodeToString(wav)
		split := len(full)/2 + 1
		for _, frag := range []string{full[:split], full[split:]} {
			chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
				"delta": map[string]any{"audio": map[string]any{"data": frag}},
			}}})
			_, _ = io.WriteString(w, "data: "+string(chunk)+"\n\n")
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	got, err := New(coremedia.New(coremedia.Options{})).Generate(context.Background(),
		provider(t, srv.URL+"/api/v1", enum.StyleResponses), "k", musicModel("google/lyria-3-clip-preview"),
		dservice.MusicRequest{Prompt: "chiptune loop", Lyrics: "na na", DurationSeconds: 30})
	if err != nil {
		t.Fatal(err)
	}
	if gotBody["model"] != "google/lyria-3-clip-preview" || gotBody["stream"] != true {
		t.Fatalf("body = %v", gotBody)
	}
	if !reflect.DeepEqual(gotBody["modalities"], []any{"audio", "text"}) {
		t.Fatalf("modalities = %v", gotBody["modalities"])
	}
	if _, sent := gotBody["audio"]; sent {
		t.Fatalf("an audio parameter was sent: %v", gotBody["audio"])
	}
	msgs, _ := gotBody["messages"].([]any)
	content, _ := msgs[0].(map[string]any)["content"].(string)
	for _, want := range []string{"chiptune loop", "Lyrics:\nna na", "Target duration: 30 seconds."} {
		if !strings.Contains(content, want) {
			t.Errorf("prompt missing %q: %q", want, content)
		}
	}
	if !bytes.Equal(got.Audio, wav) || got.MediaType != "audio/wav" {
		t.Fatalf("got %s % x", got.MediaType, got.Audio)
	}
}

// A reference image rides as an image_url content part beside the text.
func TestChatMusicReferenceImage(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
			"delta": map[string]any{"audio": map[string]any{"data": base64.StdEncoding.EncodeToString(mp3)}},
		}}})
		_, _ = io.WriteString(w, "data: "+string(chunk)+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	_, err := New(coremedia.New(coremedia.Options{})).Generate(context.Background(),
		provider(t, srv.URL+"/api/v1", enum.StyleResponses), "k", musicModel("google/lyria-3.5"),
		dservice.MusicRequest{Prompt: "paint it", ReferenceImage: []byte("PNGBYTES"), ReferenceMediaType: "image/png"})
	if err != nil {
		t.Fatal(err)
	}
	msgs, _ := gotBody["messages"].([]any)
	parts, ok := msgs[0].(map[string]any)["content"].([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("content = %v", msgs[0])
	}
	img, _ := parts[1].(map[string]any)["image_url"].(map[string]any)
	if img["url"] != "data:image/png;base64,"+base64.StdEncoding.EncodeToString([]byte("PNGBYTES")) {
		t.Fatalf("image_url = %v", img)
	}
}

// A host that ignores stream:true and answers a unary completion still
// delivers its audio as message.audio.data.
func TestChatMusicUnaryFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"audio":{"data":"`+base64.StdEncoding.EncodeToString(mp3)+`"}}}]}`)
	}))
	defer srv.Close()
	got, err := New(coremedia.New(coremedia.Options{})).Generate(context.Background(),
		provider(t, srv.URL+"/v1", enum.StyleResponses), "k", musicModel("lyria"),
		dservice.MusicRequest{Prompt: "a loop"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Audio, mp3) {
		t.Fatalf("got % x", got.Audio)
	}
}

// An error envelope mid-stream and a stream with no audio are failures.
func TestChatMusicStreamFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"mid-stream error", "data: {\"error\":{\"message\":\"upstream blocked\"}}\n\ndata: [DONE]\n\n"},
		{"no audio", "data: {\"choices\":[{\"delta\":{\"content\":\"words\"}}]}\n\ndata: [DONE]\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			_, err := New(coremedia.New(coremedia.Options{})).Generate(context.Background(),
				provider(t, srv.URL+"/api/v1", enum.StyleResponses), "k", musicModel("lyria"),
				dservice.MusicRequest{Prompt: "a loop"})
			if status(t, err) != 502 {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

// Refusals: a model that does not declare audio output, a provider
// family with no music surface, and an empty request.
func TestMusicRefusals(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached the provider — refusal must happen before send")
	}))
	defer srv.Close()
	svc := New(coremedia.New(coremedia.Options{}))

	plain, _ := entity.NewModel("plain")
	if _, err := svc.Generate(context.Background(), provider(t, srv.URL+"/api/v1", enum.StyleResponses), "k", plain,
		dservice.MusicRequest{Prompt: "p"}); status(t, err) != 400 {
		t.Fatalf("no-audio-output model: %v", err)
	}
	if _, err := svc.Generate(context.Background(), provider(t, "https://api.anthropic.com", enum.StyleMessages), "k", musicModel("m"),
		dservice.MusicRequest{Prompt: "p"}); status(t, err) != 400 || !strings.Contains(err.Error(), "no music generation") {
		t.Fatalf("anthropic: %v", err)
	}
	if _, err := svc.Generate(context.Background(), provider(t, srv.URL+"/api/v1", enum.StyleResponses), "k", musicModel("m"),
		dservice.MusicRequest{}); status(t, err) != 400 {
		t.Fatalf("empty request: %v", err)
	}
}
