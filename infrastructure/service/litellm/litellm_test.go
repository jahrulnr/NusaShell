package servicelitellm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// list keeps the shapes the published list has: a maker's bare and prefixed
// ids, resellers, size-path variants, mixed-type fields, and the odd rows.
const list = `{
  "sample_spec": {"mode": "one of: chat, embedding", "input_cost_per_token": 0},
  "gpt-5": {"litellm_provider": "openai", "mode": "chat", "input_cost_per_token": 1e-06},
  "broken": {"litellm_provider": "openai", "mode": "embedding", "input_cost_per_token": "free"},
  "text-embedding-3-small": {"litellm_provider": "openai", "mode": "embedding", "input_cost_per_token": 2e-08, "output_cost_per_token": 0},
  "azure/text-embedding-3-small": {"litellm_provider": "azure", "mode": "embedding", "input_cost_per_token": 2.2e-08},
  "novita/baai/bge-m3": {"litellm_provider": "novita", "mode": "embedding", "input_cost_per_token": 1e-08, "output_cost_per_token": 1e-08},
  "gpt-image-1": {"litellm_provider": "openai", "mode": "image_generation", "input_cost_per_token": 5e-06, "input_cost_per_image_token": 1e-05, "output_cost_per_image_token": 4e-05},
  "high/1024-x-1024/gpt-image-1": {"litellm_provider": "openai", "mode": "image_generation", "output_cost_per_image": 0.167},
  "gemini-flash-image": {"litellm_provider": "vertex_ai-language-models", "mode": "image_generation", "output_cost_per_image": 0.0672},
  "gemini/gemini-flash-image": {"litellm_provider": "gemini", "mode": "image_generation", "output_cost_per_image": 0.045},
  "gemini/veo": {"litellm_provider": "gemini", "mode": "video_generation", "output_cost_per_second": 0.1, "output_cost_per_second_4k": 0.3},
  "openai/sora": {"litellm_provider": "openai", "mode": "video_generation", "output_cost_per_video_per_second": 0.2},
  "tts-1": {"litellm_provider": "openai", "mode": "audio_speech", "input_cost_per_character": 1.5e-05},
  "whisper-1": {"litellm_provider": "openai", "mode": "audio_transcription", "input_cost_per_second": 0.0001, "output_cost_per_second": 0.0001},
  "rerank-v3.5": {"litellm_provider": "cohere", "mode": "rerank", "input_cost_per_query": 0.002, "input_cost_per_token": 0.0},
  "tavily/search": {"litellm_provider": "tavily", "mode": "search", "input_cost_per_query": 0.008},
  "gemini/lyria-3-pro-preview": {"litellm_provider": "gemini", "mode": "chat", "input_cost_per_token": 0, "output_cost_per_image": 0.08}
}`

func TestUnitPrices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Errorf("the request says something about its owner: %s %v", r.URL, r.Header)
		}
		_, _ = w.Write([]byte(list))
	}))
	defer srv.Close()
	l, err := New(nil, srv.URL).UnitPrices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		purpose    enum.CallPurpose
		model      string
		resolution string
		unit       enum.CallUnit
		usd        float64
	}{
		{enum.CallPurposeImage, "google/gemini-flash-image", "", enum.CallUnitImage, 0.045},
		{enum.CallPurposeVideo, "veo", "4k", enum.CallUnitSecond, 0.3},
		{enum.CallPurposeVideo, "sora", "", enum.CallUnitSecond, 0.2},
		{enum.CallPurposeSpeech, "openai/tts-1", "", enum.CallUnitCharacter, 1.5e-05},
		{enum.CallPurposeTranscription, "whisper-1", "", enum.CallUnitSecond, 0.0001},
		{enum.CallPurposeRerank, "cohere/rerank-v3.5", "", enum.CallUnitSearch, 0.002},
		{enum.CallPurposeSearch, "tavily/search", "", enum.CallUnitSearch, 0.008},
		{enum.CallPurposeMusic, "lyria-3-pro-preview", "", enum.CallUnitCall, 0.08},
	} {
		r, ok := l.Rate(c.purpose, c.model)
		got := r.UnitPrices(c.purpose, c.resolution)
		if !ok || len(got) != 1 || got[0] != (valueobject.UnitPrice{Unit: c.unit, USD: c.usd}) {
			t.Errorf("%s %s = %+v, %v; want %v per %s", c.purpose, c.model, got, ok, c.usd, c.unit)
		}
	}
	for model, want := range map[string][3]float64{
		// input, media input, output per 1M tokens
		"text-embedding-3-small": {0.02, 0.02, 0},
		"bge-m3:latest":          {0.01, 0.01, 0},
	} {
		r, ok := l.Rate(enum.CallPurposeEmbedding, model)
		if !ok || !near(r.Tokens.InputPerM(), want[0]) || !near(r.MediaInputRate(), want[1]) || r.Tokens.OutputPerM() != want[2] {
			t.Errorf("embedding %s = %+v, %v; want %v", model, r, ok, want)
		}
	}
	r, ok := l.Rate(enum.CallPurposeImage, "gpt-image-1")
	if !ok || !near(r.Tokens.InputPerM(), 5) || !near(r.MediaInputRate(), 10) || !near(r.Tokens.OutputPerM(), 40) || len(r.Image) != 0 {
		t.Errorf("gpt-image-1 = %+v, %v; want its token prices and no single image price", r, ok)
	}
	if _, ok := l.Rate(enum.CallPurposeEmbedding, "gpt-5"); ok {
		t.Error("a text model got a unit price")
	}
}

func near(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }

// A page that is not the list is an error, so the previous prices stay.
func TestUnitPricesRefusesAnotherPage(t *testing.T) {
	for _, body := range []string{`{}`, `<html>`, `{"message":"rate limited"}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
		if _, err := New(nil, srv.URL).UnitPrices(context.Background()); err == nil {
			t.Errorf("accepted %s", body)
		}
		srv.Close()
	}
}
