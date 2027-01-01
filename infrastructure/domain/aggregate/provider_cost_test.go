package aggregate

import "testing"

// A ChatGPT-plan call bills a subscription, not per-token rates, so it
// carries no rate-card cost; every other provider may.
func TestAllowsModelRateCost(t *testing.T) {
	cases := []struct {
		endpoint string
		want     bool
	}{
		{"https://chatgpt.com/backend-api/codex", false},
		{"https://CHATGPT.com/backend-api/codex", false},
		{"https://chatgpt.com.evil.com/v1", true},
		{"https://api.openai.com/v1", true},
		{"https://openrouter.ai/api/v1", true},
		{"http://localhost:11434/v1", true},
		{"https://api.example.com/v1", true},
	}
	for _, c := range cases {
		p := localProvider(t, c.endpoint)
		if got := p.AllowsModelRateCost(); got != c.want {
			t.Errorf("AllowsModelRateCost(%q) = %v, want %v", c.endpoint, got, c.want)
		}
	}
}

// A catalog estimate may price only providers whose calls a public rate
// card can speak for: never a ChatGPT plan, never OpenRouter's own
// pricing, never a model on this machine.
func TestAllowsCatalogCostEstimate(t *testing.T) {
	cases := []struct {
		endpoint string
		want     bool
	}{
		{"https://chatgpt.com/backend-api/codex", false},
		{"https://openrouter.ai/api/v1", false},
		{"http://localhost:11434/v1", false},
		{"http://127.0.0.1:8080/v1", false},
		{"https://api.openai.com/v1", true},
		{"https://api.anthropic.com", true},
		{"https://api.example.com/v1", true},
		{"https://192.168.1.10:11434/v1", true}, // LAN host is not "this machine"
	}
	for _, c := range cases {
		p := localProvider(t, c.endpoint)
		if got := p.AllowsCatalogCostEstimate(); got != c.want {
			t.Errorf("AllowsCatalogCostEstimate(%q) = %v, want %v", c.endpoint, got, c.want)
		}
	}
}
