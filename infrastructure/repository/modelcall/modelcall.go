// Package repomodelcall implements the ModelCalls port on the
// application database (see infrastructure/repository/store): one
// durable row per model call (migration 0034), with the usage
// aggregations the telemetry pages read computed in SQL.
package repomodelcall

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Repository is the SQLite model-call store.
type Repository struct{ db *sql.DB }

// New wraps an opened application database.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

var _ drepo.ModelCalls = (*Repository)(nil)
var _ drepo.ModelCallCosts = (*Repository)(nil)

// tokenCond picks the calls a token price can price: tokens somebody
// reported. Output that was only estimated still counts beside a reported
// input; on its own it would price a fraction of the call. A media call
// needs output tokens, because that is where its price is.
var tokenCond = `input + cache_read + cache_write + output > 0 AND (output_estimated = 0 OR input + cache_read + cache_write > 0) AND (output > 0 OR purpose NOT IN (` + quoted(enum.MediaPurposes) + `))`

// unpricedCond is what every estimate requires of a row: no cost yet, and
// the eligibility its writer saved at record time.
const unpricedCond = `cost_usd IS NULL AND estimate_eligible = 1 AND model != ''`

func quoted(purposes []enum.CallPurpose) string {
	out := make([]string, len(purposes))
	for i, p := range purposes {
		out[i] = `'` + p.String() + `'`
	}
	return strings.Join(out, `,`)
}

// unitColumns hold what each unit counts; a call itself counts once.
var unitColumns = map[enum.CallUnit]string{
	enum.CallUnitImage:     `images`,
	enum.CallUnitCharacter: `characters`,
	enum.CallUnitSecond:    `seconds`,
	enum.CallUnitSearch:    `searches`,
	enum.CallUnitCall:      `(1 - failed)`,
}

const columns = `id,at_ms,conversation_id,runtime,runtime_id,model,purpose,stream,failed,status_code,error_kind,error,finish_reason,input,cache_read,cache_write,output,cost_usd,cost_estimated,estimate_eligible,duration_ms,ttft_ms,request_bytes,messages,tools,tool_schema_bytes,output_estimated,model_ms,raw_input,raw_cache_read,raw_cache_write,raw_cache_creation_input,raw_output,raw_total,service,media_input,images,characters,seconds,searches,resolution`

const insertColumns = `at_ms,conversation_id,runtime,runtime_id,model,purpose,stream,failed,status_code,error_kind,error,finish_reason,input,cache_read,cache_write,output,cost_usd,cost_estimated,estimate_eligible,duration_ms,ttft_ms,request_bytes,messages,tools,tool_schema_bytes,output_estimated,model_ms,raw_input,raw_cache_read,raw_cache_write,raw_cache_creation_input,raw_output,raw_total,service,media_input,images,characters,seconds,searches,resolution`

