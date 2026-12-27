package enum

import "testing"

func TestModelLineageOf(t *testing.T) {
	for id, want := range map[string]ModelLineage{
		"gpt-6.2-sol":              LineageGPT,
		"openai/gpt-6.1-terra":     LineageGPT,
		"cx/gpt-6.2-sol-high":      LineageGPT,
		"~openai/GPT-latest:nitro": LineageGPT,
		"openai/gpt-oss-120b":      "",
		"deepseek-v4.1-flash":      "",
		"openai/o3":                "",
		"acme/not-gpt-6":           "",
		"":                         "",
	} {
		if got := ModelLineageOf(id); got != want {
			t.Errorf("ModelLineageOf(%q) = %q; want %q", id, got, want)
		}
	}
}
