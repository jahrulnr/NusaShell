package aggregate

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestNewProvider(t *testing.T) {
	for _, c := range []struct {
		id, endpoint string
		style        enum.Style
	}{
		{"", "https://x", enum.StyleMessages},
		{"g", "", enum.StyleMessages},
		{"g", "https://x", ""},
	} {
		if _, err := NewProvider(c.id, "n", c.endpoint, c.style); err == nil {
			t.Fatalf("expected error for %+v", c)
		}
	}
	g, err := NewProvider("g", "n", "https://x", enum.StyleCompletion)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	if !g.StreamMode() {
		t.Fatal("stream should default on")
	}
	g.DisableStream()
	if g.StreamMode() {
		t.Fatal("DisableStream did not take")
	}
}

// Style resolves the wire driver — an unknown value passes validate today
// and then fails TextService resolution on every turn. The constructor
// must reject what no style registry contains, the same decision the
// store re-runs on hydrate.
func TestNewProviderRejectsUnknownStyle(t *testing.T) {
	if _, err := NewProvider("g", "n", "https://x", enum.Style("bogus")); err == nil {
		t.Fatal("constructor accepted a style no driver speaks")
	}
}

// The owner's warn/bad balance levels are part of the provider document:
// WithBalanceThresholds returns a copy carrying them, the getter reads
// them back, the original is untouched, and the zero value is unset — the
// "absent means none" rule the record's omitempty key relies on.
func TestProviderBalanceThresholdsRoundTrip(t *testing.T) {
	g, err := NewProvider("g", "n", "https://x", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	if !g.BalanceThresholds().Unset() {
		t.Fatalf("zero provider thresholds = %+v, want unset", g.BalanceThresholds())
	}
	bt, err := valueobject.NewBalanceThresholds("5", "1")
	if err != nil {
		t.Fatal(err)
	}
	g2 := g.WithBalanceThresholds(bt)
	if g2.BalanceThresholds() != bt {
		t.Fatalf("thresholds = %+v, want %+v", g2.BalanceThresholds(), bt)
	}
	if !g.BalanceThresholds().Unset() {
		t.Fatal("WithBalanceThresholds mutated the receiver")
	}
}

// The API family is read off the endpoint and the declared style, never
// off the model list: Anthropic's own host is the Anthropic family whatever
// its style, a generateContent base is Gemini's, and everything else —
// OpenRouter included, whatever text wire its turns take — is OpenAI-shaped.
func TestProviderAPIFamily(t *testing.T) {
	for _, c := range []struct {
		name     string
		endpoint string
		style    enum.Style
		want     enum.APIFamily
	}{
		{"anthropic host, messages", "https://api.anthropic.com/v1", enum.StyleMessages, enum.APIAnthropic},
		{"anthropic host wins over style", "https://api.anthropic.com/v1", enum.StyleCompletion, enum.APIAnthropic},
		{"openrouter messages stays openai", "https://openrouter.ai/api/v1", enum.StyleMessages, enum.APIOpenAI},
		{"openrouter responses", "https://openrouter.ai/api/v1", enum.StyleResponses, enum.APIOpenAI},
		{"openai completion", "https://api.openai.com/v1", enum.StyleCompletion, enum.APIOpenAI},
		{"generatecontent base", "https://generativelanguage.googleapis.com/v1beta", enum.StyleGenerateContent, enum.APIGemini},
		{"generatecontent style on any host", "https://example.test/v1", enum.StyleGenerateContent, enum.APIGemini},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, err := NewProvider("g", "n", c.endpoint, c.style)
			if err != nil {
				t.Fatal(err)
			}
			if got := g.APIFamily(); got != c.want {
				t.Fatalf("APIFamily() = %q, want %q", got, c.want)
			}
		})
	}
}

// The service label and kind are read off the exact endpoint host, never
// off the provider name: the two OpenAI surfaces classify distinctly
// while every other endpoint — lookalike hosts included — is other.
func TestProviderServiceLabel(t *testing.T) {
	for _, c := range []struct {
		name     string
		endpoint string
		want     string
		kind     enum.ProviderService
	}{
		{"chatgpt plan host", "https://chatgpt.com/backend-api/codex", "ChatGPT plan", enum.ServiceChatGPTPlan},
		{"openai api host", "https://api.openai.com/v1", "OpenAI API", enum.ServiceOpenAIAPI},
		{"host match ignores case and path", "HTTPS://CHATGPT.COM/backend-api/codex", "ChatGPT plan", enum.ServiceChatGPTPlan},
		{"openrouter", "https://openrouter.ai/api/v1", "", enum.ServiceOther},
		{"localhost", "http://localhost:11434/v1", "", enum.ServiceOther},
		{"chatgpt lookalike subdomain", "https://chatgpt.com.evil.test/v1", "", enum.ServiceOther},
		{"chatgpt lookalike prefix", "https://notchatgpt.com/v1", "", enum.ServiceOther},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, err := NewProvider("g", "n", c.endpoint, enum.StyleCompletion)
			if err != nil {
				t.Fatal(err)
			}
			if got := g.ServiceLabel(); got != c.want {
				t.Fatalf("ServiceLabel() = %q, want %q", got, c.want)
			}
			if got := g.ServiceKind(); got != c.kind {
				t.Fatalf("ServiceKind() = %q, want %q", got, c.kind)
			}
		})
	}
}
