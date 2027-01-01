// Package apptelemetry is the owner's read side over the model_calls
// ledger (migration 0034): usage aggregations over named ranges and the
// per-call listing, with room titles resolved beside each row. It also
// owns the ledger's retention — rows older than 90 days are pruned at
// start and daily after.
package apptelemetry

import (
	"context"
	"sync"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system"
	"github.com/jahrulnr/nusashell/infrastructure/system/serverlog"
)

// Retention is how long a model_calls row lives.
const Retention = 90 * 24 * time.Hour

// ThreadUsageView is one thread's totals with its resolved title;
// Deleted marks a room that no longer exists.
type ThreadUsageView struct {
	valueobject.ThreadUsage
	Title   string
	Deleted bool
}

// UsageView is one window's aggregation, ready for the transport: the
// window, its bucket starts (every bucket the window touches, empty
// ones included), the totals, the equal window right before it, and the
// breakdowns.
type UsageView struct {
	Range    string
	From     time.Time
	To       time.Time
	Bucket   time.Duration
	Zone     string
	Buckets  []time.Time
	Totals   valueobject.UsageTotals
	Previous valueobject.UsageTotals
	Series   []valueobject.UsageBucket
	Models   []valueobject.UsageGroup
	// ModelsOther folds every model group past the cap into one summed
	// row; nil when the breakdown fit. The previous window's breakdown
	// is capped the same way and carried for parity, though only its
	// totals render today.
	ModelsOther         *valueobject.UsageModelsOther
	PreviousModels      []valueobject.UsageGroup
	PreviousModelsOther *valueobject.UsageModelsOther
	Purposes            []valueobject.PurposeUsage
	Threads             []ThreadUsageView
}

// CallView is one recorded call with its room's resolved title.
type CallView struct {
	valueobject.ModelCall
	Title   string
	Deleted bool
}

// CallsView is one page of calls, newest first. Next is the last row's
// id when a full page came back (pass it as Before for the next page),
// nil at the end of the list.
type CallsView struct {
	Calls []CallView
	Next  *int64
}

// Options wires the telemetry use case's collaborators. Logs, Ring,
// StorageDir, and Version feed the server-log, diagnostics, and system
// surfaces; a nil Logs or Ring answers those reads as unavailable (503)
// while the ledger reads keep working.
type Options struct {
	Calls      drepo.ModelCalls
	Convs      drepo.Conversation
	Logs       drepo.LogReader
	Ring       *serverlog.Ring
	StorageDir string
	Version    string
	// Costs, Prices, and UnitPrices feed the cost estimate for calls
	// recorded as estimate-eligible whose provider or agent reported no
	// price: Prices lists text models, UnitPrices every other kind. A nil
	// Costs turns estimates off, a nil source those of its kind.
	Costs      drepo.ModelCallCosts
	Prices     func(ctx context.Context) ([]dservice.CatalogModel, error)
	UnitPrices func(ctx context.Context) (valueobject.UnitPriceList, error)
}

// App is the telemetry use case.
type App struct {
	calls      drepo.ModelCalls
	convs      drepo.Conversation
	logs       drepo.LogReader
	ring       *serverlog.Ring
	storageDir string
	version    string
	now        func() time.Time
	zone       *time.Location
	builtAt    time.Time

	storageMu    sync.Mutex
	storageCache []StoragePart
	storageTotal int64
	storageAt    time.Time

	costs      drepo.ModelCallCosts
	prices     func(ctx context.Context) ([]dservice.CatalogModel, error)
	unitPrices func(ctx context.Context) (valueobject.UnitPriceList, error)

	estimateMu sync.Mutex
	listsMu    sync.Mutex
	lists      priceLists
}

