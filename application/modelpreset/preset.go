// Package modelpreset declares the connections the Models role cards offer
// for a free or local model. A preset names a provider connection — an
// endpoint and a wire style — and never a model id: which models a provider
// serves is that provider's catalog's answer, and naming one here would be a
// claim about somebody else's catalog that this build cannot check.
package modelpreset

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// Preset is one connection a role card can offer.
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
	// Connection is how the provider authenticates: api_key for a key the
	// owner sets by hand, oauth for a sign-in NusaShell registered with
	// the vendor. It must match the classification the provider seams
	// produce — TestPresetConnectionMatchesSignInSeams guards the drift.
	Connection enum.Connection
}

// List answers every preset, in the order the role cards show them.
func List() []Preset {
	return []Preset{
		{
			ID: "openrouter", Title: "OpenRouter",
			Why:      "One API key reaches many models. OpenRouter offers a free tier with rate limits.",
			Endpoint: "https://openrouter.ai/api/v1", Style: enum.StyleCompletion, NeedsKey: true, Local: false,
			Connection: enum.ConnectionOAuth,
		},
		{
			ID: "chatgpt", Title: "ChatGPT plan",
			Why:      "Your ChatGPT subscription, signed in with your account. No key to copy.",
			Endpoint: "https://chatgpt.com/backend-api/codex",
			Style:    enum.StyleResponses, NeedsKey: false, Local: false,
			Connection: enum.ConnectionOAuth,
		},
		{
			ID: "gemini-studio", Title: "Google AI Studio",
			Why:      "A free API key from Google AI Studio. The free tier is rate-limited, not unlimited.",
			Endpoint: "https://generativelanguage.googleapis.com/v1beta", Style: enum.StyleGenerateContent, NeedsKey: true,
			Connection: enum.ConnectionAPIKey,
		},
		{
			ID: "ollama", Title: "Ollama (this machine)",
			Why:      "Runs on this computer, so nothing leaves it. Start Ollama, then import its models.",
			Endpoint: "http://localhost:11434/v1", Style: enum.StyleCompletion, Local: true,
			Connection: enum.ConnectionAPIKey,
		},
		{
			ID: "openai-compatible", Title: "Any OpenAI-compatible host",
			Why:    "Any host that speaks /chat/completions. You supply its base URL on the next screen.",
			Style:  enum.StyleCompletion,
			Custom: true,
			// No endpoint is named, so no sign-in seam can answer for it.
			Connection: enum.ConnectionAPIKey,
		},
	}
}
