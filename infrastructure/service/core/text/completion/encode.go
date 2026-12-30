package textcompletion

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// encodeRequest maps domain state onto the wire body. Attachments are
// resolved to sendable form here (data:/https passthrough, file:// read +
// base64) — the domain stores references only.
func encodeRequest(conv *aggregate.Conversation, model entity.Model, stream bool, fileRoot wire.MediaRoot, endpoint string) (*RequestBody, error) {
	body := &RequestBody{Model: model.ID(), Stream: stream}
	body.PromptCacheKey = conv.ID()
	// The TTL object is opt-in twice: the owner configured a token AND this
	// model's catalog declares it. Support is that declaration — the provider
	// name, the endpoint host, and the model id are not evidence. A turn whose
	// provider already refused the object never sends it again, and a declared
	// token outside the contract's vocabulary is ignored rather than forwarded.
	if ttl, ok := model.SentPromptCacheTTL(conv.PromptCacheRejected()); ok {
		body.PromptCacheOption = &RequestPromptCacheOption{TTL: ttl}
	}
	if stream {
		body.StreamOptions = &StreamOptions{IncludeUsage: true} // else usage never arrives
	}

	if sp := conv.SystemPrompt(); sp != "" {
		body.Messages = append(body.Messages, MessageBody{Role: enum.RoleSystem.String(), Content: sp})
	}
	history := conv.ModelReplay()
	for _, m := range history {
		msgs, err := encodeMessage(m, model, fileRoot)
		if err != nil {
			return nil, err
		}
		body.Messages = append(body.Messages, msgs...)
	}
	for _, t := range conv.Tools() {
		if !t.CallableByAgent() {
			continue // system-only and disabled tools never reach the wire
		}
		var tb ToolBody
		tb.Type = "function"
		tb.Function.Name = t.Name()
		tb.Function.Description = t.Description()
		parameters := t.Parameters()
		if enum.OpenRouter.MatchesEndpoint(endpoint) {
			parameters = stripOpenRouterUnsupportedUniqueItems(parameters)
		}
		tb.Function.Parameters = parameters
		body.Tools = append(body.Tools, tb)
	}

	body.Temperature = model.Temperature()
	body.TopP = model.TopP()
	body.TopK = model.TopK()
	// An explicit cap shares the window with the prompt: write-path
	// validation compared it to the raw window only, so clamp it with
	// the shared rule before sending. Unset stays absent — this wire
	// does not require the field.
	if mt := model.MaxOutputTokens(); mt != nil {
		capN, err := coretext.MaxTokensOr(model, *mt, conv.EstimatedTokens())
		if err != nil {
			return nil, err
		}
		body.MaxTokens = &capN
	}
	body.PresencePenalty = model.PresencePenalty()
	body.FrequencyPenalty = model.FrequencyPenalty()
	body.Seed = model.Seed()
	body.Stop = model.StopSequences()
	if e := model.Effort(); !e.IsUnset() {
		body.ReasoningEffort = e.String() // OpenAI native; OpenRouter translates
	}
	if v := model.Verbosity(); v != "" {
		if body.Extra == nil {
			body.Extra = map[string]json.RawMessage{}
		}
		body.Extra["verbosity"] = json.RawMessage(`"` + v.String() + `"`)
	}
	// OpenRouter takes the summary detail beside reasoning_effort; OpenAI's
	// own chat completions has no such field, so no other host is sent it.
	if v := model.ReasoningSummary(); v != "" && model.Effort() != enum.EffortNone && enum.OpenRouter.MatchesEndpoint(endpoint) {
		if body.Extra == nil {
			body.Extra = map[string]json.RawMessage{}
		}
		body.Extra["reasoning"] = json.RawMessage(`{"summary":"` + v.String() + `"}`)
	}
	// An upstream pin routes an aggregator request to one named backend —
	// no silent fallback to a provider the user did not pick.
	if up := model.Upstream(); up != "" && enum.OpenRouter.MatchesEndpoint(endpoint) {
		pref, err := json.Marshal(map[string]any{
			"order":           []string{up},
			"allow_fallbacks": false,
		})
		if err == nil {
			if body.Extra == nil {
				body.Extra = map[string]json.RawMessage{}
			}
			body.Extra["provider"] = pref
		}
	}
	// On OpenAI the same pin names a processing lane instead of a backend.
	if tier, ok := enum.ParseServiceTier(model.Upstream()); ok && enum.OpenAI.MatchesEndpoint(endpoint) {
		if body.Extra == nil {
			body.Extra = map[string]json.RawMessage{}
		}
		body.Extra["service_tier"] = json.RawMessage(`"` + tier.String() + `"`)
	}
	// Adapter-namespaced escape hatch: "completion.<param>" lands verbatim.
	for k, v := range model.OptionalContent() {
		if name, ok := strings.CutPrefix(k, "completion."); ok {
			if body.Extra == nil {
				body.Extra = map[string]json.RawMessage{}
			}
			var raw json.RawMessage
			if err := json.Unmarshal([]byte(v), &raw); err != nil {
				raw, _ = json.Marshal(v) // not JSON → plain string value
			}
			body.Extra[name] = raw
		}
	}
	if err := encodeChatAudio(body, model, endpoint); err != nil {
		return nil, err
	}
	return body, nil
}

