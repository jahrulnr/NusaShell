// Package textcompletion is the OpenAI-shaped /chat/completions adapter —
// the widest wire in the ecosystem: OpenAI, OpenRouter, DeepSeek, Groq,
// xAI, Mistral, and the compatible long tail all speak it, so one adapter
// routes them all. Modality input rides as content parts; generation
// endpoints (images/audio/…) are separate families, not this wire.
package textcompletion

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// Service is the stateless translator for this wire — endpoint,
// credentials, and stream preference are read from the provider argument
// of every Send, so one instance serves every completion-style provider.
type Service struct {
	client    *http.Client
	log       drepo.Logger
	calls     drepo.ModelCalls
	referer   string
	title     string
	fileRoot  string
	fileStore drepo.Workspace
	outputs   drepo.ToolOutput
	readers   wire.Readers
	idle      time.Duration
}

// New builds the service — Options only; providers arrive per Send.
func New(opts coretext.Options) *Service {
	// Options map onto the service config section — zero fields take the
	// struct-tag defaults, so this adapter owns no literal of its own.
	svcCfg := config.ServiceConfig{
		ConnectTimeout: config.Duration(opts.ConnectTimeout),
		HeaderTimeout:  config.Duration(opts.HeaderTimeout),
		IdleTimeout:    config.Duration(opts.IdleTimeout),
	}
	svcCfg.Normalize()
	client := opts.Client
	if client == nil {
		client = coretext.NewModelClient(time.Duration(svcCfg.ConnectTimeout), time.Duration(svcCfg.HeaderTimeout))
	}
	idle := time.Duration(svcCfg.IdleTimeout)
	return &Service{
		client:    client,
		log:       opts.Logger,
		calls:     opts.Calls,
		referer:   opts.Referer,
		title:     opts.Title,
		fileRoot:  opts.FileRoot,
		fileStore: opts.FileStore,
		outputs:   opts.ToolOutputs,
		readers:   opts.MediaReaders,
		idle:      idle,
	}
}

// Send performs one completion attempt — request marshal, POST, decode —
// and answers what came back. It reads conv and never changes it. Stream
// mode is selected by prov; events reach onEvent uniformly either way.
func (s *Service) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, key string, accountID string, model entity.Model, onEvent event.TurnEventHandler) (reply entity.TextReply, retErr error) {
	// accountID is the ChatGPT account header; only the responses style sends it.
	stream := prov.StreamMode()
	// OpenRouter's audio surface answers only over SSE — a unary-preferred
	// provider still streams when the model declares audio output.
	if model.HasAudioOutput() && chatAudioSurfaceFor(prov.Endpoint()) == chatAudioOpenRouter {
		stream = true
	}
	body, err := encodeRequest(conv, model, stream, wire.MediaRoot{Dir: coretext.FileRoot(conv, s.fileRoot), Store: s.fileStore, Readers: s.readers}, prov.Endpoint())
	if err != nil {
		return reply, err
	}
	// The reply reports the ttl this request carries — the option the body
	// sends, "" when it sends none — so a retry without the option reports "".
	if body.PromptCacheOption != nil {
		reply.CacheTTL = enum.PromptCacheTTL(body.PromptCacheOption.TTL)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return reply, err
	}
	s.logAppend(ctx, "provider.request", json.RawMessage(raw))

	att := coretext.NewAttempt(prov, model, stream, len(raw), len(body.Messages), len(body.Tools), body.Tools)
	defer func() { att.Record(ctx, s.calls, conv, reply, retErr) }()

	// prov.Endpoint() is the provider's base URL (e.g. https://api.openai.com/v1);
	// this wire lives at /chat/completions under it.
	url := strings.TrimRight(prov.Endpoint(), "/") + "/chat/completions"
	resp, err := s.post(ctx, url, prov, key, conv, raw)
	if err != nil {
		return reply, err
	}

	if resp.StatusCode != http.StatusOK {
		failure, _ := wire.ReadBody(ctx, resp.Body, s.idle)
		_ = resp.Body.Close()
		s.logAppend(ctx, "provider.error", map[string]any{
			"status": resp.StatusCode, "request_id": resp.Header.Get("x-request-id"), "body": json.RawMessage(failure),
		})
		// Our own optional field can be refused by the provider: one more
		// attempt of the same post without it, and only while this call has
		// committed nothing (a 422 arrives before any output). The drop lasts
		// the turn — the reply carries it and the conversation records it, the
		// config key is untouched, so the next turn may send the option again.
		// There is no second retry.
		if body.PromptCacheOption != nil && resp.StatusCode == http.StatusUnprocessableEntity && promptCacheTTLRejected(failure) {
			reply.PromptCacheRejected = true
			s.logAppend(ctx, "provider.prompt_cache_rejected", map[string]any{
				"status": resp.StatusCode, "ttl": body.PromptCacheOption.TTL, "body": json.RawMessage(failure),
			})
			body.PromptCacheOption = nil
			reply.CacheTTL = ""
			if raw, err = json.Marshal(body); err != nil {
				return reply, err
			}
			s.logAppend(ctx, "provider.request", json.RawMessage(raw))
			if resp, err = s.post(ctx, url, prov, key, conv, raw); err != nil {
				return reply, err
			}
			if resp.StatusCode != http.StatusOK {
				failure, _ := wire.ReadBody(ctx, resp.Body, s.idle)
				_ = resp.Body.Close()
				s.logAppend(ctx, "provider.error", map[string]any{
					"status": resp.StatusCode, "request_id": resp.Header.Get("x-request-id"), "body": json.RawMessage(failure),
				})
				return reply, statusError(resp.StatusCode, wire.RetryAfter(resp.Header.Get("Retry-After")), failure)
			}
		} else {
			return reply, statusError(resp.StatusCode, wire.RetryAfter(resp.Header.Get("Retry-After")), failure)
		}
	}
	defer resp.Body.Close()

	var out entity.TextReply
	var err2 error
	if stream {
		out, err2 = s.streamResponse(ctx, resp, conv, onEvent, att)
	} else {
		out, err2 = s.unaryResponse(ctx, resp, conv, onEvent, att)
	}
	out.PromptCacheRejected = out.PromptCacheRejected || reply.PromptCacheRejected
	out.CacheTTL = reply.CacheTTL
	return out, err2
}

