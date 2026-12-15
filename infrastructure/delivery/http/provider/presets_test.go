package provider

import (
	"encoding/json"
	"testing"
)

// The preset list is app knowledge: it answers with no reads or writes
// wired, and every field the role cards and the provider dialog consume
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
	if len(page.Data) != 5 {
		t.Fatalf("want 5 presets, got %d: %s", len(page.Data), rec.Body.String())
	}
	byID := map[string]map[string]any{}
	for _, p := range page.Data {
		byID[p["id"].(string)] = p
	}
	openrouter := byID["openrouter"]
	if openrouter == nil {
		t.Fatalf("openrouter missing: %v", page.Data)
	}
	if openrouter["title"] != "OpenRouter" || openrouter["endpoint"] != "https://openrouter.ai/api/v1" ||
		openrouter["style"] != "completion" || openrouter["needsKey"] != true ||
		openrouter["local"] != false || openrouter["custom"] != false ||
		openrouter["connection"] != "oauth" {
		t.Fatalf("openrouter = %+v", openrouter)
	}
	chatgpt := byID["chatgpt"]
	if chatgpt == nil {
		t.Fatalf("chatgpt missing: %v", page.Data)
	}
	if chatgpt["title"] != "ChatGPT plan" ||
		chatgpt["endpoint"] != "https://chatgpt.com/backend-api/codex" ||
		chatgpt["style"] != "responses" || chatgpt["needsKey"] != false ||
		chatgpt["connection"] != "oauth" {
		t.Fatalf("chatgpt = %+v", chatgpt)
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
		// Nine keys exactly — a tenth would be a model-id claim the
		// preset contract forbids.
		if len(p) != 9 {
			t.Fatalf("preset %v has %d keys, want 9: %v", p["id"], len(p), p)
		}
		for _, field := range []string{"id", "title", "why", "endpoint", "style", "needsKey", "local", "custom", "connection"} {
			if _, ok := p[field]; !ok {
				t.Fatalf("preset %v lacks field %q", p["id"], field)
			}
		}
	}
	if gemini["connection"] != "api_key" {
		t.Fatalf("gemini-studio connection = %v, want api_key", gemini["connection"])
	}
}