// OpenRouter can forward tool schemas to provider-specific validators. Liquid
// rejects the JSON Schema `uniqueItems` keyword, so omit that hint only on
// OpenRouter requests; keep the stored schema and other endpoints unchanged.
func stripOpenRouterUnsupportedUniqueItems(raw json.RawMessage) json.RawMessage {
	if !bytes.Contains(raw, []byte(`"uniqueItems"`)) {
		return raw
	}

	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err == nil && object != nil {
		changed := false
		if _, ok := object["uniqueItems"]; ok {
			delete(object, "uniqueItems")
			changed = true
		}
		for key, value := range object {
			stripped := stripOpenRouterUnsupportedUniqueItems(value)
			if !bytes.Equal(stripped, value) {
				object[key] = stripped
				changed = true
			}
		}
		if !changed {
			return raw
		}
		if out, err := json.Marshal(object); err == nil {
			return out
		}
		return raw
	}

	var array []json.RawMessage
	if err := json.Unmarshal(raw, &array); err == nil && array != nil {
		changed := false
		for i, value := range array {
			stripped := stripOpenRouterUnsupportedUniqueItems(value)
			if !bytes.Equal(stripped, value) {
				array[i] = stripped
				changed = true
			}
		}
		if !changed {
			return raw
		}
		if out, err := json.Marshal(array); err == nil {
			return out
		}
	}
	return raw
}

