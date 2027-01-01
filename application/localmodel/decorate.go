package localmodel

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The decorators below wrap every port that can put content on a model
// wire. Each admits the call through the gate before delegating, so an
// unwrapped adapter is never reachable: composition wraps them all in one
// place. Offline engines (whisper, piper) are not wrapped — they run on
// this machine by construction.

// admit is the one check every model decorator runs first.
func admit(ctx context.Context, g *Gate, prov *aggregate.Provider, model entity.Model) error {
	if err := g.Admit(ctx, prov, model); err != nil {
		return err
	}
	if g.ready != nil && prov != nil {
		return g.ready(ctx, prov.ID())
	}
	return nil
}

// TextModel wraps a TextModelService, preserving the inner adapter's
// optional capabilities — CompactionSanitizer and CachePinger — only when
// it has them.
func TextModel(inner dservice.TextModelService, g *Gate) dservice.TextModelService {
	if _, ok := inner.(dservice.CompactionSanitizer); ok {
		return textModelSanitizer{inner: inner, gate: g}
	}
	return textModel{inner: inner, gate: g}
}

type textModel struct {
	inner dservice.TextModelService
	gate  *Gate
}

func (t textModel) Send(ctx context.Context, conv *aggregate.Conversation, prov *aggregate.Provider, key string, accountID string, model entity.Model, onEvent event.TurnEventHandler) (entity.TextReply, error) {
	if err := admit(ctx, t.gate, prov, model); err != nil {
		return entity.TextReply{}, err
	}
	return t.inner.Send(ctx, conv, prov, key, accountID, model, onEvent)
}

// CanPingCache forwards the inner adapter's answer; an inner adapter
// without the capability is never pinged.
func (t textModel) CanPingCache(prov *aggregate.Provider, model entity.Model) bool {
	p, ok := t.inner.(dservice.CachePinger)
	return ok && p.CanPingCache(prov, model)
}

type textModelSanitizer struct{ textModel }

func (t textModelSanitizer) SanitizeCompactedTail(tail []entity.Message) []entity.Message {
	return t.inner.(dservice.CompactionSanitizer).SanitizeCompactedTail(tail)
}

// Embedding wraps an EmbeddingModelService.
type embedding struct {
	inner dservice.EmbeddingModelService
	gate  *Gate
}

// Embedding returns the gate-wrapped embedding adapter.
func Embedding(inner dservice.EmbeddingModelService, g *Gate) dservice.EmbeddingModelService {
	return embedding{inner: inner, gate: g}
}

func (e embedding) Embed(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, texts []string, purpose dservice.EmbedPurpose) ([][]float32, error) {
	if err := admit(ctx, e.gate, prov, model); err != nil {
		return nil, err
	}
	return e.inner.Embed(ctx, prov, key, model, texts, purpose)
}

// Rerank wraps a RerankModelService.
type rerank struct {
	inner dservice.RerankModelService
	gate  *Gate
}

// Rerank returns the gate-wrapped rerank adapter.
func Rerank(inner dservice.RerankModelService, g *Gate) dservice.RerankModelService {
	return rerank{inner: inner, gate: g}
}

func (r rerank) Rerank(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, query string, documents []string) ([]float64, error) {
	if err := admit(ctx, r.gate, prov, model); err != nil {
		return nil, err
	}
	return r.inner.Rerank(ctx, prov, key, model, query, documents)
}

// Image wraps an ImageModelService.
type image struct {
	inner dservice.ImageModelService
	gate  *Gate
}

// Image returns the gate-wrapped image adapter.
func Image(inner dservice.ImageModelService, g *Gate) dservice.ImageModelService {
	return image{inner: inner, gate: g}
}

func (i image) GenerateImage(ctx context.Context, prov *aggregate.Provider, key, accountID string, model entity.Model, req dservice.ImageRequest) ([]dservice.Media, error) {
	if err := admit(ctx, i.gate, prov, model); err != nil {
		return nil, err
	}
	return i.inner.GenerateImage(ctx, prov, key, accountID, model, req)
}

// Speech wraps a SpeechModelService.
type speech struct {
	inner dservice.SpeechModelService
	gate  *Gate
}

// Speech returns the gate-wrapped speech adapter.
func Speech(inner dservice.SpeechModelService, g *Gate) dservice.SpeechModelService {
	return speech{inner: inner, gate: g}
}

func (s speech) Speak(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.SpeechRequest) (dservice.Media, error) {
	if err := admit(ctx, s.gate, prov, model); err != nil {
		return dservice.Media{}, err
	}
	return s.inner.Speak(ctx, prov, key, model, req)
}

