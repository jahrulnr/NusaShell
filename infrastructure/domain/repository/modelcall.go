package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ModelCallFilter scopes model-call reads and aggregations. Empty fields
// (and a nil Failed) match everything.
type ModelCallFilter struct {
	Runtime   enum.Runtime // "" = any
	RuntimeID string       // provider id or agent id
	Model     string
	// Service narrows to one captured billing service (enum.ProviderService);
	// "" = any. It travels with the model triple so a selected group never
	// folds a ChatGPT-plan row into an OpenAI-API one — or an old unknown
	// row into either.
	Service        enum.ProviderService
	Purpose        enum.CallPurpose // "" = any
	ConversationID string
	Failed         *bool // nil = any
}

// ModelCallQuery reads calls newest first. Before > 0 pages older rows
// (id < Before); a zero From/To leaves that end of the window unbounded.
// Limit is clamped by the repository (default 50, max 200).
type ModelCallQuery struct {
	From   time.Time
	To     time.Time
	Before int64
	Limit  int
	Filter ModelCallFilter
}

// UsageQuery aggregates calls in [From, To). Bucket is the series width
// (1h or 24h); Offset shifts bucket boundaries so day buckets start at
// local midnight in the zone the offset came from. TopThreads caps the
// per-thread breakdown.
type UsageQuery struct {
	From       time.Time
	To         time.Time
	Bucket     time.Duration
	Offset     time.Duration
	Filter     ModelCallFilter
	TopThreads int
}

// ModelCalls is the telemetry store: one durable row per model call
// (migration 0034), kept 90 days by the application layer's prune loop.
type ModelCalls interface {
	// Record appends one call's row.
	Record(ctx context.Context, c valueobject.ModelCall) error
	// List answers calls newest first.
	List(ctx context.Context, q ModelCallQuery) ([]valueobject.ModelCall, error)
	// Usage aggregates the window: totals, series, and breakdowns.
	Usage(ctx context.Context, q UsageQuery) (valueobject.UsageReport, error)
	// Prune deletes rows older than before and answers how many went.
	Prune(ctx context.Context, before time.Time) (int64, error)
}

// ModelCallCosts fills in the cost of calls recorded without one.
type ModelCallCosts interface {
	// UnpricedModels lists the models that have calls an estimate may price:
	// a text call with tokens, no cost, and a reported output count.
	UnpricedModels(ctx context.Context) ([]valueobject.UnpricedModel, error)
	// EstimateCost prices every such call of one model from the rate card,
	// marks the costs as estimates, and answers how many calls it priced. A
	// cost already on a row is never changed.
	EstimateCost(ctx context.Context, m valueobject.UnpricedModel, p valueobject.Pricing) (int64, error)
}
