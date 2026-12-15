package catalog

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/service/codexcli"
)

func TestMapCodexModels(t *testing.T) {
	infos := []codexcli.ModelInfo{
		{Slug: "gpt-a", DisplayName: "GPT A", ContextWindow: 200000, SupportedInAPI: true},
		{Slug: "gpt-b", ContextWindow: 0, MaxContextWindow: 300000, SupportedInAPI: true},
		{Slug: "gpt-hidden", SupportedInAPI: false},
	}
	got := mapCodexModels(infos)
	if len(got) != 2 {
		t.Fatalf("got %d entries, want 2 (hidden dropped, order kept)", len(got))
	}
	if got[0].ID != "gpt-a" || got[0].Name != "GPT A" || got[0].ContextWindow != 200000 {
		t.Fatalf("entry 0 = %+v", got[0])
	}
	if got[1].ID != "gpt-b" || got[1].Name != "gpt-b" || got[1].ContextWindow != 300000 {
		t.Fatalf("entry 1 = %+v (empty display name falls back to slug; window falls back to max)", got[1])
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
