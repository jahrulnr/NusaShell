package aggregate

import "testing"

// Only a ChatGPT plan draws on a subscription, whatever case its host is
// spelled in and whatever else its host name looks like.
func TestBillsByPlan(t *testing.T) {
	cases := []struct {
		endpoint string
		want     bool
	}{
		{"https://chatgpt.com/backend-api/codex", true},
		{"https://CHATGPT.com/backend-api/codex", true},
		{"https://chatgpt.com.evil.com/v1", false},
		{"https://api.openai.com/v1", false},
		{"https://openrouter.ai/api/v1", false},
		{"http://localhost:11434/v1", false},
	}
	for _, c := range cases {
		p := localProvider(t, c.endpoint)
		if got := p.BillsByPlan(); got != c.want {
			t.Errorf("BillsByPlan(%q) = %v, want %v", c.endpoint, got, c.want)
		}
	}
}

// A public price list may price every provider's calls but OpenRouter's,
// which publishes its own. A ChatGPT plan and a model on this machine get the
// API price of the same model, for the owner to compare with.
func TestAllowsCatalogCostEstimate(t *testing.T) {
	cases := []struct {
		endpoint string
		want     bool
	}{
		{"https://openrouter.ai/api/v1", false},
		{"https://chatgpt.com/backend-api/codex", true},
		{"http://localhost:11434/v1", true},
		{"http://127.0.0.1:8080/v1", true},
		{"https://api.openai.com/v1", true},
		{"https://api.example.com/v1", true},
	}
	for _, c := range cases {
		p := localProvider(t, c.endpoint)
		if got := p.AllowsCatalogCostEstimate(); got != c.want {
			t.Errorf("AllowsCatalogCostEstimate(%q) = %v, want %v", c.endpoint, got, c.want)
		}
	}
}