// New wires the use case over the telemetry store and the conversation
// repository the application already reads room metadata through. The
// zone is the machine's local zone (system.LocalTimezone), falling back
// to time.Local when it cannot be loaded.
func New(opts Options) *App {
	zone := time.Local
	if loc, err := time.LoadLocation(system.LocalTimezone()); err == nil {
		zone = loc
	}
	return &App{
		calls: opts.Calls, convs: opts.Convs, logs: opts.Logs, ring: opts.Ring,
		storageDir: opts.StorageDir, version: opts.Version,
		costs: opts.Costs, prices: opts.Prices, unitPrices: opts.UnitPrices,
		now: time.Now, zone: zone, builtAt: time.Now(),
	}
}

// RangeWindow resolves the telemetry pages' shared range name — the same
// `range` parameter every tab sends — into the window it means: its span
// and the series bucket width. Anything else is a 400. The guard audit
// listing reads the same page range through this function, so a tab never
// invents a second range format.
func RangeWindow(rangeName string) (span, bucket time.Duration, err error) {
	switch rangeName {
	case "", "7d":
		return 7 * 24 * time.Hour, 24 * time.Hour, nil
	case "24h":
		return 24 * time.Hour, time.Hour, nil
	case "30d":
		return 30 * 24 * time.Hour, 24 * time.Hour, nil
	case "90d":
		return 90 * 24 * time.Hour, 24 * time.Hour, nil
	}
	return 0, 0, apperror.New(400, "range must be 24h, 7d, 30d or 90d", nil)
}

// window resolves a range name to [from, to), its bucket width, and the
// zone offset at to (so day buckets start at local midnight).
func (a *App) window(rangeName string) (from, to time.Time, bucket, offset time.Duration, err error) {
	span, bucket, err := RangeWindow(rangeName)
	if err != nil {
		return time.Time{}, time.Time{}, 0, 0, err
	}
	to = a.now().In(a.zone)
	from = to.Add(-span)
	_, offsetSec := to.Zone()
	offset = time.Duration(offsetSec) * time.Second
	return from, to, bucket, offset, nil
}

// resolvedRange answers the range name window() normalized ("" is 7d).
func resolvedRange(rangeName string) string {
	if rangeName == "" {
		return "7d"
	}
	return rangeName
}

// Usage aggregates the named range under f, plus the equal window right
// before it as Previous. An unknown range is a 400.
func (a *App) Usage(ctx context.Context, rangeName string, f drepo.ModelCallFilter) (UsageView, error) {
	from, to, bucket, offset, err := a.window(rangeName)
	if err != nil {
		return UsageView{}, err
	}
	a.estimateCosts(ctx)
	report, err := a.calls.Usage(ctx, drepo.UsageQuery{
		From: from, To: to, Bucket: bucket, Offset: offset, Filter: f, TopThreads: 10,
	})
	if err != nil {
		return UsageView{}, err
	}
	span := to.Sub(from)
	prev, err := a.calls.Usage(ctx, drepo.UsageQuery{
		From: from.Add(-span), To: from, Bucket: bucket, Offset: offset, Filter: f, TopThreads: 0,
	})
	if err != nil {
		return UsageView{}, err
	}
	models, modelsOther := capModelGroups(report.Models, modelGroupCap)
	prevModels, prevModelsOther := capModelGroups(prev.Models, modelGroupCap)
	view := UsageView{
		Range:    resolvedRange(rangeName),
		From:     from,
		To:       to,
		Bucket:   bucket,
		Zone:     a.zone.String(),
		Buckets:  bucketStarts(from, to, bucket, offset, a.zone),
		Totals:   report.Totals,
		Previous: prev.Totals,
		Series:   capUsageSeries(report.Series, models),
		Models:   models,
		// The previous window's breakdown is capped the same way and
		// carried for parity, though only its totals render today.
		ModelsOther:         modelsOther,
		PreviousModels:      prevModels,
		PreviousModelsOther: prevModelsOther,
		Purposes:            report.Purposes,
		Threads:             []ThreadUsageView{},
	}
	// Series bucket starts ride in the view's zone, same as Buckets —
	// the repository answers in UTC, and the client aligns rows to
	// buckets by timestamp.
	for i := range view.Series {
		view.Series[i].Start = view.Series[i].Start.In(a.zone)
	}
	if view.Series == nil {
		view.Series = []valueobject.UsageBucket{}
	}
	if view.Models == nil {
		view.Models = []valueobject.UsageGroup{}
	}
	if view.Purposes == nil {
		view.Purposes = []valueobject.PurposeUsage{}
	}
	titles := &titleCache{app: a}
	for _, t := range report.Threads {
		title, deleted := titles.resolve(ctx, t.ConversationID)
		view.Threads = append(view.Threads, ThreadUsageView{ThreadUsage: t, Title: title, Deleted: deleted})
	}
	return view, nil
}