// Record implements the repository port. A zero At is stored as the
// current time; a nil CostUSD stores NULL (no price set).
func (r *Repository) Record(ctx context.Context, c valueobject.ModelCall) error {
	at := c.At
	if at.IsZero() {
		at = time.Now()
	}
	var cost any
	if c.CostUSD != nil {
		cost = *c.CostUSD
	}
	estimated := 0
	if c.CostEstimated {
		estimated = 1
	}
	eligible := 0
	if c.EstimateEligible {
		eligible = 1
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO model_calls(`+insertColumns+`) VALUES(`+strings.TrimSuffix(strings.Repeat("?,", strings.Count(insertColumns, ",")+1), ",")+`)`,
		at.UnixMilli(), c.ConversationID, string(c.Runtime), c.RuntimeID, c.Model, string(c.Purpose),
		c.Stream, c.Failed, c.StatusCode, c.ErrorKind, c.Error, c.FinishReason,
		c.Input, c.CacheRead, c.CacheWrite, c.Output, cost, estimated, eligible, c.DurationMS, c.TTFTMS,
		c.RequestBytes, c.Messages, c.Tools, c.ToolSchemaBytes, c.OutputEstimated, c.ModelMS,
		c.RawUsage.Input, c.RawUsage.CacheRead, c.RawUsage.CacheWrite, c.RawUsage.CacheCreationInput, c.RawUsage.Output, c.RawUsage.Total,
		serviceValue(c.Service), c.MediaInput, c.Units.Images, c.Units.Characters, c.Units.Seconds, c.Units.Searches, c.Resolution)
	return err
}

// serviceValue normalizes the captured service for storage: a zero,
// missing, or unrecognized value writes unknown, the same default the
// column gives rows that predate it.
func serviceValue(s enum.ProviderService) string {
	if parsed, ok := enum.ParseProviderService(string(s)); ok {
		return string(parsed)
	}
	return string(enum.ServiceUnknown)
}

func scan(row interface{ Scan(...any) error }) (valueobject.ModelCall, error) {
	var c valueobject.ModelCall
	var at int64
	var runtime, purpose string
	var cost sql.NullFloat64
	var estimated, eligible int
	var service string
	if err := row.Scan(&c.ID, &at, &c.ConversationID, &runtime, &c.RuntimeID, &c.Model, &purpose,
		&c.Stream, &c.Failed, &c.StatusCode, &c.ErrorKind, &c.Error, &c.FinishReason,
		&c.Input, &c.CacheRead, &c.CacheWrite, &c.Output, &cost, &estimated, &eligible, &c.DurationMS, &c.TTFTMS,
		&c.RequestBytes, &c.Messages, &c.Tools, &c.ToolSchemaBytes, &c.OutputEstimated, &c.ModelMS,
		&c.RawUsage.Input, &c.RawUsage.CacheRead, &c.RawUsage.CacheWrite, &c.RawUsage.CacheCreationInput, &c.RawUsage.Output, &c.RawUsage.Total,
		&service, &c.MediaInput, &c.Units.Images, &c.Units.Characters, &c.Units.Seconds, &c.Units.Searches, &c.Resolution); err != nil {
		return valueobject.ModelCall{}, err
	}
	c.At = time.UnixMilli(at).UTC()
	c.Runtime = enum.Runtime(runtime)
	c.Purpose, _ = enum.ParseCallPurpose(purpose)
	c.Service, _ = enum.ParseProviderService(service)
	c.CostEstimated = estimated != 0
	c.EstimateEligible = eligible != 0
	if cost.Valid {
		v := cost.Float64
		c.CostUSD = &v
	}
	return c, nil
}

// where builds the shared filter + window conditions. The returned
// fragment either is empty or starts with " WHERE".
func where(f drepo.ModelCallFilter, from, to time.Time) (string, []any) {
	conds := []string{}
	args := []any{}
	if !from.IsZero() {
		conds = append(conds, `at_ms >= ?`)
		args = append(args, from.UnixMilli())
	}
	if !to.IsZero() {
		conds = append(conds, `at_ms < ?`)
		args = append(args, to.UnixMilli())
	}
	if f.Runtime != "" {
		conds = append(conds, `runtime = ?`)
		args = append(args, string(f.Runtime))
	}
	if f.RuntimeID != "" {
		conds = append(conds, `runtime_id = ?`)
		args = append(args, f.RuntimeID)
	}
	if f.Model != "" {
		conds = append(conds, `model = ?`)
		args = append(args, f.Model)
	}
	if f.Service != "" {
		conds = append(conds, `service = ?`)
		args = append(args, string(f.Service))
	}
	if f.Purpose != "" {
		conds = append(conds, `purpose = ?`)
		args = append(args, string(f.Purpose))
	}
	if f.ConversationID != "" {
		conds = append(conds, `conversation_id = ?`)
		args = append(args, f.ConversationID)
	}
	if f.Failed != nil {
		conds = append(conds, `failed = ?`)
		args = append(args, *f.Failed)
	}
	if len(conds) == 0 {
		return "", args
	}
	return ` WHERE ` + strings.Join(conds, ` AND `), args
}

// List implements the repository port: newest first (id order is
// insertion order, which is call order), Before paging to older rows.
func (r *Repository) List(ctx context.Context, q drepo.ModelCallQuery) ([]valueobject.ModelCall, error) {
	limit := clampLimit(q.Limit)
	conds, args := where(q.Filter, q.From, q.To)
	if q.Before > 0 {
		sep := ` WHERE `
		if conds != "" {
			sep = ` AND `
		}
		conds += sep + `id < ?`
		args = append(args, q.Before)
	}
	query := `SELECT ` + columns + ` FROM model_calls` + conds + ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []valueobject.ModelCall{}
	for rows.Next() {
		c, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 200 {
		return 200
	}
	return limit
}

// totalsColumns is the shared aggregation projection: counts and sums
// over one group of rows. TTFT sums only sampled calls; cost sums the
// non-null costs (NULL when a group carries none — COALESCE to 0 and
// count the priced rows separately).
const totalsColumns = `COUNT(*), COALESCE(SUM(failed),0), COALESCE(SUM(input),0), COALESCE(SUM(cache_read),0), COALESCE(SUM(cache_write),0), COALESCE(SUM(output),0), COALESCE(SUM(cost_usd),0), COUNT(cost_usd), COALESCE(SUM(cost_estimated),0), COALESCE(SUM(CASE WHEN cost_estimated THEN cost_usd END),0), COALESCE(SUM(images),0), COALESCE(SUM(characters),0), COALESCE(SUM(seconds),0), COALESCE(SUM(searches),0), COALESCE(SUM(duration_ms),0), COALESCE(SUM(CASE WHEN ttft_ms > 0 THEN ttft_ms END),0), COALESCE(SUM(CASE WHEN ttft_ms > 0 THEN 1 END),0)`

// totalsDest lists where a totalsColumns projection scans to, in its order.
func totalsDest(t *valueobject.UsageTotals) []any {
	return []any{&t.Requests, &t.Failed, &t.Input, &t.CacheRead, &t.CacheWrite, &t.Output,
		&t.CostUSD, &t.Priced, &t.Estimated, &t.EstimatedCostUSD,
		&t.Images, &t.Characters, &t.Seconds, &t.Searches,
		&t.DurationMS, &t.TTFTMS, &t.TTFTCount}
}

func scanTotals(row interface{ Scan(...any) error }) (valueobject.UsageTotals, error) {
	var t valueobject.UsageTotals
	err := row.Scan(totalsDest(&t)...)
	return t, err
}

// Usage implements the repository port. Every breakdown reads the same
// filtered window; the repository owns the projections.
func (r *Repository) Usage(ctx context.Context, q drepo.UsageQuery) (valueobject.UsageReport, error) {
	conds, args := where(q.Filter, q.From, q.To)
	report := valueobject.UsageReport{
		Series:   []valueobject.UsageBucket{},
		Models:   []valueobject.UsageGroup{},
		Purposes: []valueobject.PurposeUsage{},
		Threads:  []valueobject.ThreadUsage{},
	}
	totals, err := r.totals(ctx, conds, args)
	if err != nil {
		return report, err
	}
	report.Totals = totals
	if q.Bucket > 0 {
		series, err := r.series(ctx, q, conds, args)
		if err != nil {
			return report, err
		}
		report.Series = series
	}
	models, err := r.models(ctx, conds, args)
	if err != nil {
		return report, err
	}
	report.Models = models
	purposes, err := r.purposes(ctx, conds, args)
	if err != nil {
		return report, err
	}
	report.Purposes = purposes
	threads, err := r.threads(ctx, q.TopThreads, conds, args)
	if err != nil {
		return report, err
	}
	report.Threads = threads
	return report, nil
}

func (r *Repository) totals(ctx context.Context, conds string, args []any) (valueobject.UsageTotals, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+totalsColumns+` FROM model_calls`+conds, args...)
	return scanTotals(row)
}

func (r *Repository) series(ctx context.Context, q drepo.UsageQuery, conds string, args []any) ([]valueobject.UsageBucket, error) {
	offsetMS := q.Offset.Milliseconds()
	bucketMS := q.Bucket.Milliseconds()
	// Bucket start in the caller's zone: shift into zone time, floor to
	// the bucket, shift back. Integer division truncates toward zero;
	// epoch millis shifted by a zone offset stay positive for any real
	// call, so truncation is flooring here.
	bucket := `((at_ms + ?) / ?) * ? - ?`
	queryArgs := []any{offsetMS, bucketMS, bucketMS, offsetMS}
	queryArgs = append(queryArgs, args...)
	query := `SELECT ` + bucket + ` AS bucket_start, runtime, runtime_id, model, service, ` + totalsColumns +
		` FROM model_calls` + conds +
		` GROUP BY bucket_start, runtime, runtime_id, model, service ORDER BY bucket_start, runtime, runtime_id, model, service`
	rows, err := r.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []valueobject.UsageBucket{}
	for rows.Next() {
		var b valueobject.UsageBucket
		var start int64
		var runtime, service string
		if err := rows.Scan(append([]any{&start, &runtime, &b.RuntimeID, &b.Model, &service}, totalsDest(&b.UsageTotals)...)...); err != nil {
			return nil, err
		}
		b.Start = time.UnixMilli(start).UTC()
		b.Runtime = enum.Runtime(runtime)
		b.Service, _ = enum.ParseProviderService(service)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *Repository) models(ctx context.Context, conds string, args []any) ([]valueobject.UsageGroup, error) {
	query := `SELECT runtime, runtime_id, model, service, ` + totalsColumns + ` FROM model_calls` + conds +
		` GROUP BY runtime, runtime_id, model, service ORDER BY (SUM(input)+SUM(cache_read)+SUM(cache_write)+SUM(output)) DESC, runtime, runtime_id, model, service`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []valueobject.UsageGroup{}
	for rows.Next() {
		var g valueobject.UsageGroup
		var runtime, service string
		if err := rows.Scan(append([]any{&runtime, &g.RuntimeID, &g.Model, &service}, totalsDest(&g.UsageTotals)...)...); err != nil {
			return nil, err
		}
		g.Runtime = enum.Runtime(runtime)
		g.Service, _ = enum.ParseProviderService(service)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (r *Repository) purposes(ctx context.Context, conds string, args []any) ([]valueobject.PurposeUsage, error) {
	query := `SELECT purpose, ` + totalsColumns + ` FROM model_calls` + conds +
		` GROUP BY purpose ORDER BY COUNT(*) DESC, purpose`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []valueobject.PurposeUsage{}
	for rows.Next() {
		var p valueobject.PurposeUsage
		var purpose string
		if err := rows.Scan(append([]any{&purpose}, totalsDest(&p.UsageTotals)...)...); err != nil {
			return nil, err
		}
		p.Purpose, _ = enum.ParseCallPurpose(purpose)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *Repository) threads(ctx context.Context, top int, conds string, args []any) ([]valueobject.ThreadUsage, error) {
	if top <= 0 {
		top = 10
	}
	threadConds := `conversation_id != ''`
	if conds != "" {
		threadConds = strings.TrimPrefix(conds, ` WHERE `)
		threadConds = `conversation_id != '' AND (` + threadConds + `)`
	}
	queryArgs := append([]any{}, args...)
	query := `SELECT conversation_id, ` + totalsColumns + ` FROM model_calls WHERE ` + threadConds +
		` GROUP BY conversation_id ORDER BY (SUM(input)+SUM(cache_read)+SUM(cache_write)+SUM(output)) DESC, conversation_id LIMIT ?`
	queryArgs = append(queryArgs, top)
	rows, err := r.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []valueobject.ThreadUsage{}
	for rows.Next() {
		var t valueobject.ThreadUsage
		if err := rows.Scan(append([]any{&t.ConversationID}, totalsDest(&t.UsageTotals)...)...); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UnpricedModels implements the ModelCallCosts port.
func (r *Repository) UnpricedModels(ctx context.Context) ([]valueobject.UnpricedModel, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT DISTINCT runtime, runtime_id, model, purpose, resolution FROM model_calls WHERE `+unpricedCond+
			` AND ((`+tokenCond+`) OR images > 0 OR characters > 0 OR seconds > 0 OR searches > 0)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []valueobject.UnpricedModel{}
	for rows.Next() {
		var m valueobject.UnpricedModel
		var runtime, purpose string
		if err := rows.Scan(&runtime, &m.RuntimeID, &m.Model, &purpose, &m.Resolution); err != nil {
			return nil, err
		}
		m.Runtime = enum.Runtime(runtime)
		m.Purpose = enum.CallPurpose(purpose)
		out = append(out, m)
	}
	return out, rows.Err()
}

// EstimateCost implements the ModelCallCosts port.
func (r *Repository) EstimateCost(ctx context.Context, m valueobject.UnpricedModel, p valueobject.Pricing, mediaInputPerM float64) (int64, error) {
	return r.estimate(ctx, m,
		`((input - media_input) * ? + media_input * ? + cache_read * ? + cache_write * ? + output * ?) / 1000000.0`, tokenCond,
		p.InputPerM(), mediaInputPerM, p.CacheReadPerM(), p.CacheWritePerM(), p.OutputPerM())
}

// EstimateUnitCost implements the ModelCallCosts port.
func (r *Repository) EstimateUnitCost(ctx context.Context, m valueobject.UnpricedModel, price valueobject.UnitPrice) (int64, error) {
	column, ok := unitColumns[price.Unit]
	if !ok {
		return 0, nil
	}
	return r.estimate(ctx, m, column+` * ?`, column+` > 0`, price.USD)
}

// estimate prices a group's unpriced calls that also meet cond and marks the
// costs as estimates, in one UPDATE. A cost already on a row fails the
// shared condition, so it is never changed.
func (r *Repository) estimate(ctx context.Context, m valueobject.UnpricedModel, cost, cond string, rates ...any) (int64, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE model_calls SET cost_usd = `+cost+`, cost_estimated = 1 WHERE `+unpricedCond+` AND `+cond+
			` AND runtime = ? AND runtime_id = ? AND model = ? AND purpose = ? AND resolution = ?`,
		append(rates, string(m.Runtime), m.RuntimeID, m.Model, string(m.Purpose), m.Resolution)...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Prune implements the repository port.
func (r *Repository) Prune(ctx context.Context, before time.Time) (int64, error) {
	out, err := r.db.ExecContext(ctx, `DELETE FROM model_calls WHERE at_ms < ?`, before.UnixMilli())
	if err != nil {
		return 0, err
	}
	return out.RowsAffected()
}
