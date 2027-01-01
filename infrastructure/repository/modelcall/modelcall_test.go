package repomodelcall

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func newRepo(t *testing.T) *Repository {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func record(t *testing.T, r *Repository, c valueobject.ModelCall) {
	t.Helper()
	if err := r.Record(t.Context(), c); err != nil {
		t.Fatal(err)
	}
}

// List answers newest first, honors filters and the Before cursor, and
// clamps the limit the way the port promises.
func TestRecordListOrderFilterCursor(t *testing.T) {
	r := newRepo(t)
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := range 5 {
		record(t, r, valueobject.ModelCall{
			At:             base.Add(time.Duration(i) * time.Minute),
			ConversationID: "room-a",
			Runtime:        enum.RuntimeHarness,
			RuntimeID:      "prov-1",
			Model:          "m1",
			Purpose:        enum.CallPurposeTurn,
			Input:          i,
		})
	}
	record(t, r, valueobject.ModelCall{
		At:             base.Add(10 * time.Minute),
		ConversationID: "room-b",
		Runtime:        enum.RuntimeAgent,
		RuntimeID:      "claude",
		Model:          "opus",
		Purpose:        enum.CallPurposeTurn,
		Failed:         true,
		StatusCode:     429,
	})

	all, err := r.List(t.Context(), drepo.ModelCallQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 6 {
		t.Fatalf("list = %d rows, want 6", len(all))
	}
	if all[0].Runtime != enum.RuntimeAgent || all[0].ConversationID != "room-b" {
		t.Fatalf("newest first: %+v", all[0])
	}
	if all[0].Failed != true || all[0].StatusCode != 429 {
		t.Fatalf("failed row round-trip: %+v", all[0])
	}
	if all[5].Input != 0 || all[1].Input != 4 {
		t.Fatalf("harness rows out of order: %d %d", all[5].Input, all[1].Input)
	}
	if all[0].At != base.Add(10*time.Minute) {
		t.Fatalf("at round-trip = %v", all[0].At)
	}

	// Filter by runtime + failed.
	agents, err := r.List(t.Context(), drepo.ModelCallQuery{Filter: drepo.ModelCallFilter{Runtime: enum.RuntimeAgent}})
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || agents[0].RuntimeID != "claude" {
		t.Fatalf("agent filter: %+v", agents)
	}
	failed := true
	failures, err := r.List(t.Context(), drepo.ModelCallQuery{Filter: drepo.ModelCallFilter{Failed: &failed}})
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 {
		t.Fatalf("failed filter = %d rows, want 1", len(failures))
	}

	// Cursor: Before the second-newest page yields only older rows.
	page1, err := r.List(t.Context(), drepo.ModelCallQuery{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	page2, err := r.List(t.Context(), drepo.ModelCallQuery{Limit: 2, Before: page1[len(page1)-1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 2 || page2[0].ID != page1[1].ID-1 {
		t.Fatalf("cursor page: %+v after %+v", page2, page1)
	}

	// Window: [from, to) half-open.
	window, err := r.List(t.Context(), drepo.ModelCallQuery{From: base, To: base.Add(2 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if len(window) != 2 {
		t.Fatalf("window = %d rows, want 2 (half-open)", len(window))
	}

	// Conversation filter matches the index column.
	room, err := r.List(t.Context(), drepo.ModelCallQuery{Filter: drepo.ModelCallFilter{ConversationID: "room-a"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(room) != 5 {
		t.Fatalf("room filter = %d rows, want 5", len(room))
	}
}

// Usage buckets in the caller's zone: a call at 23:30 local (UTC+7)
// lands in that local day, and day buckets start at local midnight.
func TestUsageBucketsInZoneAndTotals(t *testing.T) {
	r := newRepo(t)
	loc := time.FixedZone("test+7", 7*3600)
	// Local day 2026-12-01 in +07:00 runs 2026-11-30T17:00Z .. 2026-12-01T17:00Z.
	lateLocal := time.Date(2026, 12, 1, 23, 30, 0, 0, loc) // 16:30Z Dec 1
	earlyLocal := time.Date(2026, 12, 2, 0, 30, 0, 0, loc) // 17:30Z Dec 1 — next local day
	record(t, r, valueobject.ModelCall{
		At: lateLocal, ConversationID: "room-a", Runtime: enum.RuntimeHarness, RuntimeID: "prov-1",
		Model: "m1", Purpose: enum.CallPurposeTurn,
		Input: 100, CacheRead: 900, CacheWrite: 30, Output: 50,
		CostUSD: new(0.25), DurationMS: 1200, TTFTMS: 300,
	})
	record(t, r, valueobject.ModelCall{
		At: earlyLocal, ConversationID: "room-a", Runtime: enum.RuntimeHarness, RuntimeID: "prov-1",
		Model: "m1", Purpose: enum.CallPurposeTurn,
		Input: 10, Output: 5, DurationMS: 400, // no cost (NULL), no TTFT sample
	})
	record(t, r, valueobject.ModelCall{
		At: lateLocal, ConversationID: "", Runtime: enum.RuntimeAgent, RuntimeID: "claude",
		Model: "opus", Purpose: enum.CallPurposeUtility,
		Input: 7, Output: 3, DurationMS: 900, TTFTMS: 100,
	})
	record(t, r, valueobject.ModelCall{
		At: lateLocal.Add(-48 * time.Hour), ConversationID: "room-old", Runtime: enum.RuntimeHarness,
		RuntimeID: "prov-1", Model: "m1", Purpose: enum.CallPurposeTurn, Input: 9999,
	})

	from := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC) // local midnight Dec 1
	to := from.Add(48 * time.Hour)
	report, err := r.Usage(t.Context(), drepo.UsageQuery{
		From: from, To: to, Bucket: 24 * time.Hour, Offset: 7 * time.Hour, TopThreads: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Totals.Requests != 3 || report.Totals.Input != 117 || report.Totals.Output != 58 {
		t.Fatalf("totals: %+v", report.Totals)
	}
	if report.Totals.CacheRead != 900 || report.Totals.CacheWrite != 30 {
		t.Fatalf("cache totals: %+v", report.Totals)
	}
	if report.Totals.CostUSD != 0.25 || report.Totals.Priced != 1 {
		t.Fatalf("cost: %v priced %d, want 0.25/1 (NULL-cost row excluded)", report.Totals.CostUSD, report.Totals.Priced)
	}
	if report.Totals.DurationMS != 2500 {
		t.Fatalf("duration sum = %d, want 2500", report.Totals.DurationMS)
	}
	if report.Totals.TTFTMS != 400 || report.Totals.TTFTCount != 2 {
		t.Fatalf("ttft = %d over %d, want 400/2", report.Totals.TTFTMS, report.Totals.TTFTCount)
	}
	// The 23:30-local call buckets into local Dec 1 (17:00Z Nov 30);
	// the 00:30-local call into local Dec 2 (17:00Z Dec 1).
	if len(report.Series) != 3 {
		t.Fatalf("series = %+v, want 3 buckets", report.Series)
	}
	dec1 := time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)
	dec2 := dec1.Add(24 * time.Hour)
	found := map[string]bool{}
	for _, b := range report.Series {
		key := b.Start.Format(time.RFC3339) + "/" + string(b.Runtime)
		found[key] = true
		switch {
		case b.Start.Equal(dec1) && b.Runtime == enum.RuntimeHarness:
			if b.Input != 100 || b.CacheRead != 900 {
				t.Fatalf("dec1 harness bucket: %+v", b)
			}
		case b.Start.Equal(dec2):
			if b.Runtime != enum.RuntimeHarness || b.Input != 10 {
				t.Fatalf("dec2 bucket: %+v", b)
			}
		case b.Start.Equal(dec1) && b.Runtime == enum.RuntimeAgent:
			if b.Input != 7 {
				t.Fatalf("dec1 agent bucket: %+v", b)
			}
		default:
			t.Fatalf("unexpected bucket %s runtime %s", b.Start, b.Runtime)
		}
	}
	if !found[dec1.Format(time.RFC3339)+"/harness"] || !found[dec2.Format(time.RFC3339)+"/harness"] {
		t.Fatalf("bucket keys: %v", found)
	}
	// Models ordered by total tokens desc: m1 (100+900+30+50 + 15) first.
	if len(report.Models) != 2 || report.Models[0].Model != "m1" || report.Models[1].Model != "opus" {
		t.Fatalf("models order: %+v", report.Models)
	}
	if report.Models[0].CostUSD != 0.25 || report.Models[0].Priced != 1 {
		t.Fatalf("model cost: %+v", report.Models[0])
	}
	// Purposes by requests desc.
	if len(report.Purposes) != 2 || report.Purposes[0].Purpose != enum.CallPurposeTurn || report.Purposes[0].Requests != 2 {
		t.Fatalf("purposes: %+v", report.Purposes)
	}
	// Threads exclude the empty conversation and the out-of-window room.
	if len(report.Threads) != 1 || report.Threads[0].ConversationID != "room-a" || report.Threads[0].Requests != 2 {
		t.Fatalf("threads: %+v", report.Threads)
	}
}

// Service is part of the group identity end to end: the same runtime id
// and model recorded under two services aggregates as two model groups
// and two series buckets, a service filter narrows reads and usage, and
// a call written without one stores unknown — never a guess.
func TestUsageServiceGroupingAndFilter(t *testing.T) {
	r := newRepo(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	base := valueobject.ModelCall{
		At: at, ConversationID: "room-a", Runtime: enum.RuntimeHarness, RuntimeID: "prov-1",
		Model: "gpt-test", Purpose: enum.CallPurposeTurn, Input: 10, Output: 5,
	}
	plan := base
	plan.Service = enum.ServiceChatGPTPlan
	plan.Input, plan.Output = 20, 10
	record(t, r, plan)
	api := base
	api.Service = enum.ServiceOpenAIAPI
	record(t, r, api)
	legacy := base // zero service: the write normalizes to unknown
	legacy.Input, legacy.Output = 30, 15
	record(t, r, legacy)

	// List round-trips the captured service and the normalized default.
	rows, err := r.List(t.Context(), drepo.ModelCallQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	services := map[string]int{}
	for _, row := range rows {
		services[row.Service.String()]++
	}
	if services["chatgpt_plan"] != 1 || services["openai_api"] != 1 || services["unknown"] != 1 {
		t.Fatalf("services = %v, want one of each", services)
	}

	// The service filter narrows the listing.
	filtered, err := r.List(t.Context(), drepo.ModelCallQuery{
		Filter: drepo.ModelCallFilter{RuntimeID: "prov-1", Model: "gpt-test", Service: enum.ServiceChatGPTPlan},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].Input != 20 {
		t.Fatalf("service filter = %+v, want the plan row", filtered)
	}

	report, err := r.Usage(t.Context(), drepo.UsageQuery{
		From: at.Add(-time.Hour), To: at.Add(time.Hour), Bucket: 24 * time.Hour, TopThreads: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Three services of one runtime id + model stay three groups, ordered
	// by total tokens: unknown (45) > chatgpt_plan (30) > openai_api (15).
	if len(report.Models) != 3 {
		t.Fatalf("models = %+v, want 3 service-split groups", report.Models)
	}
	want := []enum.ProviderService{enum.ServiceUnknown, enum.ServiceChatGPTPlan, enum.ServiceOpenAIAPI}
	for i, g := range report.Models {
		if g.Service != want[i] || g.RuntimeID != "prov-1" || g.Model != "gpt-test" {
			t.Fatalf("models[%d] = %+v, want service %s", i, g, want[i])
		}
	}
	if report.Models[0].Input != 30 || report.Models[1].Input != 20 || report.Models[2].Input != 10 {
		t.Fatalf("group inputs = %d/%d/%d, want 30/20/10", report.Models[0].Input, report.Models[1].Input, report.Models[2].Input)
	}
	// Series carries the same split inside one bucket (ordered by service
	// name there, not by tokens).
	if len(report.Series) != 3 {
		t.Fatalf("series = %+v, want 3 service-split buckets", report.Series)
	}
	seriesServices := map[string]bool{}
	for _, b := range report.Series {
		seriesServices[b.Service.String()] = true
	}
	for _, s := range []string{"unknown", "chatgpt_plan", "openai_api"} {
		if !seriesServices[s] {
			t.Fatalf("series services = %v, missing %s", seriesServices, s)
		}
	}

	// Filtering usage to one service narrows totals, groups, and series.
	planOnly, err := r.Usage(t.Context(), drepo.UsageQuery{
		From: at.Add(-time.Hour), To: at.Add(time.Hour), Bucket: 24 * time.Hour,
		Filter: drepo.ModelCallFilter{RuntimeID: "prov-1", Service: enum.ServiceChatGPTPlan},
	})
	if err != nil {
		t.Fatal(err)
	}
	if planOnly.Totals.Requests != 1 || planOnly.Totals.Input != 20 {
		t.Fatalf("plan-only totals = %+v, want the single plan call", planOnly.Totals)
	}
	if len(planOnly.Models) != 1 || planOnly.Models[0].Service != enum.ServiceChatGPTPlan {
		t.Fatalf("plan-only models = %+v", planOnly.Models)
	}
	if len(planOnly.Series) != 1 || planOnly.Series[0].Service != enum.ServiceChatGPTPlan {
		t.Fatalf("plan-only series = %+v", planOnly.Series)
	}
}

// Prune deletes strictly older rows and answers the count.
func TestPrune(t *testing.T) {
	r := newRepo(t)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		record(t, r, valueobject.ModelCall{
			At:      base.Add(time.Duration(i) * 24 * time.Hour),
			Runtime: enum.RuntimeHarness, RuntimeID: "prov-1", Model: "m1",
			Purpose: enum.CallPurposeTurn,
		})
	}
	n, err := r.Prune(t.Context(), base.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("pruned = %d, want 1 (only strictly older)", n)
	}
	left, err := r.List(t.Context(), drepo.ModelCallQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 2 {
		t.Fatalf("remaining = %d, want 2", len(left))
	}
	if _, err := r.Prune(context.Background(), base.Add(72*time.Hour)); err != nil {
		t.Fatal(err)
	}
}

// An empty store aggregates to zeros and empty (non-nil) lists.
func TestUsageEmptyWindow(t *testing.T) {
	r := newRepo(t)
	report, err := r.Usage(t.Context(), drepo.UsageQuery{
		From: time.Now().Add(-time.Hour), To: time.Now(), Bucket: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Totals.Requests != 0 || report.Totals.CostUSD != 0 || report.Totals.Priced != 0 {
		t.Fatalf("empty totals: %+v", report.Totals)
	}
	if report.Series == nil || report.Models == nil || report.Purposes == nil || report.Threads == nil {
		t.Fatalf("empty breakdowns must be non-nil slices: %+v", report)
	}
}

// The estimate marker and measured output span round-trip; a row that leaves
// them unset reads both zero values.
func TestRecordRoundTripsOutputEstimateAndSpan(t *testing.T) {
	r := newRepo(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	record(t, r, valueobject.ModelCall{
		At: at, ConversationID: "room-a", Runtime: enum.RuntimeAgent, RuntimeID: "estimated",
		Model: "opus", Purpose: enum.CallPurposeTurn, Output: 12, OutputEstimated: true,
		TTFTMS: 80, ModelMS: 900,
	})
	record(t, r, valueobject.ModelCall{
		At: at.Add(time.Minute), ConversationID: "room-a", Runtime: enum.RuntimeAgent, RuntimeID: "plain",
		Model: "opus", Purpose: enum.CallPurposeTurn, Output: 42,
	})

	rows, err := r.List(t.Context(), drepo.ModelCallQuery{})
	if err != nil {
		t.Fatal(err)
	}
	byRuntimeID := map[string]valueobject.ModelCall{}
	for _, row := range rows {
		byRuntimeID[row.RuntimeID] = row
	}
	estimated := byRuntimeID["estimated"]
	if estimated.Output != 12 || !estimated.OutputEstimated || estimated.ModelMS != 900 || estimated.TTFTMS != 80 {
		t.Fatalf("estimated row round-trip: %+v", estimated)
	}
	plain := byRuntimeID["plain"]
	if plain.Output != 42 || plain.OutputEstimated || plain.ModelMS != 0 {
		t.Fatalf("plain row round-trip: %+v", plain)
	}
}

// EstimateCost prices exactly the unpriced, estimate-eligible text calls
// of one model from the rate card and marks them; every other row is left
// alone — including an identical row whose writer saved it ineligible.
func TestEstimateCost(t *testing.T) {
	r := newRepo(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	base := valueobject.ModelCall{
		At: at, ConversationID: "room-a", Runtime: enum.RuntimeHarness, RuntimeID: "prov-1",
		Model: "m1", Purpose: enum.CallPurposeTurn, EstimateEligible: true,
		Input: 1000, CacheRead: 2000, CacheWrite: 500, Output: 250,
	}
	record(t, r, base) // priced by the estimate
	ineligible := base
	ineligible.EstimateEligible = false
	record(t, r, ineligible) // same triple, saved ineligible: untouched
	priced := base
	cost := 0.5
	priced.CostUSD = &cost
	record(t, r, priced) // already priced: untouched
	estOut := base
	estOut.OutputEstimated = true
	estOut.Input, estOut.CacheRead, estOut.CacheWrite = 0, 0, 0
	record(t, r, estOut) // nothing but estimated output: not priceable
	img := base
	img.Purpose = enum.CallPurposeImage
	img.Output = 0
	record(t, r, img) // media call without output tokens: not priceable
	zero := base
	zero.Input, zero.CacheRead, zero.CacheWrite, zero.Output = 0, 0, 0, 0
	record(t, r, zero) // no tokens: not priceable
	other := base
	other.RuntimeID = "prov-2"
	record(t, r, other) // same model, other provider: untouched

	card, err := valueobject.NewPricing(1.0, 4.0, 0.5, 2.0, false)
	if err != nil {
		t.Fatal(err)
	}
	m := valueobject.UnpricedModel{Runtime: enum.RuntimeHarness, RuntimeID: "prov-1", Model: "m1", Purpose: enum.CallPurposeTurn}
	n, err := r.EstimateCost(t.Context(), m, card, 1.0)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("priced = %d, want 1", n)
	}

	rows, err := r.List(t.Context(), drepo.ModelCallQuery{})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]valueobject.ModelCall{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	var estimated *valueobject.ModelCall
	for i := range rows {
		if rows[i].CostEstimated {
			if estimated != nil {
				t.Fatal("more than one row marked estimated")
			}
			estimated = &rows[i]
		}
	}
	if estimated == nil {
		t.Fatal("no row carries the estimate flag")
	}
	// (1000*1 + 2000*0.5 + 500*2 + 250*4) / 1e6 = 0.004
	if estimated.CostUSD == nil || *estimated.CostUSD < 0.003999 || *estimated.CostUSD > 0.004001 {
		t.Fatalf("estimated cost = %v, want 0.004", estimated.CostUSD)
	}
	for _, row := range rows {
		if row.ID == estimated.ID {
			continue
		}
		if row.CostEstimated {
			t.Fatalf("row %d unexpectedly estimated: %+v", row.ID, row)
		}
	}
	// The pre-priced row kept its own cost.
	for _, row := range rows {
		if row.CostUSD != nil && *row.CostUSD == 0.5 && row.ID != estimated.ID {
			if row.CostEstimated {
				t.Fatalf("reported cost was overwritten: %+v", row)
			}
		}
	}
	// The other provider's identical row stayed unpriced.
	for _, row := range rows {
		if row.RuntimeID == "prov-2" && (row.CostUSD != nil || row.CostEstimated) {
			t.Fatalf("other provider's row priced: %+v", row)
		}
	}
	// The same-triple row saved ineligible stayed unpriced, and the flag
	// itself round-trips both ways.
	for _, row := range rows {
		if !row.EstimateEligible && (row.CostUSD != nil || row.CostEstimated) {
			t.Fatalf("ineligible row priced: %+v", row)
		}
	}
	if !estimated.EstimateEligible {
		t.Fatalf("priced row lost its eligibility flag: %+v", estimated)
	}

	// UnpricedModels now lists only prov-2's row for this model.
	unpriced, err := r.UnpricedModels(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(unpriced) != 1 || unpriced[0].RuntimeID != "prov-2" || unpriced[0].Model != "m1" {
		t.Fatalf("unpriced = %+v, want only prov-2/m1", unpriced)
	}
}

// Every usage breakdown carries the estimated count.
func TestUsageReportsEstimated(t *testing.T) {
	r := newRepo(t)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	est := 0.25
	record(t, r, valueobject.ModelCall{
		At: at, ConversationID: "room-a", Runtime: enum.RuntimeHarness, RuntimeID: "prov-1",
		Model: "m1", Purpose: enum.CallPurposeTurn, Input: 10, Output: 5, CostUSD: &est, CostEstimated: true,
	})
	record(t, r, valueobject.ModelCall{
		At: at.Add(time.Hour), ConversationID: "room-a", Runtime: enum.RuntimeHarness, RuntimeID: "prov-1",
		Model: "m2", Purpose: enum.CallPurposeTurn, Input: 10, Output: 5,
	})
	report, err := r.Usage(t.Context(), drepo.UsageQuery{
		From: at.Add(-time.Hour), To: at.Add(2 * time.Hour), Bucket: 24 * time.Hour, TopThreads: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Totals.Estimated != 1 || report.Totals.Priced != 1 {
		t.Fatalf("totals estimated/priced = %d/%d, want 1/1", report.Totals.Estimated, report.Totals.Priced)
	}
	var sawSeries, sawModel, sawPurpose, sawThread bool
	for _, b := range report.Series {
		if b.Estimated == 1 {
			sawSeries = true
		}
	}
	for _, g := range report.Models {
		if g.Model == "m1" && g.Estimated == 1 {
			sawModel = true
		}
	}
	for _, p := range report.Purposes {
		if p.Estimated == 1 {
			sawPurpose = true
		}
	}
	for _, th := range report.Threads {
		if th.Estimated == 1 {
			sawThread = true
		}
	}
	if !sawSeries || !sawModel || !sawPurpose || !sawThread {
		t.Fatalf("estimated missing from breakdowns: series=%v model=%v purpose=%v thread=%v",
			sawSeries, sawModel, sawPurpose, sawThread)
	}
}

func TestRawUsageNullAndReportedZeroRoundTrip(t *testing.T) {
	r := newRepo(t)
	zero, input := 0, 100
	record(t, r, valueobject.ModelCall{
		At: time.Now(), ConversationID: "room-old", Runtime: enum.RuntimeHarness, RuntimeID: "prov-old",
		Model: "m-old", Purpose: enum.CallPurposeTurn, Input: 10, Output: 5,
	})
	record(t, r, valueobject.ModelCall{
		At: time.Now().Add(time.Second), ConversationID: "room-new", Runtime: enum.RuntimeHarness, RuntimeID: "prov-new",
		Model: "m-new", Purpose: enum.CallPurposeTurn, Input: 10, Output: 5,
		RawUsage: valueobject.RawTokenUsage{Input: &input, CacheRead: &zero, CacheWrite: &zero},
	})
	rows, err := r.List(t.Context(), drepo.ModelCallQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	newest, old := rows[0], rows[1]
	if newest.Input != 10 || newest.Output != 5 || old.Input != 10 || old.Output != 5 {
		t.Fatalf("normalized usage changed: new %+v old %+v", newest, old)
	}
	if old.RawUsage != (valueobject.RawTokenUsage{}) {
		t.Fatalf("unreported raw usage must scan as all null: %+v", old.RawUsage)
	}
	if newest.RawUsage.Input == nil || *newest.RawUsage.Input != 100 {
		t.Fatalf("raw input did not round-trip: %+v", newest.RawUsage)
	}
	if newest.RawUsage.CacheRead == nil || *newest.RawUsage.CacheRead != 0 || newest.RawUsage.CacheWrite == nil || *newest.RawUsage.CacheWrite != 0 {
		t.Fatalf("reported zeroes did not round-trip: %+v", newest.RawUsage)
	}
	if newest.RawUsage.CacheCreationInput != nil || newest.RawUsage.Output != nil || newest.RawUsage.Total != nil {
		t.Fatalf("unreported counters became zero: %+v", newest.RawUsage)
	}
}

// A media call is priced by what its maker bills: its tokens, with image
// input at its own rate, or the units it counted. One size's price never
// reaches another's row, and the totals say what was counted and how much of
// the cost is an estimate.
func TestEstimateMediaCalls(t *testing.T) {
	r := newRepo(t)
	base := valueobject.ModelCall{
		At: time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC), Runtime: enum.RuntimeHarness, RuntimeID: "p",
		Model: "img", Purpose: enum.CallPurposeImage, EstimateEligible: true, Resolution: "2k",
	}
	tokens := base
	tokens.Input, tokens.MediaInput, tokens.Output, tokens.Units.Images = 1000, 400, 2000, 1
	units := base
	units.Units.Images = 3
	small := base
	small.Resolution, small.Units.Images = "1k", 1
	reported := base
	cost := 0.5
	reported.Units.Images, reported.CostUSD = 1, &cost
	for _, c := range []valueobject.ModelCall{tokens, units, small, reported} {
		record(t, r, c)
	}
	m := valueobject.UnpricedModel{Runtime: enum.RuntimeHarness, RuntimeID: "p", Model: "img", Purpose: enum.CallPurposeImage, Resolution: "2k"}
	card, err := valueobject.NewPricing(5, 30, 1, 5, false)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := r.EstimateCost(t.Context(), m, card, 10); err != nil || n != 1 {
		t.Fatalf("token estimate priced %d rows, %v; want the one with tokens", n, err)
	}
	if n, err := r.EstimateUnitCost(t.Context(), m, valueobject.UnitPrice{Unit: enum.CallUnitImage, USD: 0.1}); err != nil || n != 1 {
		t.Fatalf("unit estimate priced %d rows, %v; want the 2k one without tokens", n, err)
	}
	rows, err := r.List(t.Context(), drepo.ModelCallQuery{})
	if err != nil {
		t.Fatal(err)
	}
	// Newest first: reported, small, units, tokens.
	// (600*5 + 400*10 + 2000*30) / 1e6 = 0.067
	for i, want := range []float64{0.5, -1, 0.3, 0.067} {
		got := rows[i].CostUSD
		if want < 0 {
			if got != nil {
				t.Fatalf("the 1k row was priced from the 2k rate: %v", *got)
			}
			continue
		}
		if got == nil || math.Abs(*got-want) > 1e-9 || rows[i].CostEstimated != (i != 0) {
			t.Fatalf("row %d = %+v, want cost %v", i, rows[i], want)
		}
	}
	if rows[3].MediaInput != 400 || rows[2].Resolution != "2k" {
		t.Fatalf("media fields did not round-trip: %+v", rows[3])
	}
	report, err := r.Usage(t.Context(), drepo.UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Totals.Images != 6 || math.Abs(report.Totals.EstimatedCostUSD-0.367) > 1e-9 || math.Abs(report.Totals.CostUSD-0.867) > 1e-9 {
		t.Fatalf("totals = %+v, want 6 images, 0.367 of 0.867 estimated", report.Totals)
	}
	if len(report.Purposes) != 1 || report.Purposes[0].Images != 6 || report.Models[0].Images != 6 {
		t.Fatalf("breakdowns lost the units: %+v", report)
	}
}

// An agent that reports its input but not its output still has most of its
// price: the estimated output counts beside the reported input.
func TestEstimatedOutputCountsBesideReportedInput(t *testing.T) {
	r := newRepo(t)
	record(t, r, valueobject.ModelCall{
		At: time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC), Runtime: enum.RuntimeAgent, RuntimeID: "a", Model: "m",
		Purpose: enum.CallPurposeTurn, EstimateEligible: true, Input: 1_000_000, Output: 100_000, OutputEstimated: true,
	})
	card, err := valueobject.NewPricing(1, 10, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	m := valueobject.UnpricedModel{Runtime: enum.RuntimeAgent, RuntimeID: "a", Model: "m", Purpose: enum.CallPurposeTurn}
	if n, err := r.EstimateCost(t.Context(), m, card, 1); err != nil || n != 1 {
		t.Fatalf("priced %d, %v", n, err)
	}
}