// Transcription wraps a TranscriptionModelService.
type transcription struct {
	inner dservice.TranscriptionModelService
	gate  *Gate
}

// Transcription returns the gate-wrapped transcription adapter.
func Transcription(inner dservice.TranscriptionModelService, g *Gate) dservice.TranscriptionModelService {
	return transcription{inner: inner, gate: g}
}

func (t transcription) Transcribe(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.TranscriptionRequest) (string, error) {
	if err := admit(ctx, t.gate, prov, model); err != nil {
		return "", err
	}
	return t.inner.Transcribe(ctx, prov, key, model, req)
}

// Video wraps a VideoModelService.
type video struct {
	inner dservice.VideoModelService
	gate  *Gate
}

// Video returns the gate-wrapped video adapter.
func Video(inner dservice.VideoModelService, g *Gate) dservice.VideoModelService {
	return video{inner: inner, gate: g}
}

func (v video) GenerateVideo(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.VideoRequest, progress dservice.VideoProgress) (dservice.Media, error) {
	if err := admit(ctx, v.gate, prov, model); err != nil {
		return dservice.Media{}, err
	}
	return v.inner.GenerateVideo(ctx, prov, key, model, req, progress)
}

// Music wraps a MusicService.
type music struct {
	inner dservice.MusicService
	gate  *Gate
}

// Music returns the gate-wrapped music adapter.
func Music(inner dservice.MusicService, g *Gate) dservice.MusicService {
	return music{inner: inner, gate: g}
}

func (m music) Generate(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, req dservice.MusicRequest) (dservice.MusicResult, error) {
	if err := admit(ctx, m.gate, prov, model); err != nil {
		return dservice.MusicResult{}, err
	}
	return m.inner.Generate(ctx, prov, key, model, req)
}

// Description wraps a DescriptionModelService.
type description struct {
	inner dservice.DescriptionModelService
	gate  *Gate
}

// Description returns the gate-wrapped description adapter.
func Description(inner dservice.DescriptionModelService, g *Gate) dservice.DescriptionModelService {
	return description{inner: inner, gate: g}
}

func (d description) Describe(ctx context.Context, prov *aggregate.Provider, key, accountID string, model entity.Model, input dservice.Media, prompt string) (string, error) {
	if err := admit(ctx, d.gate, prov, model); err != nil {
		return "", err
	}
	return d.inner.Describe(ctx, prov, key, accountID, model, input, prompt)
}

// Decision wraps a DecisionModelService — the guard's Choose.
type decision struct {
	inner dservice.DecisionModelService
	gate  *Gate
}

// Decision returns the gate-wrapped decision adapter.
func Decision(inner dservice.DecisionModelService, g *Gate) dservice.DecisionModelService {
	return decision{inner: inner, gate: g}
}

func (d decision) Choose(ctx context.Context, prov *aggregate.Provider, key string, model entity.Model, q valueobject.ChoiceQuestion) (valueobject.ChoiceAnswer, error) {
	if err := admit(ctx, d.gate, prov, model); err != nil {
		return valueobject.ChoiceAnswer{}, err
	}
	return d.inner.Choose(ctx, prov, key, model, q)
}

// AgentRuntime wraps the prompt-sending methods of an AgentRuntime.
// Prompt and Steer carry room content to the agent; every other method —
// session bookkeeping, status, auth — passes through untouched.
type agentRuntime struct {
	dservice.AgentRuntime
	gate *Gate
}

// Agent returns the gate-wrapped agent runtime.
func Agent(inner dservice.AgentRuntime, g *Gate) dservice.AgentRuntime {
	return agentRuntime{AgentRuntime: inner, gate: g}
}

func (a agentRuntime) Prompt(ctx context.Context, p dservice.AgentPrompt, onEvent event.TurnEventHandler, approve dservice.Approver) error {
	if err := a.gate.AdmitAgent(ctx); err != nil {
		return err
	}
	return a.AgentRuntime.Prompt(ctx, p, onEvent, approve)
}

func (a agentRuntime) Steer(ctx context.Context, conversationID string, input valueobject.UserInput, record *entity.Message, appContext string, delivered func()) bool {
	if err := a.gate.AdmitAgent(ctx); err != nil {
		return false // the input stays with the caller, which sends it as a turn — refused there
	}
	return a.AgentRuntime.Steer(ctx, conversationID, input, record, appContext, delivered)
}