// Calls lists one page of calls in the named range, newest first, with
// room titles resolved. Next is set when a full page came back.
func (a *App) Calls(ctx context.Context, rangeName string, before int64, limit int, f drepo.ModelCallFilter) (CallsView, error) {
	from, to, _, _, err := a.window(rangeName)
	if err != nil {
		return CallsView{}, err
	}
	limit = clampLimit(limit)
	a.estimateCosts(ctx)
	rows, err := a.calls.List(ctx, drepo.ModelCallQuery{
		From: from, To: to, Before: before, Limit: limit, Filter: f,
	})
	if err != nil {
		return CallsView{}, err
	}
	view := CallsView{Calls: []CallView{}}
	titles := &titleCache{app: a}
	for _, row := range rows {
		title, deleted := titles.resolve(ctx, row.ConversationID)
		row.At = row.At.In(a.zone)
		view.Calls = append(view.Calls, CallView{ModelCall: row, Title: title, Deleted: deleted})
	}
	if len(rows) == limit && len(rows) > 0 {
		next := rows[len(rows)-1].ID
		view.Next = &next
	}
	return view, nil
}

// clampLimit mirrors the repository's page bound (default 50, max 200)
// so a full page is recognizable here.
func clampLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 200 {
		return 200
	}
	return limit
}

// bucketStarts lists every bucket start the window touches: the bucket
// containing from through the bucket containing to, stepped by bucket.
// Starts are local-zone midnights (or hours) — the same alignment the
// repository buckets by.
func bucketStarts(from, to time.Time, bucket, offset time.Duration, zone *time.Location) []time.Time {
	start := bucketStart(from, bucket, offset)
	out := []time.Time{}
	for t := start; !t.After(to); t = t.Add(bucket) {
		out = append(out, t.In(zone))
	}
	return out
}

func bucketStart(t time.Time, bucket, offset time.Duration) time.Time {
	shifted := t.Add(offset)
	floored := shifted.Truncate(bucket)
	return floored.Add(-offset)
}

// titleCache resolves room titles within one request; a room that no
// longer exists reads deleted. A lookup that fails any other way yields
// an untitled, present row rather than failing the whole page.
type titleCache struct {
	app   *App
	cache map[string]titleAnswer
}

type titleAnswer struct {
	title   string
	deleted bool
}

func (c *titleCache) resolve(ctx context.Context, convID string) (string, bool) {
	if convID == "" || c.app.convs == nil {
		return "", false
	}
	if c.cache == nil {
		c.cache = map[string]titleAnswer{}
	}
	if ans, ok := c.cache[convID]; ok {
		return ans.title, ans.deleted
	}
	ans := titleAnswer{}
	info, err := c.app.convs.Info(ctx, convID)
	switch {
	case err == nil:
		ans.title = info.Title
	case apperror.As(err) != nil && apperror.As(err).StatusCode() == apperror.StatusNotFound:
		ans.deleted = true
	}
	c.cache[convID] = ans
	return ans.title, ans.deleted
}

// Run prunes rows older than the retention at start and every 24h until
// ctx ends. A prune failure is swallowed — the next pass retries.
func (a *App) Run(ctx context.Context) {
	if a.calls == nil {
		return
	}
	for {
		_, _ = a.calls.Prune(ctx, a.now().Add(-Retention))
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}
