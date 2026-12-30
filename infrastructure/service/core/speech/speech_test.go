package corespeech

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	coremedia "github.com/jahrulnr/nusashell/infrastructure/service/core/media"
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

func model(id string) entity.Model {
	m, _ := entity.NewModel(id)
	return m
}

func TestAudioSpeechAsksForMP3(t *testing.T) {
	mp3 := []byte("ID3\x04\x00\x00\x00\x00\x00\x00audio")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/v1/audio/speech" || body["input"] != "halo" || body["response_format"] != "mp3" || body["speed"] != 1.5 {
			t.Errorf("%s %v", r.URL.Path, body)
		}
		if _, ok := body["voice"]; ok {
			t.Errorf("an unnamed voice was sent: %v", body["voice"])
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(mp3)
	}))
	defer srv.Close()
	speed := 1.5
	got, err := New(coremedia.New(coremedia.Options{})).Speak(context.Background(), provider(t, srv.URL+"/v1", enum.StyleResponses), "k",
		model("fish-audio/s2"), dservice.SpeechRequest{Text: "halo", Speed: &speed})
	if err != nil {
		t.Fatal(err)
	}
	if got.MediaType != "audio/mpeg" || !bytes.Equal(got.Data, mp3) {
		t.Fatalf("got %s %q", got.MediaType, got.Data)
	}
}

// A text-speech model's speech leg asks for wav — local speech endpoints
// (llama.cpp) answer only wav/pcm — while a speech model keeps mp3.
func TestTextSpeechAsksForWAV(t *testing.T) {
	wav := coremedia.WAV([]byte{1, 2, 3, 4}, 24000, 1)
	mp3 := []byte("ID3\x04\x00\x00\x00\x00\x00\x00audio")
	var formats []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		format, _ := body["response_format"].(string)
		formats = append(formats, format)
		if format == "wav" {
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(mp3)
	}))
	defer srv.Close()
	s := New(coremedia.New(coremedia.Options{}))
	prov := provider(t, srv.URL+"/v1", enum.StyleResponses)

	ts, err := entity.NewModel("lfm3-omni-2b-unc")
	if err != nil {
		t.Fatal(err)
	}
	ts.SetModelType(enum.ModelTypeTextSpeech)
	got, err := s.Speak(context.Background(), prov, "k", ts, dservice.SpeechRequest{Text: "halo"})
	if err != nil {
		t.Fatal(err)
	}
	if got.MediaType != "audio/wav" || !bytes.Equal(got.Data, wav) {
		t.Fatalf("got %s % x", got.MediaType, got.Data)
	}

	sp, err := entity.NewModel("fish-audio/s2")
	if err != nil {
		t.Fatal(err)
	}
	sp.SetModelType(enum.ModelTypeSpeech)
	got, err = s.Speak(context.Background(), prov, "k", sp, dservice.SpeechRequest{Text: "halo"})
	if err != nil {
		t.Fatal(err)
	}
	if got.MediaType != "audio/mpeg" || !bytes.Equal(got.Data, mp3) {
		t.Fatalf("got %s %q", got.MediaType, got.Data)
	}
	if len(formats) != 2 || formats[0] != "wav" || formats[1] != "mp3" {
		t.Fatalf("response_format sequence = %v", formats)
	}
}

// A PCM answer is wrapped so it plays: Gemini speech is headerless L16.
func TestGeminiSpeechWrapsPCM(t *testing.T) {
	pcm := []byte{1, 2, 3, 4}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), `"voiceName":"Kore"`) || !strings.Contains(string(raw), `"responseModalities":["AUDIO"]`) {
			t.Errorf("body = %s", raw)
		}
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/L16;codec=pcm;rate=24000","data":"`+base64.StdEncoding.EncodeToString(pcm)+`"}}]}}]}`)
	}))
	defer srv.Close()
	got, err := New(coremedia.New(coremedia.Options{})).Speak(context.Background(), provider(t, srv.URL+"/v1beta", enum.StyleGenerateContent), "k",
		model("gemini-2.5-flash-preview-tts"), dservice.SpeechRequest{Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if got.MediaType != "audio/wav" || string(got.Data[:4]) != "RIFF" || string(got.Data[8:12]) != "WAVE" || !bytes.Equal(got.Data[44:], pcm) {
		t.Fatalf("got %s % x", got.MediaType, got.Data)
	}
	if http.DetectContentType(got.Data) != "audio/wave" {
		t.Fatalf("sniffed as %s", http.DetectContentType(got.Data))
	}
}

// redirect sends every request to srv, keeping the path, so a provider
// keyed off its real host (api.mistral.ai) can be served locally.
type redirect struct{ srv *httptest.Server }

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(r.srv.URL)
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
}

