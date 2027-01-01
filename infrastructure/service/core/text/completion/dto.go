package textcompletion

import (
	"maps"
	"strings"
)

import "encoding/json"

// Wire DTOs for the OpenAI-shaped /chat/completions surface — also spoken
// by OpenRouter, DeepSeek, Groq, and the compatible long tail. Field names
// here are wire names; domain mapping lives in encode/decode.

// RequestPromptCacheOption is the provider cache-control extension. It stays
// optional because providers disagree about the accepted TTL vocabulary; the
// request must not send it until capability and configuration are explicit.
type RequestPromptCacheOption struct {
	TTL string `json:"ttl,omitempty"`
}

// RequestBody is POST /chat/completions. Params are omitempty throughout —
// unset means "provider default", never send a zero.
type RequestBody struct {
	Model             string                     `json:"model"`
	PromptCacheKey    string                     `json:"prompt_cache_key,omitempty"`
	PromptCacheOption *RequestPromptCacheOption  `json:"prompt_cache_options,omitempty"`
	Messages          []MessageBody              `json:"messages"`
	Tools             []ToolBody                 `json:"tools,omitempty"`
	Stream            bool                       `json:"stream,omitempty"`
	Temperature       *float64                   `json:"temperature,omitempty"`
	TopP              *float64                   `json:"top_p,omitempty"`
	TopK              *int                       `json:"top_k,omitempty"` // OpenRouter extension
	MaxTokens         *int                       `json:"max_completion_tokens,omitempty"`
	PresencePenalty   *float64                   `json:"presence_penalty,omitempty"`
	FrequencyPenalty  *float64                   `json:"frequency_penalty,omitempty"`
	Seed              *int64                     `json:"seed,omitempty"`
	Stop              []string                   `json:"stop,omitempty"`
	ReasoningEffort   string                     `json:"reasoning_effort,omitempty"`
	StreamOptions     *StreamOptions             `json:"stream_options,omitempty"`
	Modalities        []string                   `json:"modalities,omitempty"`
	Audio             *AudioRequest              `json:"audio,omitempty"`
	Extra             map[string]json.RawMessage `json:"-"` // flattened at marshal
}

// AudioRequest is the chat audio output option. Voice and format are the
// adapter's fixed choice for every audio turn — constants, not settings.
type AudioRequest struct {
	Voice  string `json:"voice"`
	Format string `json:"format"`
}

// promptCacheTTLRejected reports whether an upstream 422 body names the TTL
// object. It names it when the detail carries prompt_cache_options, or the word
// ttl, or both 5m and 1h — the three ways the provider that rejected 30m said
// so. Tokens are compared whole, so "settle" is not "ttl" and a model id that
// happens to contain "ttl" is not an accusation.
func promptCacheTTLRejected(body []byte) bool {
	tokens := strings.FieldsFunc(strings.ToLower(string(body)), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_')
	})
	named := map[string]bool{}
	for _, t := range tokens {
		named[t] = true
	}
	return named["prompt_cache_options"] || named["ttl"] || (named["5m"] && named["1h"])
}

// MarshalJSON merges Extra into the top level — provider-specific params
// ride as raw JSON under their real wire names.
func (b RequestBody) MarshalJSON() ([]byte, error) {
	type alias RequestBody // avoid recursion; Extra stays out
	raw, err := json.Marshal(alias(b))
	if err != nil {
		return nil, err
	}
	if len(b.Extra) == 0 {
		return raw, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	maps.Copy(m, b.Extra)
	return json.Marshal(m)
}

// StreamOptions carries stream flags — providers only emit a final usage
// chunk when include_usage is set, so it always rides with stream:true.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// MessageBody is one wire message. Content is any: a bare string, or a
// parts array when the message carries attachments.
type MessageBody struct {
	Role             string          `json:"role"`
	Content          any             `json:"content,omitempty"`
	Refusal          string          `json:"refusal,omitempty"` // the provider's answer when it declines — display text, not an error
	ToolCalls        []ToolCallBody  `json:"tool_calls,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
	Reasoning        string          `json:"reasoning,omitempty"`         // OpenRouter plaintext reasoning
	ReasoningContent string          `json:"reasoning_content,omitempty"` // DeepSeek replay alias
	ReasoningDetails json.RawMessage `json:"reasoning_details,omitempty"` // OpenRouter structured replay
	Audio            *AudioReply     `json:"audio,omitempty"`             // response-only: the reply's spoken audio
}

// AudioReply is the audio a chat reply carries. Data is base64 audio —
// one blob on a complete message, or the joined delta.audio.data chunks
// on a stream — and Transcript the text of what was spoken.
type AudioReply struct {
	Data       string `json:"data"`
	Transcript string `json:"transcript"`
}

// ToolCallBody is a wire tool_call on an assistant message. Index appears
// only in streamed deltas (fragments addressed by position); omitted on
// complete messages.
type ToolCallBody struct {
	Index    *int   `json:"index,omitempty"`
	ID       string `json:"id"`
	Type     string `json:"type"` // always "function"
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"` // JSON string, may be malformed
	} `json:"function"`
}

// ToolBody is a wire tool schema.
type ToolBody struct {
	Type     string `json:"type"` // "function"
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	} `json:"function"`
}

// ResponseBody is the non-streamed answer — also the per-chunk shape when
// streaming (choices carry delta instead of message).
type ResponseBody struct {
	ID      string `json:"id"`
	Model   string `json:"model"` // actually-served model — aliases resolve upstream
	Choices []struct {
		Index        int         `json:"index"`
		Message      MessageBody `json:"message"`
		Delta        MessageBody `json:"delta"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Usage *UsageBody `json:"usage"`
	Error *ErrorBody `json:"error"` // mid-stream error events carry this
}

// UsageBody maps OpenAI/OpenRouter usage — prompt_tokens is the INCLUSIVE
// total (cached tokens are a subset), so decode goes through
// NewUsageFromTotal.
type UsageBody struct {
	PromptTokens     *int `json:"prompt_tokens"`
	CompletionTokens int  `json:"completion_tokens"`
	TotalTokens      int  `json:"total_tokens"`
	PromptDetails    struct {
		CachedTokens *int `json:"cached_tokens"`
		// OpenRouter and Venice report the cache write here, Alibaba and
		// Venice as the creation spelling.
		CacheWrite         *int `json:"cache_write_tokens"`
		CacheCreationInput *int `json:"cache_creation_input_tokens"`
	} `json:"prompt_tokens_details"`
	CacheWrite *int `json:"cache_write_tokens"`
	// LiteLLM and NanoGPT keep Anthropic's spelling beside the total.
	CacheCreationInput *int `json:"cache_creation_input_tokens"`
}

// ErrorBody is the error envelope shared by both providers.
type ErrorBody struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"` // string or int depending on provider
}
