package coretext

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// TokenCount reads a wire token counter that may be absent, treating absence
// as the normalized zero. RawUsage keeps the absence separately.
func TokenCount(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}

// FirstCount picks one counter among the places a provider may report it:
// the first that counts something, else the first reported at all. Gateways
// repeat one number under several spellings, so they are never added up.
func FirstCount(counts ...*int) *int {
	var reported *int
	for _, n := range counts {
		if n != nil && *n != 0 {
			return n
		}
		if reported == nil {
			reported = n
		}
	}
	return reported
}

// WrittenWithin reads a cache write as part of an inclusive input total. A
// gateway that counts writes outside its total keeps its answer: only the
// part that fits leaves the uncached input.
func WrittenWithin(total, cacheRead, cacheWrite *int) int {
	return min(TokenCount(cacheWrite), max(0, TokenCount(total)-TokenCount(cacheRead)))
}

// Attempt accumulates the per-request metrics one provider call leaves
// behind: Send constructs it just before the POST (the clock starts there),
// the stream reader calls MarkFirst on the first payload event, and Record
// writes the call's telemetry row (model_calls, migration 0034) when the
// attempt settles — success or failure. Only request metadata and counters
// ride here — never bodies, headers, or message content.
type Attempt struct {
	provider        string
	model           entity.Model
	stream          bool
	requestBytes    int
	messages        int
	tools           int
	toolSchemaBytes int
	// byPlan and estimateEligible are the provider's cost decisions
	// captured at dispatch: a provider edited later never rewrites what
	// this call could have been priced by. service is the endpoint's
	// billing service captured the same way, so telemetry keeps
	// ChatGPT-plan and OpenAI-API rows of one provider id apart.
	byPlan           bool
	estimateEligible bool
	service          enum.ProviderService

	start    time.Time
	first    time.Time
	rawUsage valueobject.RawTokenUsage
}

// NewAttempt opens the metrics window for one send. messages is the wire
// message count (body.Messages/Contents/Input — the entries the provider
// parses), toolCount the number of tool schemas the request declares
// (Gemini wraps every declaration in one tools entry, so it is counted
// separately from the wire list), and toolSchemas that wire list — its
// marshaled size is measured here so adapters stay free of byte
// accounting. The model itself (not just its id) rides along so Record
// can price the attempt from the model's rate card.
func NewAttempt(prov *aggregate.Provider, model entity.Model, stream bool, requestBytes, messages, toolCount int, toolSchemas any) *Attempt {
	a := &Attempt{
		provider:         prov.ID(),
		model:            model,
		stream:           stream,
		requestBytes:     requestBytes,
		messages:         messages,
		tools:            toolCount,
		byPlan:           prov.BillsByPlan(),
		estimateEligible: prov.AllowsCatalogCostEstimate(),
		service:          prov.ServiceKind(),
		start:            time.Now(),
	}
	if toolCount > 0 {
		if raw, err := json.Marshal(toolSchemas); err == nil {
			a.toolSchemaBytes = len(raw)
		}
	}
	return a
}

// MarkFirst stamps the stream's first payload — the TTFT sample. The first
// call wins; keepalive-only deliveries never reach it (readers gate on a
// non-empty event before marking), and a stream that dies before its first
// event leaves ttft at zero, same as a unary call.
func (a *Attempt) MarkFirst() {
	if a == nil || !a.first.IsZero() {
		return
	}
	a.first = time.Now()
}

// CaptureRawUsage merges one usage snapshot exactly as the wire reported it:
// each reported counter replaces the prior value, including an explicit zero,
// while an absent counter keeps the earlier snapshot's value.
func (a *Attempt) CaptureRawUsage(u valueobject.RawTokenUsage) {
	if a == nil {
		return
	}
	if u.Input != nil {
		a.rawUsage.Input = u.Input
	}
	if u.CacheRead != nil {
		a.rawUsage.CacheRead = u.CacheRead
	}
	if u.CacheWrite != nil {
		a.rawUsage.CacheWrite = u.CacheWrite
	}
	if u.CacheCreationInput != nil {
		a.rawUsage.CacheCreationInput = u.CacheCreationInput
	}
	if u.Output != nil {
		a.rawUsage.Output = u.Output
	}
	if u.Total != nil {
		a.rawUsage.Total = u.Total
	}
}

