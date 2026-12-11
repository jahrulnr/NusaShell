package provider

import (
	"encoding/json"
	"testing"
)

// The preset list is app knowledge: it answers with no reads or writes
// wired, and every field the Utility card and the provider dialog consume
// rides the wire.
func TestModelPresets(t *testing.T) {
	r := router(Deps{})
	rec := do(r, "GET", "/api/model-presets")
	if rec.Code != 200 {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 3 {
		t.Fatalf("want 3 presets, got %d: %s", len(page.Data), rec.Body.String())
	}
	byID := map[string]map[string]any{}
	for _, p := range page.Data {
		byID[p["id"].(string)] = p
	}
	gemini := byID["gemini-studio"]
	if gemini == nil {
		t.Fatalf("gemini-studio missing: %v", page.Data)
	}
	if gemini["title"] != "Google AI Studio" || gemini["style"] != "generatecontent" ||
		gemini["endpoint"] != "https://generativelanguage.googleapis.com/v1beta" ||
		gemini["needsKey"] != true || gemini["local"] != false || gemini["custom"] != false {
		t.Fatalf("gemini-studio = %+v", gemini)
	}
	ollama := byID["ollama"]
	if ollama == nil {
		t.Fatalf("ollama missing: %v", page.Data)
	}
	if ollama["endpoint"] != "http://localhost:11434/v1" || ollama["style"] != "completion" ||
		ollama["local"] != true || ollama["needsKey"] != false || ollama["custom"] != false {
		t.Fatalf("ollama = %+v", ollama)
	}
	custom := byID["openai-compatible"]
	if custom == nil {
		t.Fatalf("openai-compatible missing: %v", page.Data)
	}
	if custom["endpoint"] != "" || custom["style"] != "completion" ||
		custom["custom"] != true || custom["local"] != false || custom["needsKey"] != false {
		t.Fatalf("openai-compatible = %+v", custom)
	}
	for _, p := range page.Data {
		for _, field := range []string{"id", "title", "why", "endpoint", "style", "needsKey", "local", "custom"} {
			if _, ok := p[field]; !ok {
				t.Fatalf("preset %v lacks field %q", p["id"], field)
			}
		}
	}
}
