package enum

// APIFamily names the family of HTTP API a provider exposes: which model
// list it answers, which credential header its other surfaces take, and
// whether those surfaces exist at all. It is not the text wire style. An
// OpenAI-compatible aggregator takes an Anthropic-shaped POST /messages
// while its model list, images, video, and speech stay OpenAI-shaped, and
// an Anthropic-compatible model list answers a different id space
// ("anthropic/openai/gpt-…") that no request of that provider can send.
type APIFamily string

const (
	// APIOpenAI is the OpenAI-shaped family — /models, Bearer, and the
	// images, video, speech, transcription, embedding, rerank, and
	// decisions surfaces. Every OpenAI-compatible host and every
	// aggregator is here, whatever text wire its turns use.
	APIOpenAI APIFamily = "openai"
	// APIAnthropic is Anthropic's own surface: its /v1/models and
	// /v1/messages, and no generation or embedding surface.
	APIAnthropic APIFamily = "anthropic"
	// APIGemini is a generateContent base: the model is addressed in the
	// path, x-goog-api-key, and Gemini's own media surfaces.
	APIGemini APIFamily = "gemini"
)
