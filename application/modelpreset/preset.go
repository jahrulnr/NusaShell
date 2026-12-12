// Package modelpreset declares the connections the Utility role offers for a
// free or local model. A preset names a provider connection — an endpoint and
// a wire style — and never a model id: which models a provider serves is that
// provider's catalog's answer, and naming one here would be a claim about
// somebody else's catalog that this build cannot check.
package modelpreset

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// Preset is one connection the Utility role can offer.
type Preset struct {
	ID       string
	Title    string
	Why      string
	Endpoint string
	Style    enum.Style
	NeedsKey bool
	// Local marks a provider that runs on this machine, so nothing leaves it.
	Local bool
	// Custom marks the entry that names no endpoint: it opens the empty
	// provider form for any other OpenAI-compatible host.
	Custom bool
}

// List answers every preset, in the order the Utility card shows them.
func List() []Preset {
	return []Preset{
		{
			ID: "openrouter", Title: "OpenRouter",
			Why:      "One API key reaches many models. OpenRouter offers a free tier with rate limits.",
			Endpoint: "https://openrouter.ai/api/v1", Style: enum.StyleCompletion, NeedsKey: true, Local: false,
		},
		{
			ID: "gemini-studio", Title: "Google AI Studio",
			Why:      "A free API key from Google AI Studio. The free tier is rate-limited, not unlimited.",
			Endpoint: "https://generativelanguage.googleapis.com/v1beta", Style: enum.StyleGenerateContent, NeedsKey: true,
		},
		{
			ID: "ollama", Title: "Ollama (this machine)",
			Why:      "Runs on this computer, so nothing leaves it. Start Ollama, then import its models.",
			Endpoint: "http://localhost:11434/v1", Style: enum.StyleCompletion, Local: true,
		},
		{
			ID: "openai-compatible", Title: "Any OpenAI-compatible host",
			Why:    "Any host that speaks /chat/completions. You supply its base URL on the next screen.",
			Style:  enum.StyleCompletion,
			Custom: true,
		},
	}
}
