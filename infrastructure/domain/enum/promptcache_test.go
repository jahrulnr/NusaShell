package enum

import (
	"testing"
	"time"
)

func TestParsePromptCacheTTL(t *testing.T) {
	for _, token := range []string{"5m", "30m", "1h", "12h", "24h"} {
		if got, ok := ParsePromptCacheTTL(token); !ok || got.String() != token {
			t.Errorf("ParsePromptCacheTTL(%q) = (%q, %v), want (%q, true)", token, got, ok, token)
		}
	}
	for _, token := range []string{"", "2h", "5M", "1 h", "1hour"} {
		if got, ok := ParsePromptCacheTTL(token); ok || got != "" {
			t.Errorf("ParsePromptCacheTTL(%q) = (%q, %v), want (\"\", false)", token, got, ok)
		}
	}
}

func TestPromptCacheTTLRequestable(t *testing.T) {
	for token, want := range map[PromptCacheTTL]bool{
		PromptCacheTTL5m:  true,
		PromptCacheTTL1h:  true,
		PromptCacheTTL30m: false,
		PromptCacheTTL12h: false,
		PromptCacheTTL24h: false,
	} {
		if got := token.Requestable(); got != want {
			t.Errorf("%s.Requestable() = %v, want %v", token, got, want)
		}
	}
}

func TestPromptCacheTTLLifetime(t *testing.T) {
	for token, want := range map[PromptCacheTTL]time.Duration{
		PromptCacheTTL5m:  5 * time.Minute,
		PromptCacheTTL30m: 30 * time.Minute,
		PromptCacheTTL1h:  time.Hour,
		PromptCacheTTL12h: 12 * time.Hour,
		PromptCacheTTL24h: 24 * time.Hour,
	} {
		if got := token.Lifetime(); got != want {
			t.Errorf("%s.Lifetime() = %v, want %v", token, got, want)
		}
	}
	if got := PromptCacheTTL("2h").Lifetime(); got != 0 {
		t.Errorf("PromptCacheTTL(\"2h\").Lifetime() = %v, want 0", got)
	}
}

func TestPublishedPromptCacheTTL(t *testing.T) {
	for _, tc := range []struct {
		name     string
		endpoint string
		modelID  string
		want     PromptCacheTTL
		wantOK   bool
	}{
		{"openai gpt-5.5", "https://api.openai.com/v1", "gpt-5.5", PromptCacheTTL30m, true},
		{"openai gpt-5.5-pro", "https://api.openai.com/v1", "gpt-5.5-pro", PromptCacheTTL30m, true},
		{"openai gpt-6-luna", "https://api.openai.com/v1", "gpt-6-luna", PromptCacheTTL30m, true},
		{"openai gpt-6.2-sol", "https://api.openai.com/v1", "gpt-6.2-sol", PromptCacheTTL30m, true},
		{"openai gpt-5.4 stays at the default", "https://api.openai.com/v1", "gpt-5.4", "", false},
		{"openai gpt-5 stays at the default", "https://api.openai.com/v1", "gpt-5", "", false},
		{"openai gpt-4o has no version to read", "https://api.openai.com/v1", "gpt-4o", "", false},
		{"openai gpt-oss is not the GPT line", "https://api.openai.com/v1", "gpt-oss-120b", "", false},
		{"openai o3 has no version to read", "https://api.openai.com/v1", "o3", "", false},
		{"openrouter openai gpt-6.2-sol", "https://openrouter.ai/api/v1", "openai/gpt-6.2-sol", PromptCacheTTL30m, true},
		{"openrouter free variant", "https://openrouter.ai/api/v1", "openai/gpt-6.2-sol:free", PromptCacheTTL30m, true},
		{"openrouter deepseek publishes nothing", "https://openrouter.ai/api/v1", "deepseek/deepseek-v4.1-flash", "", false},
		{"chatgpt gpt-6.2-sol", "https://chatgpt.com/backend-api/codex", "gpt-6.2-sol", PromptCacheTTL30m, true},
		{"deepseek own api", "https://api.deepseek.com/v1", "deepseek-v4.1-flash", PromptCacheTTL1h, true},
		{"deepseek own api any model", "https://api.deepseek.com/v1", "gpt-5.5", PromptCacheTTL1h, true},
		{"opencode publishes nothing", "https://opencode.ai/inference/go/v1", "deepseek-v4.1-flash", "", false},
		{"empty endpoint publishes nothing", "", "gpt-6.2-sol", "", false},
	} {
		if got, ok := PublishedPromptCacheTTL(tc.endpoint, tc.modelID); got != tc.want || ok != tc.wantOK {
			t.Errorf("%s: PublishedPromptCacheTTL(%q, %q) = (%q, %v), want (%q, %v)",
				tc.name, tc.endpoint, tc.modelID, got, ok, tc.want, tc.wantOK)
		}
	}
}
