package valueobject

import (
	"context"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ModelCallErrorRunes bounds the public error message a ModelCall keeps:
// the stored row stays a summary, never a copy of the failure's detail.
const ModelCallErrorRunes = 500

// CutErrorMessage bounds a message destined for ModelCall.Error to
// ModelCallErrorRunes runes, ellipsizing the cut.
func CutErrorMessage(s string) string {
	if utf8.RuneCountInString(s) <= ModelCallErrorRunes {
		return s
	}
	r := []rune(s)
	return string(r[:ModelCallErrorRunes-1]) + "…"
}

// ModelCall is one recorded model call — a provider request the harness
// made, or one agent turn — the telemetry row behind the owner's usage
// pages. Token counters follow the Usage convention: Input is the
// UNCACHED input count. CostUSD is nil when no price is known: a harness
// call on a model with no price set (all four rates zero), or an agent
// turn whose agent reports none, that no estimate has priced since — an
// agent row otherwise holds the agent-reported per-turn cost in USD.
// RawTokenUsage is the token accounting exactly as one runtime reported it.
// A nil counter means the runtime did not report it; a non-nil zero is a
// reported zero. Usage stays the normalized accounting — this struct only
// preserves what the wire said.
type RawTokenUsage struct {
	Input              *int `json:"input"`
	CacheRead          *int `json:"cacheRead"`
	CacheWrite         *int `json:"cacheWrite"`
	CacheCreationInput *int `json:"cacheCreationInput"`
	Output             *int `json:"output"`
	Total              *int `json:"total"`
}

type ModelCall struct {
	ID             int64
	At             time.Time
	ConversationID string
	Runtime        enum.Runtime // harness | agent
	RuntimeID      string       // provider id or agent id
	Model          string
	// Service is the billing service the call's provider endpoint belonged
	// to when the call was dispatched — openai_api, chatgpt_plan, other —
	// so the same provider id and model never merge a ChatGPT-plan row
	// into an OpenAI-API one after the endpoint is edited. Agent calls
	// and rows written before the column existed read unknown.
	Service      enum.ProviderService
	Purpose      enum.CallPurpose
	Stream       bool
	Failed       bool
	StatusCode   int
	ErrorKind    string
	Error        string // public apperror message, cut to 500 runes
	FinishReason string
	Input        int // uncached input
	CacheRead    int
	CacheWrite   int
	Output       int
	// MediaInput is the part of Input that was images or audio, which some
	// makers price apart from text.
	MediaInput int
	// OutputEstimated marks Output as an estimate — bytes/4 of what an ACP
	// turn streamed — rather than a provider-reported count.
	OutputEstimated bool
	// Units is what the call is billed by where tokens are not the measure.
	Units CallUnits
	// Resolution is the image or video size asked for, "" when none was.
	Resolution string
	CostUSD    *float64
	// CostEstimated marks CostUSD as a public or API price for the call
	// rather than a charge: nobody reported a price, or the call drew on a
	// subscription that bills flat.
	CostEstimated bool
	// EstimateEligible records whether a later catalog estimate may price
	// this call's nil cost — decided when the call was recorded, so a
	// provider edited afterwards never rewrites what the call could have
	// been priced by. Rows written before the column existed read false:
	// unknown, hence never estimated.
	EstimateEligible bool
	DurationMS       int64
	TTFTMS           int64
	// ModelMS is the time the model had the work, the basis of the row's
	// speed: the whole request for a harness row, the turn less its tool
	// runs and owner waits for an agent row. 0 when unmeasured, or when the
	// agent's reported Output covers only part of the turn.
	ModelMS         int64
	RequestBytes    int
	Messages        int
	Tools           int
	ToolSchemaBytes int
	RawUsage        RawTokenUsage
}

// CallUnits counts what a call produced or consumed besides tokens. Zero
// means the call has none of it, or nobody could measure it.
type CallUnits struct {
	Images     int
	Characters int
	Seconds    float64
	Searches   int
}

// AgentTurnTelemetry is what an ACP session's update stream let one prompt
// measure: the wait for the agent's first activity, the time the model had
// the work, and an estimate of what it generated (bytes/4 of the streamed
// reasoning, tool arguments, and answer text — the same heuristic as
// Conversation.EstimatedTokens).
type AgentTurnTelemetry struct {
	TTFTMS         int64
	ModelMS        int64
	StreamedTokens int
	// Model is the model the agent reports it served the prompt with; empty when it reports none.
	Model    string
	RawUsage RawTokenUsage
}

// CountAgentPrompt fills an agent row with what one prompt reported and what
// was measured beside it. The output is an estimate only when the agent
// reported none, and the row says so, so no reader mistakes it for
// accounting. A report that covers part of the work stays, but the whole
// prompt's model time would make a false speed beside it.
func (c *ModelCall) CountAgentPrompt(usage Usage, t AgentTurnTelemetry) {
	c.Input, c.CacheRead, c.CacheWrite, c.Output = usage.InputTokens(), usage.CacheReadTokens(), usage.CacheWriteTokens(), usage.OutputTokens()
	c.RawUsage, c.TTFTMS, c.ModelMS = t.RawUsage, t.TTFTMS, t.ModelMS
	generated, estimated := t.GeneratedTokens(c.Output)
	switch {
	case !estimated:
	case c.Output == 0:
		c.Output, c.OutputEstimated = generated, true
	default:
		c.ModelMS = 0
	}
}

// GeneratedTokens answers how many tokens the turn generated, given the
// output count the agent reported. The report wins unless it is absent or
// the turn visibly streamed more than half again as much: some agents report
// only their last model request, and the estimate is then the closer number.
// The margin keeps the estimate's own error from overruling a full report.
func (t AgentTurnTelemetry) GeneratedTokens(reported int) (tokens int, estimated bool) {
	if t.StreamedTokens*2 > reported*3 {
		return t.StreamedTokens, true
	}
	return reported, false
}

// callPurposeKey tags a context with the purpose of the model calls made
// under it. Unexported: callers go through WithCallPurpose/CallPurposeOf.
type callPurposeKey struct{}

// WithCallPurpose tags ctx so provider calls made under it record purpose
// p in their ModelCall. The application layer sets it where a use case
// knows why it is calling (a turn, a compaction, a title, the guard);
// everything untagged reads as utility.
func WithCallPurpose(ctx context.Context, p enum.CallPurpose) context.Context {
	return context.WithValue(ctx, callPurposeKey{}, p)
}

// CallPurposeOf answers the purpose ctx carries, utility when it carries
// none.
func CallPurposeOf(ctx context.Context) enum.CallPurpose {
	if ctx == nil {
		return enum.CallPurposeUtility
	}
	if p, ok := ctx.Value(callPurposeKey{}).(enum.CallPurpose); ok && p != "" {
		return p
	}
	return enum.CallPurposeUtility
}

// callRoomKey tags a context with the thread the model call under it belongs
// to. Unexported: callers go through WithCallRoom/CallRoom.
type callRoomKey struct{}

// WithCallRoom names the thread a model call belongs to where the call runs
// on a throwaway conversation; "" says it belongs to none.
func WithCallRoom(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, callRoomKey{}, id)
}

