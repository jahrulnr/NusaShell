package catalog

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/service/codexcli"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

func TestMapCodexModels(t *testing.T) {
	infos := []codexcli.ModelInfo{
		{Slug: "gpt-a", DisplayName: "GPT A", ContextWindow: 200000, SupportedInAPI: true},
		{Slug: "gpt-b", ContextWindow: 0, MaxContextWindow: 300000, SupportedInAPI: true},
		{Slug: "gpt-hidden", SupportedInAPI: false},
	}
	got := mapCodexModels(infos, codexImageBase)
	if len(got) != 2+len(codexImageBase) {
		t.Fatalf("got %d entries, want %d (hidden dropped, order kept, image models seeded)", len(got), 2+len(codexImageBase))
	}
	if got[0].ID != "gpt-a" || got[0].Name != "GPT A" || got[0].ContextWindow != 200000 {
		t.Fatalf("entry 0 = %+v", got[0])
	}
	if got[1].ID != "gpt-b" || got[1].Name != "gpt-b" || got[1].ContextWindow != 300000 {
		t.Fatalf("entry 1 = %+v (empty display name falls back to slug; window falls back to max)", got[1])
	}
	// The Codex model list names no image model, so the catalog seeds the
	// plan's own: image kind, text and image input (they edit references).
	for i, id := range []string{"gpt-image-2", "gpt-image-1.5"} {
		m := got[2+i]
		if m.ID != id || m.ModelType != enum.ModelTypeImage {
			t.Fatalf("seed %d = %+v, want image model %s", i, m, id)
		}
		if len(m.InputModalities) != 2 || m.InputModalities[0] != enum.ModalityText || m.InputModalities[1] != enum.ModalityImage {
			t.Fatalf("seed %s input modalities = %v, want text + image", m.ID, m.InputModalities)
		}
	}
}

// A seed the list itself names is filled, not duplicated: the backend's own
// name and window stay, and the kind the list never declares is added.
func TestMapCodexModelsSeedsListedModel(t *testing.T) {
	infos := []codexcli.ModelInfo{
		{Slug: "gpt-image-2", DisplayName: "GPT Image", ContextWindow: 400000, SupportedInAPI: true},
	}
	got := mapCodexModels(infos, codexImageBase)
	if want := len(codexImageBase); len(got) != want {
		t.Fatalf("got %d entries, want %d (listed seed filled, not duplicated)", len(got), want)
	}
	if got[0].ID != "gpt-image-2" || got[0].Name != "GPT Image" || got[0].ContextWindow != 400000 {
		t.Fatalf("entry 0 = %+v, want the listed entry kept", got[0])
	}
	if got[0].ModelType != enum.ModelTypeImage || len(got[0].InputModalities) != 2 {
		t.Fatalf("entry 0 = %+v, want image kind and text + image input filled", got[0])
	}
}

// The plan's gpt-image variants come from OpenRouter's public image-only
// list: no key rides, only OpenAI's gpt-image ids with image output are
// kept, the vendor prefix is stripped, and a `:batch` copy folds into the
// id it duplicates. An id the base already holds is not seeded twice.
func TestCodexImageModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.URL.Query().Get("output_modalities") != "image" {
			t.Errorf("request = %s, want /models?output_modalities=image", r.URL.RequestURI())
		}
		if h := r.Header.Get("Authorization"); h != "" {
			t.Errorf("Authorization = %q, want none (the catalog is public)", h)
		}
		if got := r.Header.Get("User-Agent"); got != wire.UserAgent() {
			t.Errorf("User-Agent = %q, want %q", got, wire.UserAgent())
		}
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "openai/gpt-image-2.6-flare", "name": "OpenAI: GPT Image 2.6 Flare", "architecture": map[string]any{"output_modalities": []string{"image"}}},
				{"id": "openai/gpt-image-2.6-flare:batch", "name": "OpenAI: GPT Image 2.6 Flare (batch)", "architecture": map[string]any{"output_modalities": []string{"image"}}},
				{"id": "openai/gpt-image-2", "name": "OpenAI: GPT Image 2", "architecture": map[string]any{"output_modalities": []string{"image"}}},
				{"id": "openai/gpt-image-3", "name": "OpenAI: GPT Image 3", "architecture": map[string]any{"output_modalities": []string{"image"}}},
				{"id": "openai/gpt-5.4-image-2", "name": "OpenAI: GPT-5.4 Image 2", "architecture": map[string]any{"output_modalities": []string{"image", "text"}}},
				{"id": "google/gemini-3-pro-image", "name": "Google: Gemini 3 Pro Image", "architecture": map[string]any{"output_modalities": []string{"image"}}},
				{"id": "openai/gpt-image-chat", "name": "OpenAI: GPT Image Chat", "architecture": map[string]any{"output_modalities": []string{"text"}}},
			},
		})
	}))
	defer srv.Close()
	prev := codexImageCatalogURL
	codexImageCatalogURL = srv.URL + "/models?output_modalities=image"
	t.Cleanup(func() { codexImageCatalogURL = prev })

	got := New(srv.Client()).codexImageModels(t.Context())
	want := []struct{ id, name string }{
		{"gpt-image-2", "GPT Image 2"},
		{"gpt-image-1.5", "GPT Image 1.5"},
		{"gpt-image-2.6-flare", "GPT Image 2.6 Flare"},
		{"gpt-image-3", "GPT Image 3"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d seeds (%+v), want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].ID != w.id || got[i].Name != w.name || got[i].ModelType != enum.ModelTypeImage {
			t.Fatalf("seed %d = %+v, want image model %s %q", i, got[i], w.id, w.name)
		}
		if len(got[i].InputModalities) != 2 || got[i].InputModalities[0] != enum.ModalityText || got[i].InputModalities[1] != enum.ModalityImage {
			t.Fatalf("seed %s input modalities = %v, want text + image", got[i].ID, got[i].InputModalities)
		}
	}
}

// Discovery is best-effort: a failed OpenRouter read keeps the base pair so
// the plan's catalog still carries an image model.
func TestCodexImageModelsFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer srv.Close()
	prev := codexImageCatalogURL
	codexImageCatalogURL = srv.URL + "/models"
	t.Cleanup(func() { codexImageCatalogURL = prev })

	got := New(srv.Client()).codexImageModels(t.Context())
	if len(got) != len(codexImageBase) {
		t.Fatalf("got %d seeds (%+v), want the %d base seeds", len(got), got, len(codexImageBase))
	}
	for i, b := range codexImageBase {
		if got[i].ID != b.ID {
			t.Fatalf("seed %d = %+v, want base %s", i, got[i], b.ID)
		}
	}
}

func TestCodexPlanEndpoint(t *testing.T) {
	if !codexPlanEndpoint("https://chatgpt.com/backend-api/codex") {
		t.Fatal("codexPlanEndpoint rejected the ChatGPT Codex backend")
	}
	if codexPlanEndpoint("https://api.openai.com/v1") {
		t.Fatal("codexPlanEndpoint accepted the api.openai.com endpoint")
	}
}