func service(srv *httptest.Server) *Service {
	return New(coremedia.New(coremedia.Options{Client: &http.Client{Transport: redirect{srv}}}))
}

// Mistral's /audio/speech speaks the OpenAI shape but names the voice
// voice_id and answers JSON {"audio_data": base64} — a data: URI prefix
// is tolerated, and delivery or speed settings are refused.
func TestMistralSpeech(t *testing.T) {
	mp3 := []byte("ID3\x04\x00\x00\x00\x00\x00\x00audio")
	b64 := base64.StdEncoding.EncodeToString(mp3)
	mode := "ok"
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastBody = map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		w.Header().Set("Content-Type", "application/json")
		switch mode {
		case "uri":
			_, _ = io.WriteString(w, `{"audio_data":"data:audio/mpeg;base64,`+b64+`"}`)
		case "empty":
			_, _ = io.WriteString(w, `{"audio_data":""}`)
		case "bad":
			_, _ = io.WriteString(w, `{"audio_data":"!!!"}`)
		case "envelope":
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"slow down","code":"429"}}`)
		default:
			_, _ = io.WriteString(w, `{"audio_data":"`+b64+`"}`)
		}
	}))
	defer srv.Close()
	s := service(srv)
	mistral := provider(t, "https://api.mistral.ai/v1", enum.StyleResponses)

	got, err := s.Speak(context.Background(), mistral, "k", model("voxtral-mini-tts"),
		dservice.SpeechRequest{Text: "halo", Voice: "en_paul_neutral"})
	if err != nil {
		t.Fatal(err)
	}
	if got.MediaType != "audio/mpeg" || !bytes.Equal(got.Data, mp3) {
		t.Fatalf("got %s %q", got.MediaType, got.Data)
	}
	if lastBody["voice_id"] != "en_paul_neutral" || lastBody["response_format"] != "mp3" || lastBody["input"] != "halo" {
		t.Errorf("body = %v", lastBody)
	}
	if _, ok := lastBody["voice"]; ok {
		t.Errorf("voice sent instead of voice_id: %v", lastBody)
	}

	if _, err := s.Speak(context.Background(), mistral, "k", model("voxtral-mini-tts"),
		dservice.SpeechRequest{Text: "halo"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := lastBody["voice_id"]; ok {
		t.Errorf("an unnamed voice was sent: %v", lastBody)
	}

	mode = "uri"
	if _, err := s.Speak(context.Background(), mistral, "k", model("voxtral-mini-tts"),
		dservice.SpeechRequest{Text: "halo"}); err != nil {
		t.Fatal(err)
	}

	speed := 1.5
	for name, req := range map[string]dservice.SpeechRequest{
		"instructions": {Text: "halo", Instructions: "whisper"},
		"speed":        {Text: "halo", Speed: &speed},
	} {
		_, err := s.Speak(context.Background(), mistral, "k", model("voxtral-mini-tts"), req)
		if err == nil || !strings.Contains(err.Error(), "Mistral speech takes a voice") {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	mode = "empty"
	if _, err := s.Speak(context.Background(), mistral, "k", model("voxtral-mini-tts"),
		dservice.SpeechRequest{Text: "halo"}); err == nil || !strings.Contains(err.Error(), "no audio") {
		t.Errorf("empty: err = %v", err)
	}
	mode = "bad"
	if _, err := s.Speak(context.Background(), mistral, "k", model("voxtral-mini-tts"),
		dservice.SpeechRequest{Text: "halo"}); err == nil || !strings.Contains(err.Error(), "undecodable audio data") {
		t.Errorf("bad: err = %v", err)
	}
	mode = "envelope"
	if _, err := s.Speak(context.Background(), mistral, "k", model("voxtral-mini-tts"),
		dservice.SpeechRequest{Text: "halo"}); err == nil || !strings.Contains(err.Error(), "slow down") {
		t.Errorf("envelope: err = %v", err)
	}
}