// encodeMessage emits one wire message for plain turns, or an assistant
// message followed by tool-role messages when it carries executed calls.
// A call's output attachments ride a synthetic user message: the
// chat-completions tool role is text-only, so the openclaw-style
// follow-up is the portable shape — Responses-style wires would put the
// parts inside function_call_output instead. Those follow-ups land after
// the whole tool block: strict providers require an uninterrupted run of
// tool messages behind tool_calls, so a media-bearing earlier call must
// not push its user message between two tool results.
func encodeMessage(m entity.Message, model entity.Model, fileRoot wire.MediaRoot) ([]MessageBody, error) {
	out := MessageBody{Role: m.Role().String()}
	var text strings.Builder
	text.WriteString(m.ModelText())

	switch {
	case len(m.Attachments()) > 0:
		parts := []any{}
		if text.String() != "" {
			parts = append(parts, map[string]any{"type": "text", "text": text.String()})
		}
		for _, a := range m.Attachments() {
			if !model.AcceptsInput(a.Modality()) {
				label := wire.Omitted(a, fileRoot.Readers)
				if model.RefusesInput(a.Modality()) {
					label = wire.Refused(a, fileRoot.Readers)
				}
				parts = append(parts, map[string]any{"type": "text", "text": label})
				continue
			}
			p, inline, err := encodeAttachment(a, fileRoot)
			if err != nil {
				label := "(media attachment unavailable)"
				if name := safeAttachmentName(a.Name()); name != "" {
					label = "(media attachment unavailable: " + name + ")"
				}
				parts = append(parts, map[string]any{"type": "text", "text": wire.WithSavedAt(label, a)})
				continue
			}
			if note := wire.Attached(a); inline && note != "" {
				parts = append(parts, map[string]any{"type": "text", "text": note})
			}
			parts = append(parts, p)
		}
		out.Content = parts
	default:
		out.Content = text.String()
	}

	for _, tc := range m.ToolCalls() {
		var wb ToolCallBody
		wb.ID = tc.ID()
		wb.Type = "function"
		wb.Function.Name = tc.Name()
		wb.Function.Arguments = tc.Input()
		out.ToolCalls = append(out.ToolCalls, wb)
	}
	// Replay artifacts: "completion.<field>" optionalContent → wire field.
	// reasoning_details is the structured payload (signatures and
	// encrypted blobs); reasoning is OpenRouter's plaintext alias and
	// reasoning_content is DeepSeek's. Prefer the structured details when
	// present — sending both forms duplicates the reasoning text.
	var plainReasoning, plainContent string
	for k, v := range m.OptionalContent() {
		switch k {
		case reasoningKey:
			plainReasoning = v
		case reasoningContentKey:
			plainContent = v
		case reasoningDetailsKey:
			if json.Valid([]byte(v)) {
				out.ReasoningDetails = json.RawMessage(v)
			}
		}
	}
	if len(out.ReasoningDetails) == 0 {
		if plainReasoning != "" {
			out.Reasoning = plainReasoning
		} else {
			out.ReasoningContent = plainContent
		}
	}

	msgs := []MessageBody{out}
	var media []MessageBody
	for _, tc := range m.ToolCalls() {
		content := tc.OutputWithUntrustedTagOrInterrupted()
		msgs = append(msgs, MessageBody{
			Role:       "tool",
			ToolCallID: tc.ID(),
			Content:    content,
		})
		if atts := tc.OutputAttachments(); len(atts) > 0 {
			// Per-attachment degrade at send time, not record time: the
			// bound model can change between turns, and a missing file
			// must not wedge the whole request. Notes about the result
			// belong to the tool output; a synthesized user message exists
			// only to carry media parts this wire cannot put in a tool
			// message — the call id keeps the pairing legible.
			var parts []any
			var notes []string
			for _, a := range atts {
				if !model.AcceptsInput(a.Modality()) {
					if model.RefusesInput(a.Modality()) {
						notes = append(notes, wire.Refused(a, fileRoot.Readers))
					} else {
						notes = append(notes, wire.WithSavedAt("("+a.Modality().String()+" output omitted: model does not accept it)", a))
					}
					continue
				}
				p, inline, err := encodeAttachment(a, fileRoot)
				if err != nil {
					label := "(media output unavailable)"
					if name := safeAttachmentName(a.Name()); name != "" {
						label = "(media output unavailable: " + name + ")"
					}
					notes = append(notes, wire.WithSavedAt(label, a))
					continue
				}
				if note := wire.Attached(a); inline && note != "" {
					parts = append(parts, map[string]any{"type": "text", "text": note})
				}
				parts = append(parts, p)
			}
			if len(notes) > 0 {
				msgs[len(msgs)-1].Content = content + "\n" + strings.Join(notes, "\n")
			}
			if len(parts) > 0 {
				parts = append([]any{map[string]any{"type": "text",
					"text": "Attached output from tool " + tc.Name() + " (call " + tc.ID() + "):"}}, parts...)
				media = append(media, MessageBody{Role: enum.RoleUser.String(), Content: parts})
			}
		}
	}
	return append(msgs, media...), nil
}

func safeAttachmentName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	if name == "." || name == "/" {
		return ""
	}
	return name
}

// encodeAttachment maps a stored URI to the wire content part for its
// modality. Audio must arrive as base64 — URL audio is rejected upstream.
// Pinned attachments verify here: a digest mismatch surfaces as a resolve
// error, which callers degrade or propagate as their contract dictates.
func encodeAttachment(a valueobject.Attachment, fileRoot wire.MediaRoot) (any, bool, error) {
	switch a.Modality() {
	case enum.ModalityImage:
		u, err := wire.ResolveURI(a, fileRoot)
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"type": "image_url", "image_url": map[string]any{"url": u}}, true, nil
	case enum.ModalityAudio:
		data, mediaType, err := wire.ResolveBase64(a, fileRoot)
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": data, "format": wire.FormatName(mediaType)}}, true, nil
	case enum.ModalityVideo:
		u, err := wire.ResolveURI(a, fileRoot)
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"type": "video_url", "video_url": map[string]any{"url": u}}, true, nil // OpenRouter extension
	default:
		// A chat-completions wire has no portable document part: OpenAI sends
		// "file", and DeepSeek answers `file content parts are not supported
		// here` for the whole turn — one relayed .md report killed the turn it
		// arrived in. Text the model can read is inlined instead, under the
		// prompt where it belongs; anything else is named, not silently dropped.
		text, inline, _ := wire.AttachmentText(a, fileRoot)
		return map[string]any{"type": "text", "text": text}, inline, nil
	}
}
