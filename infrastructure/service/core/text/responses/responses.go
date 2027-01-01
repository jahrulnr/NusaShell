// Package textresponses is the OpenAI /v1/responses adapter. The wire is
// typed output items end to end: reasoning blobs and server-tool items
// replay verbatim (encrypted reasoning is bound to the exact bytes),
// function_call/function_call_output pair on call_id, and usage counters
// are inclusive — input_tokens already contains the cached share.
package textresponses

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
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

// Service is the stateless translator for this wire — endpoint,
// credentials, and stream preference are read from the provider argument
// of every Send, so one instance serves every responses-style provider.
type Service struct {
	client    *http.Client
	log       drepo.Logger
	calls     drepo.ModelCalls
	referer   string
	title     string
	fileRoot  string
	fileStore drepo.Workspace
	readers   wire.Readers
	idle      time.Duration
}

// New builds the service — Options only; providers arrive per Send.
func New(opts coretext.Options) *Service {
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
	return &Service{
		client:    client,
		log:       opts.Logger,
		calls:     opts.Calls,
		referer:   opts.Referer,
		title:     opts.Title,
		fileRoot:  opts.FileRoot,
		fileStore: opts.FileStore,
		readers:   opts.MediaReaders,
		idle:      time.Duration(svcCfg.IdleTimeout),
	}
}

// codexPlanEndpoint reports whether the provider endpoint is the
// ChatGPT-plan Codex backend — the surface that requires the codex
// originator, product-sku, and session headers. The rule keys on the endpoint
// host, like the OpenCode session rule, so a lookalike host never
// inherits them. Pure predicate: testable without a live ChatGPT host.
func codexPlanEndpoint(endpoint string) bool {
	return enum.ChatGPT.MatchesEndpoint(endpoint)
}

// Send performs one responses attempt — request marshal, POST, decode — and
// answers what came back. It reads conv and never changes it. Stream mode is
// selected by prov; events reach onEvent uniformly either way.
func (s *Service) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, key string, accountID string, model entity.Model, onEvent event.TurnEventHandler) (reply entity.TextReply, retErr error) {
	stream := prov.StreamMode()
	body, err := encodeRequest(conv, model, stream, wire.MediaRoot{Dir: coretext.FileRoot(conv, s.fileRoot), Store: s.fileStore, Readers: s.readers}, prov.Endpoint())
	if err != nil {
		return reply, err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return reply, err
	}
	s.logAppend(ctx, "provider.request", json.RawMessage(raw))

	att := coretext.NewAttempt(prov, model, stream, len(raw), len(body.Input), len(body.Tools), body.Tools)
	defer func() { att.Record(ctx, s.calls, conv, reply, retErr) }()

	// prov.Endpoint() is the provider's base URL (e.g.
	// https://api.openai.com/v1); this wire lives at /responses under it.
	url := strings.TrimRight(prov.Endpoint(), "/") + "/responses"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return reply, err
	}
	req.Header.Set("User-Agent", wire.UserAgent())
	// Bearer auth is canonical on this surface.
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
	if accountID != "" {
		req.Header.Set("ChatGPT-Account-ID", accountID)
	}
	if codexPlanEndpoint(prov.Endpoint()) {
		req.Header.Set("originator", "codex_cli_rs")
		req.Header.Set("OAI-Product-Sku", "codex")
		// This backend routes by the session-id header, not by the body's
		// prompt_cache_key: without it each request lands on an arbitrary
		// machine and misses the cache the previous one wrote. Keep it equal
		// to PromptCacheKey, as the Codex CLI does.
		req.Header.Set("session-id", conv.ID())
		req.Header.Set("thread-id", conv.ID())
		req.Header.Set("x-client-request-id", conv.ID())
	}

	resp, err := coretext.DoRequest(ctx, s.client, req)
	if err != nil {
		return reply, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := wire.ReadBody(ctx, resp.Body, s.idle)
		s.logAppend(ctx, "provider.error", map[string]any{
			"status": resp.StatusCode, "request_id": resp.Header.Get("x-request-id"), "body": json.RawMessage(raw),
		})
		return reply, wire.WithRetryAfter(statusError(resp.StatusCode, raw), wire.RetryAfter(resp.Header.Get("Retry-After")))
	}

	if stream {
		return s.streamResponse(ctx, resp, conv, onEvent, att)
	}
	return s.unaryResponse(ctx, resp, conv, onEvent, att)
}

// CanPingCache reports whether the request may be repeated with a small
// output cap and read the same cached prefix. The ChatGPT-plan backend
// takes no output cap at all, and a configured responses.max_output_tokens
// escape hatch would land verbatim beside the cap and change the body.
func (s *Service) CanPingCache(prov *aggregate.Provider, model entity.Model) bool {
	if codexPlanEndpoint(prov.Endpoint()) {
		return false
	}
	_, ok := model.OptionalContent()["responses.max_output_tokens"]
	return !ok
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
		"body":       json.RawMessage(raw),
	})
	var rb ResponseBody
	if err := json.Unmarshal(raw, &rb); err != nil {
		return reply, apperror.New(502, "malformed upstream body", err)
	}
	att.CaptureRawUsage(rb.Usage.rawUsage())
	if rb.Status == "failed" {
		// Same payload shape as the streamed response.failed event —
		// streamFailure owns the routing remaps for both.
		return reply, wire.WithRetryAfter(streamFailure(&rb, raw), wire.RetryAfter(resp.Header.Get("Retry-After")))
	}
	// Usage first: a reply the checks below refuse was billed all the same.
	usage, err := decodeUsage(rb.Usage)
	if err != nil {
		return reply, err
	}
	reply.Usage = usage
	msg, meta, err := decodeResponse(&rb)
	if err != nil {
		return reply, err
	}
	if err := coretext.EmptyAnswerError(ctx, msg, meta.artifacts, "", []json.RawMessage{raw}); err != nil {
		return reply, err
	}
	reply.Message = &msg
	if meta.reasoning != "" {
		// decodeResponse collects summary_text parts from this response.
		emit(onEvent, event.NewReasoningSummaryEvent(meta.reasoning))
	}
	emit(onEvent, event.NewDeltaEvent(msg.Content()))
	coretext.Finish(onEvent, msg, usage, nil)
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