// CallRoom answers the thread WithCallRoom named, ok=false when nothing did.
func CallRoom(ctx context.Context) (id string, ok bool) {
	if ctx == nil {
		return "", false
	}
	id, ok = ctx.Value(callRoomKey{}).(string)
	return id, ok
}

// UsageTotals aggregates a set of model calls. CostUSD sums the non-null
// costs; Priced counts the calls that carried one. TTFTMS sums only over
// calls with a TTFT sample (ttft_ms > 0), counted by TTFTCount.
type UsageTotals struct {
	Requests   int64
	Failed     int64
	Input      int64
	CacheRead  int64
	CacheWrite int64
	Output     int64
	CostUSD    float64
	Priced     int64
	// Estimated counts calls whose cost is an estimate; a subset of Priced.
	// EstimatedCostUSD is their part of CostUSD.
	Estimated        int64
	EstimatedCostUSD float64
	// The Units sums over the calls that carried them.
	Images     int64
	Characters int64
	Seconds    float64
	Searches   int64
	DurationMS int64
	TTFTMS     int64
	TTFTCount  int64
}

// Add sums o into t.
func (t *UsageTotals) Add(o UsageTotals) {
	t.Requests += o.Requests
	t.Failed += o.Failed
	t.Input += o.Input
	t.CacheRead += o.CacheRead
	t.CacheWrite += o.CacheWrite
	t.Output += o.Output
	t.CostUSD += o.CostUSD
	t.Priced += o.Priced
	t.Estimated += o.Estimated
	t.EstimatedCostUSD += o.EstimatedCostUSD
	t.Images += o.Images
	t.Characters += o.Characters
	t.Seconds += o.Seconds
	t.Searches += o.Searches
	t.DurationMS += o.DurationMS
	t.TTFTMS += o.TTFTMS
	t.TTFTCount += o.TTFTCount
}

// UsageBucket is one time bucket's totals for one runtime/service/model
// triple — service keeps same-named provider routes apart.
type UsageBucket struct {
	Start     time.Time
	Runtime   enum.Runtime
	RuntimeID string
	Model     string
	Service   enum.ProviderService
	UsageTotals
}

// UsageGroup is the totals for one runtime/service/model triple over a
// window.
type UsageGroup struct {
	Runtime   enum.Runtime
	RuntimeID string
	Model     string
	Service   enum.ProviderService
	UsageTotals
}

// UsageModelsOther is the folded remainder of a usage report's model
// breakdown: the summed totals of every model group past the report's
// cap, plus Count — how many groups folded into it. It carries the same
// numeric fields a model group does, minus the group identity.
type UsageModelsOther struct {
	UsageTotals
	Count int64
}

// PurposeUsage is the totals for one call purpose over a window.
type PurposeUsage struct {
	Purpose enum.CallPurpose
	UsageTotals
}

// ThreadUsage is the totals for one conversation over a window.
type ThreadUsage struct {
	ConversationID string
	UsageTotals
}

// UnpricedModel names one group of calls an estimate may price: the same
// model, asked for the same kind of work at the same size.
type UnpricedModel struct {
	Runtime    enum.Runtime
	RuntimeID  string
	Model      string
	Purpose    enum.CallPurpose
	Resolution string
}

// UsageReport is the full telemetry aggregation over one window: the
// window totals, the time series, and the per-model, per-purpose and
// per-thread breakdowns.
type UsageReport struct {
	Totals      UsageTotals
	Series      []UsageBucket
	Models      []UsageGroup
	ModelsOther *UsageModelsOther
	Purposes    []PurposeUsage
	Threads     []ThreadUsage
}