// CanPingCache reports whether the request may be repeated with a small
// output cap and read the same cached prefix: a configured
// completion.max_tokens or completion.max_completion_tokens escape hatch
// would land verbatim beside the cap and change the body.
func (s *Service) CanPingCache(_ *aggregate.Provider, model entity.Model) bool {
	optional := model.OptionalContent()
	_, maxTokens := optional["completion.max_tokens"]
	_, maxCompletion := optional["completion.max_completion_tokens"]
	return !maxTokens && !maxCompletion
}

// post sends one prepared body to the completion endpoint. A retry is the same
// request with a different body, so the headers are rebuilt per attempt rather
// than carried across it.
func (s *Service) post(ctx context.Context, url string, prov *aggregate.Provider, key string, conv *aggregate.Conversation, raw []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	if enum.OpenCode.MatchesEndpoint(prov.Endpoint()) {
		req.Header.Set("x-opencode-session", conv.ID())
	}
	if s.referer != "" {
		req.Header.Set("HTTP-Referer", s.referer)
	}
	if s.title != "" {
		req.Header.Set("X-Title", s.title)
	}
	resp, err := coretext.DoRequest(ctx, s.client, req)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// unaryResponse decodes the full body and answers the reply, emitting the
// synthetic delta+finished pair the port promises non-stream callers.
func (s *Service) unaryResponse(ctx context.Context, resp *http.Response, conv *aggregate.Conversation, onEvent event.TurnEventHandler, att *coretext.Attempt) (entity.TextReply, error) {
	var reply entity.TextReply
	raw, err := wire.ReadBody(ctx, resp.Body, s.idle)
	if err != nil {
		return reply, err
	}
	s.logAppend(ctx, "provider.response", map[string]any{
		"request_id": resp.Header.Get("x-request-id"),
		"model":      resp.Header.Get("openai-model"),
		"body":       json.RawMessage(raw),
	})
	var rb ResponseBody
	if err := json.Unmarshal(raw, &rb); err != nil {
		return reply, apperror.New(502, "malformed upstream body", err)
	}
	att.CaptureRawUsage(rb.Usage.rawUsage())
	// Some proxies answer errors as HTTP 200 with an {"error":{…}}
	// envelope — route them like a mid-stream error event, or the
	// turn reports "no choices" and discards the provider's error.
	if rb.Error != nil {
		return reply, statusError(statusHint(rb.Error), wire.RetryAfter(resp.Header.Get("Retry-After")), raw)
	}
	// Usage first: a reply the checks below refuse was billed all the same.
	usage, err := decodeUsage(rb.Usage)
	if err != nil {
		return reply, err
	}
	reply.Usage = usage
	if len(rb.Choices) == 0 {
		return reply, apperror.New(502, "upstream returned no choices", nil)
	}
	ch := rb.Choices[0]
	// A complete JSON body is this wire's settled terminal — a choice
	// without finish_reason still committed, so the verdict is stop.
	finish := ch.FinishReason
	if finish == "" {
		finish = "stop"
	}
	msg, err := decodeMessage(ch.Message, finish)
	if err != nil {
		return reply, err
	}
	// This wire's optionalContent is reasoning surfaces only — replay
	// metadata, never the answer — so it never counts as an artifact.
	if err := coretext.EmptyAnswerError(ctx, msg, false, "", []json.RawMessage{raw}); err != nil {
		return reply, err
	}
	var replyMedia *valueobject.Attachment
	if ch.Message.Audio != nil && ch.Message.Audio.Data != "" {
		att, err := s.keepChatAudio(ctx, conv, &msg, []string{ch.Message.Audio.Data})
		if err != nil {
			return reply, err
		}
		replyMedia = att
	}
	reply.Message = &msg
	// Preserve reasoning separately so the application can store it in
	// the message timeline and the delivery layer can render it. Prefer
	// the provider's plaintext field; older OpenRouter-shaped responses
	// may only carry the structured details array.
	reasoning := msg.OptionalContent()[reasoningKey]
	if reasoning == "" {
		reasoning = msg.OptionalContent()[reasoningContentKey]
	}
	if reasoning == "" {
		reasoning = reasoningTextFromDetails(json.RawMessage(msg.OptionalContent()[reasoningDetailsKey]))
	}
	if reasoning != "" {
		emit(onEvent, event.NewReasoningEvent(reasoning))
	}
	emit(onEvent, event.NewDeltaEvent(msg.Content()))
	coretext.Finish(onEvent, msg, usage, replyMedia)
	return reply, nil
}

func emit(h event.TurnEventHandler, e event.TurnEvent) {
	if h != nil {
		h(e)
	}
}

func (s *Service) logAppend(ctx context.Context, kind string, v any) {
	if s.log != nil {
		_ = s.log.Append(ctx, kind, v) // diagnostics must never break a send
	}
}
