package apptelemetry

import (
	"fmt"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// usageGroup builds one model group whose token total is tokens*2
// (Input and Output carry it), so distinct tokens sort distinctly.
func usageGroup(model, runtimeID string, tokens int64) valueobject.UsageGroup {
	return valueobject.UsageGroup{
		Runtime:   enum.RuntimeHarness,
		RuntimeID: runtimeID,
		Model:     model,
		Requests:  1,
		Input:     tokens,
		Output:    tokens,
	}
}

// usageReportOf wraps groups in the report shape Usage consumes; the
// fake serves it for every window query.
func reportWithModels(groups ...valueobject.UsageGroup) valueobject.UsageReport {
	return valueobject.UsageReport{Models: groups}
}

func TestUsageCapsModelGroups(t *testing.T) {
	// T1: 60 groups, tokens descending by index — the 50 largest stay,
	// the 10 smallest fold into modelsOther.
	groups := make([]valueobject.UsageGroup, 0, 60)
	for i := range 60 {
		groups = append(groups, usageGroup(fmt.Sprintf("model-%03d", i), "prov-a", int64(60-i)))
	}
	calls := &fakeCalls{delay: func(drepo.UsageQuery) valueobject.UsageReport {
		return reportWithModels(groups...)
	}}
	view, err := testApp(calls, &fakeConvs{}).Usage(t.Context(), "7d", drepo.ModelCallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Models) != 50 {
		t.Fatalf("models = %d, want the 50 largest of 60", len(view.Models))
	}
	if view.Models[0].Model != "model-000" || view.Models[49].Model != "model-049" {
		t.Fatalf("cap kept the wrong end: first %s last %s", view.Models[0].Model, view.Models[49].Model)
	}
	other := view.ModelsOther
	if other == nil || other.Count != 10 {
		t.Fatalf("modelsOther = %+v, want count 10", other)
	}
	// The folded ten are tokens 10..1: Input sums to 55, Output likewise.
	if other.Input != 55 || other.Output != 55 {
		t.Fatalf("modelsOther tokens = in %d out %d, want 55/55", other.Input, other.Output)
	}
	// T3: the previous window's breakdown is capped the same way — the
	// fake serves the same 60 groups for the previous-window query.
	if len(view.PreviousModels) != 50 {
		t.Fatalf("previous models = %d, want 50", len(view.PreviousModels))
	}
	if view.PreviousModelsOther == nil || view.PreviousModelsOther.Count != 10 {
		t.Fatalf("previous modelsOther = %+v, want count 10", view.PreviousModelsOther)
	}
}

func TestUsageNoFoldUnderCap(t *testing.T) {
	// T2: 12 groups fit under the cap — no modelsOther.
	groups := make([]valueobject.UsageGroup, 0, 12)
	for i := range 12 {
		groups = append(groups, usageGroup(fmt.Sprintf("model-%02d", i), "prov-a", int64(12-i)))
	}
	calls := &fakeCalls{delay: func(drepo.UsageQuery) valueobject.UsageReport {
		return reportWithModels(groups...)
	}}
	view, err := testApp(calls, &fakeConvs{}).Usage(t.Context(), "7d", drepo.ModelCallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Models) != 12 {
		t.Fatalf("models = %d, want all 12", len(view.Models))
	}
	if view.ModelsOther != nil {
		t.Fatalf("modelsOther = %+v, want absent under the cap", view.ModelsOther)
	}
}

func TestModelsPageMatchAndPage(t *testing.T) {
	groups := []valueobject.UsageGroup{
		usageGroup("growth-model-00042", "prov-a", 30),
		usageGroup("growth-model-00043", "prov-a", 20),
		usageGroup("plain", "growth-prov", 10),
	}
	calls := &fakeCalls{delay: func(drepo.UsageQuery) valueobject.UsageReport {
		return reportWithModels(groups...)
	}}
	app := testApp(calls, &fakeConvs{})

	// T4: every word must appear; "00042" excludes 00043 even though
	// "growth" matches both ids.
	page, err := app.ModelsPage(t.Context(), "7d", "growth 00042", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Models) != 1 || page.Models[0].Model != "growth-model-00042" {
		t.Fatalf("q page = %+v", page)
	}

	// T5: words may split across the model id and the provider name —
	// "alpha" lives only in the id, "growth" only in the runtime id.
	calls.delay = func(drepo.UsageQuery) valueobject.UsageReport {
		return reportWithModels(
			usageGroup("alpha-x", "other", 30),
			usageGroup("alpha-y", "growth-prov", 20),
			usageGroup("beta", "growth-prov", 10),
		)
	}
	page, err = app.ModelsPage(t.Context(), "7d", "alpha growth", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Models[0].Model != "alpha-y" {
		t.Fatalf("split-word page = %+v", page)
	}
}

func TestModelsPagePagingAndClamp(t *testing.T) {
	// T6: five groups, token totals 50..10 — sorted descending they read
	// m-e, m-d, m-c, m-b, m-a by input.
	groups := []valueobject.UsageGroup{
		usageGroup("m-a", "prov", 10),
		usageGroup("m-b", "prov", 20),
		usageGroup("m-c", "prov", 30),
		usageGroup("m-d", "prov", 40),
		usageGroup("m-e", "prov", 50),
	}
	calls := &fakeCalls{delay: func(drepo.UsageQuery) valueobject.UsageReport {
		return reportWithModels(groups...)
	}}
	app := testApp(calls, &fakeConvs{})

	page, err := app.ModelsPage(t.Context(), "7d", "", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 5 || page.Offset != 1 || page.Limit != 1 {
		t.Fatalf("page meta = %+v", page)
	}
	if len(page.Models) != 1 || page.Models[0].Model != "m-d" {
		t.Fatalf("second group = %+v", page.Models)
	}

	page, err = app.ModelsPage(t.Context(), "7d", "", 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	if page.Limit != 200 || page.Total != 5 || len(page.Models) != 5 {
		t.Fatalf("clamped page = %+v", page)
	}
}

// seriesFixture builds one series entry per model per bucket; entry i
// carries the same token total as its model group so the kept set and
// the fold sums line up with the models cap.
func seriesFixture(starts []time.Time, n int) []valueobject.UsageBucket {
	series := []valueobject.UsageBucket{}
	for _, st := range starts {
		for i := range n {
			tok := int64(n - i)
			series = append(series, valueobject.UsageBucket{
				Start: st, Runtime: enum.RuntimeHarness, RuntimeID: "prov-a",
				Model:    fmt.Sprintf("model-%03d", i),
				Requests: 1, Input: tok, Output: tok,
			})
		}
	}
	return series
}

func modelGroups(n int) []valueobject.UsageGroup {
	groups := make([]valueobject.UsageGroup, 0, n)
	for i := range n {
		groups = append(groups, usageGroup(fmt.Sprintf("model-%03d", i), "prov-a", int64(n-i)))
	}
	return groups
}

func TestUsageCapsSeriesPerBucket(t *testing.T) {
	// S1–S4: 60 model groups across 3 buckets. Every bucket keeps the
	// top-50 groups' entries and folds the ten smallest into one "other"
	// row that sums exactly what it folded.
	starts := []time.Time{
		time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
	}
	calls := &fakeCalls{delay: func(drepo.UsageQuery) valueobject.UsageReport {
		return valueobject.UsageReport{
			Models: modelGroups(60),
			Series: seriesFixture(starts, 60),
		}
	}}
	view, err := testApp(calls, &fakeConvs{}).Usage(t.Context(), "7d", drepo.ModelCallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	byBucket := map[time.Time][]valueobject.UsageBucket{}
	for _, b := range view.Series {
		byBucket[b.Start] = append(byBucket[b.Start], b)
	}
	if len(byBucket) != 3 {
		t.Fatalf("buckets = %d, want 3", len(byBucket))
	}
	for st, entries := range byBucket {
		var kept, others int
		var other valueobject.UsageBucket
		for _, e := range entries {
			if e.Model == "other" {
				others++
				other = e
				continue
			}
			kept++
		}
		if kept != 50 || others != 1 {
			t.Fatalf("bucket %s: kept %d others %d, want 50 + 1", st, kept, others)
		}
		if other.Runtime != "" || other.RuntimeID != "" || !other.Start.Equal(st) {
			t.Fatalf("other row identity: %+v", other)
		}
		// The ten folded groups are model-050…059, tokens 10…1.
		if other.Requests != 10 || other.Input != 55 || other.Output != 55 {
			t.Fatalf("bucket %s other totals = %+v, want requests 10 in/out 55", st, other.UsageTotals)
		}
		// S4: kept + folded still sum to the bucket's uncapped totals.
		var requests, input, output int64
		for _, e := range entries {
			requests += e.Requests
			input += e.Input
			output += e.Output
		}
		if requests != 60 || input != 1830 || output != 1830 {
			t.Fatalf("bucket %s capped totals = %d/%d/%d, want 60/1830/1830", st, requests, input, output)
		}
	}
	// S3: a top-50 model keeps its series in every bucket where it has
	// calls — model-000 (largest) has one entry per bucket.
	var top int
	for _, b := range view.Series {
		if b.Model == "model-000" {
			top++
		}
	}
	if top != 3 {
		t.Fatalf("top model series entries = %d, want 3", top)
	}
}

func TestUsageSeriesNoFoldUnderCap(t *testing.T) {
	// S2: 12 models fit the cap — no "other" entry in any bucket.
	starts := []time.Time{
		time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
	}
	calls := &fakeCalls{delay: func(drepo.UsageQuery) valueobject.UsageReport {
		return valueobject.UsageReport{
			Models: modelGroups(12),
			Series: seriesFixture(starts, 12),
		}
	}}
	view, err := testApp(calls, &fakeConvs{}).Usage(t.Context(), "7d", drepo.ModelCallFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Series) != 24 {
		t.Fatalf("series = %d, want all 24 entries", len(view.Series))
	}
	for _, b := range view.Series {
		if b.Model == "other" {
			t.Fatalf("unexpected other entry: %+v", b)
		}
	}
}

func TestCapUsageSeriesKeepsServiceSplitGroups(t *testing.T) {
	// Two groups share runtime/runtimeId/model and differ only by
	// service: each series row must follow its own group's cap decision —
	// a ChatGPT-plan row never folds into the OpenAI-API group or the
	// other way round, and an unknown-service row outside the kept set
	// still folds into "other".
	at := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	kept := []valueobject.UsageGroup{
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov", Model: "m", Service: enum.ServiceOpenAIAPI, Requests: 1, Input: 10, Output: 10},
		{Runtime: enum.RuntimeHarness, RuntimeID: "prov", Model: "m", Service: enum.ServiceChatGPTPlan, Requests: 1, Input: 20, Output: 20},
	}
	series := []valueobject.UsageBucket{
		{Start: at, Runtime: enum.RuntimeHarness, RuntimeID: "prov", Model: "m", Service: enum.ServiceOpenAIAPI, Requests: 1, Input: 10, Output: 10},
		{Start: at, Runtime: enum.RuntimeHarness, RuntimeID: "prov", Model: "m", Service: enum.ServiceChatGPTPlan, Requests: 1, Input: 20, Output: 20},
		{Start: at, Runtime: enum.RuntimeHarness, RuntimeID: "prov", Model: "m", Service: enum.ServiceUnknown, Requests: 1, Input: 5, Output: 5},
	}
	out := capUsageSeries(series, kept)
	if len(out) != 3 {
		t.Fatalf("capped series = %+v, want 2 kept + 1 fold", out)
	}
	keptServices := map[string]int64{}
	var folded *valueobject.UsageBucket
	for i := range out {
		if out[i].Model == "other" {
			folded = &out[i]
			continue
		}
		keptServices[out[i].Service.String()] += out[i].Input
	}
	if keptServices["openai_api"] != 10 || keptServices["chatgpt_plan"] != 20 {
		t.Fatalf("kept inputs = %v, want openai_api 10 / chatgpt_plan 20", keptServices)
	}
	if folded == nil || folded.Input != 5 || folded.Requests != 1 {
		t.Fatalf("fold row = %+v, want the unknown-service call", folded)
	}
}

func TestModelWordsAndMatch(t *testing.T) {
	// T9: blank queries yield no words and match everything; matching is
	// case-insensitive on both sides.
	for _, q := range []string{"", "   ", " \t "} {
		if words := modelWords(q); len(words) != 0 {
			t.Fatalf("modelWords(%q) = %v, want none", q, words)
		}
		if !modelGroupMatchQ(usageGroup("any", "prov", 1), modelWords(q)) {
			t.Fatalf("blank q must match %q", q)
		}
	}
	words := modelWords("GROWTH 000")
	if len(words) != 2 || words[0] != "growth" || words[1] != "000" {
		t.Fatalf("modelWords = %v", words)
	}
	if !modelGroupMatchQ(usageGroup("growth-model-0001", "prov", 1), words) {
		t.Fatal("uppercase q must match a lowercase id")
	}
	if modelGroupMatchQ(usageGroup("other-0001", "prov", 1), words) {
		t.Fatal("a missing word must not match")
	}
	// A word may live in the runtime id alone.
	if !modelGroupMatchQ(usageGroup("plain", "Growth-Prov", 1), modelWords("growth")) {
		t.Fatal("provider-name word must match")
	}
}