// Record writes the attempt's telemetry row. err is the Send result: nil
// reports the committed reply's verdict and counters; non-nil reports
// status/error_kind instead — a failed attempt still carries the usage
// the provider reported, for an empty answer or a canceled stream's
// partial reply. Token counters
// are the usage the attempt answered with, so earlier turns never leak
// into this call's row. Cost is priced from the model's rate card over
// those counters, and marked an estimate when the provider bills a plan
// instead; a model with all four rates zero records a nil cost
// (unknown, not free). EstimateEligible rides the row so a later catalog
// estimate knows whether it may price that nil cost. Diagnostics never break a send:
// a nil store, conversation, or receiver is a no-op, a Record error is
// swallowed, and the insert rides WithoutCancel so a canceled turn still
// records. A panic unwinding through the caller's defer arrives as a nil
// err and records "ok" — the crash itself is the louder signal there; the
// row only claims a verdict for attempts that returned.
func (a *Attempt) Record(ctx context.Context, calls drepo.ModelCalls, conv *aggregate.Conversation, reply entity.TextReply, err error) {
	if a == nil || calls == nil || conv == nil {
		return
	}
	input := reply.Usage.InputTokens()
	cacheRead := reply.Usage.CacheReadTokens()
	cacheWrite := reply.Usage.CacheWriteTokens()
	output := reply.Usage.OutputTokens()
	conversationID := conv.ID()
	if room, ok := valueobject.CallRoom(ctx); ok {
		conversationID = room
	}
	call := valueobject.ModelCall{
		At:               a.start,
		ConversationID:   conversationID,
		Runtime:          enum.RuntimeHarness,
		RuntimeID:        a.provider,
		Model:            a.model.ID(),
		Purpose:          valueobject.CallPurposeOf(ctx),
		Stream:           a.stream,
		StatusCode:       http.StatusOK,
		FinishReason:     a.finishReason(reply),
		Input:            input,
		CacheRead:        cacheRead,
		CacheWrite:       cacheWrite,
		Output:           output,
		DurationMS:       a.elapsed().Milliseconds(),
		ModelMS:          a.elapsed().Milliseconds(),
		TTFTMS:           a.ttft().Milliseconds(),
		RequestBytes:     a.requestBytes,
		Messages:         a.messages,
		Tools:            a.tools,
		ToolSchemaBytes:  a.toolSchemaBytes,
		Service:          a.service,
		EstimateEligible: a.estimateEligible,
		RawUsage:         a.rawUsage,
	}
	if pricing := a.model.Pricing(); pricing.InputPerM() != 0 || pricing.OutputPerM() != 0 || pricing.CacheReadPerM() != 0 || pricing.CacheWritePerM() != 0 {
		if usage, uerr := valueobject.NewUsage(input, cacheRead, cacheWrite, output); uerr == nil {
			cost := pricing.Cost(usage)
			call.CostUSD, call.CostEstimated = &cost, a.byPlan
		}
	}
	if err != nil {
		appErr := apperror.As(err)
		call.Failed = true
		call.StatusCode = appErr.StatusCode()
		call.ErrorKind = apperror.TelemetryKind(err)
		call.Error = valueobject.CutErrorMessage(appErr.Error())
	}
	_ = calls.Record(context.WithoutCancel(ctx), call)
}

// elapsed is the attempt wall time; a zero start means the window never
// opened and reports 0 rather than a bogus duration.
func (a *Attempt) elapsed() time.Duration {
	if a.start.IsZero() {
		return 0
	}
	return time.Since(a.start)
}

// ttft is the wait for the first stream payload; 0 on unary sends and on
// streams that never delivered an event.
func (a *Attempt) ttft() time.Duration {
	if a.first.IsZero() || a.start.IsZero() {
		return 0
	}
	return a.first.Sub(a.start)
}

// finishReason reads the verdict off the reply's message — an attempt that
// kept none cannot leak an older turn's finish into its row. A partial
// (canceled) commit carries no verdict and reports "".
func (a *Attempt) finishReason(reply entity.TextReply) string {
	if reply.Message == nil || reply.Message.Role() != enum.RoleAssistant {
		return ""
	}
	return reply.Message.FinishReason().String()
}
