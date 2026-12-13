package leaderboard

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakeCache is an in-memory drepo.Leaderboard.
type fakeCache struct {
	mu      sync.Mutex
	data    drepo.BenchmarkCache
	loadErr error
}

func (f *fakeCache) Load(context.Context) (drepo.BenchmarkCache, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	out := drepo.BenchmarkCache{}
	for k, v := range f.data {
		out[k] = v
	}
	return out, nil
}

func (f *fakeCache) Save(_ context.Context, source valueobject.BenchmarkSource, snap valueobject.SourceSnapshot) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.data == nil {
		f.data = drepo.BenchmarkCache{}
	}
	f.data[source] = snap
	return nil
}

func (f *fakeCache) seed(source valueobject.BenchmarkSource, snap valueobject.SourceSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.data == nil {
		f.data = drepo.BenchmarkCache{}
	}
	f.data[source] = snap
}

// fakeFetcher counts calls and can be held open to test single-flight.
type fakeFetcher struct {
	mu     sync.Mutex
	calls  int
	result valueobject.FetchedBenchmark
	err    error
	hold   chan struct{}
}

func (f *fakeFetcher) Fetch(ctx context.Context) (valueobject.FetchedBenchmark, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.hold != nil {
		select {
		case <-f.hold:
		case <-ctx.Done():
			return valueobject.FetchedBenchmark{}, ctx.Err()
		}
	}
	return f.result, f.err
}

func (f *fakeFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeProviders struct {
	list []aggregate.Provider
	err  error
}

func (f fakeProviders) List(context.Context) ([]aggregate.Provider, error) {
	return f.list, f.err
}

type effortModelSpec struct {
	id      string
	efforts []enum.Effort
}

func providerWithModels(t *testing.T, id string, models ...string) aggregate.Provider {
	t.Helper()
	specs := make([]effortModelSpec, 0, len(models))
	for _, m := range models {
		specs = append(specs, effortModelSpec{id: m})
	}
	return providerWithSpecs(t, id, specs...)
}

func providerWithSpecs(t *testing.T, id string, specs ...effortModelSpec) aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider(id, "Provider "+id, "https://example.com", enum.StyleCompletion)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	entries := make([]entity.Model, 0, len(specs))
	for _, spec := range specs {
		model, err := entity.NewModel(spec.id)
		if err != nil {
			t.Fatalf("NewModel: %v", err)
		}
		if spec.efforts != nil {
			model.SetSupportedEfforts(spec.efforts)
		}
		entries = append(entries, model)
	}
	p.SetModels(entries)
	return p
}

func f64p(v float64) *float64 { return &v }

func benchEntry(source valueobject.BenchmarkSource, display, key string, score float64) valueobject.BenchmarkEntry {
	return valueobject.BenchmarkEntry{
		Source: source, ModelDisplay: display, Key: key, Score: score, Agent: "Harness",
	}
}

func TestVerdictParityWithDecide(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSwebench, valueobject.SourceSnapshot{
		Entries:   []valueobject.BenchmarkEntry{benchEntry(valueobject.SourceSwebench, "Claude Sonnet 4.5", "4 5 claude sonnet", 72.5)},
		FetchedAt: now,
	})
	cache.seed(valueobject.SourceArena, valueobject.SourceSnapshot{
		Entries:   []valueobject.BenchmarkEntry{{Source: valueobject.SourceArena, ModelDisplay: "GPT-5", Key: "5 gpt", Score: 1500}},
		FetchedAt: now,
	})
	tier := valueobject.TierSmall
	settings := Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceSwebench: {FrontierMin: f64p(80), MidMin: f64p(50)},
			valueobject.SourceArena:    {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
		Overrides: map[string]valueobject.Tier{"prov_a:ovr-model": tier},
	}
	svc := New(Deps{Cache: cache, Settings: settings, Now: func() time.Time { return now }})

	for name, tc := range map[string]struct {
		providerID, modelID string
	}{
		"swebench classified":     {"prov_a", "anthropic/claude-sonnet-4.5"},
		"arena classified":        {"prov_a", "openai/gpt-5"},
		"override":                {"prov_a", "ovr-model"},
		"unmatched":               {"prov_a", "unknown/model-x"},
		"override other provider": {"prov_b", "ovr-model"},
	} {
		got, err := svc.Verdict(context.Background(), tc.providerID, tc.modelID, "")
		if err != nil {
			t.Fatalf("%s: Verdict: %v", name, err)
		}
		// Rebuild the same input Decide would see, independently.
		key := valueobject.NameKey(tc.modelID)
		in := valueobject.TierInput{Key: key}
		if ov, ok := settings.Overrides[tc.providerID+":"+tc.modelID]; ok {
			t := ov
			in.Override = &t
		}
		for _, source := range []valueobject.BenchmarkSource{valueobject.SourceSwebench, valueobject.SourceArena} {
			snap := cache.data[source]
			si := valueobject.SourceInput{
				Source: source, Entries: snap.Entries, FetchedAt: snap.FetchedAt,
				Thresholds: settings.Thresholds[source],
			}
			if source == valueobject.SourceSwebench {
				in.Swebench = si
			} else {
				in.Arena = si
			}
		}
		want := valueobject.Decide(in)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Verdict = %+v, Decide = %+v", name, got, want)
		}
	}
}

func TestVerdictNotFetched(t *testing.T) {
	svc := New(Deps{Cache: &fakeCache{}, Settings: Settings{}})
	v, err := svc.Verdict(context.Background(), "p", "m", "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Reason != valueobject.ReasonNotFetched || v.Tier != valueobject.TierUnknown {
		t.Fatalf("verdict = %+v, want unknown/not_fetched", v)
	}
}

func TestRefreshSingleFlight(t *testing.T) {
	now := time.Now()
	swe := &fakeFetcher{result: valueobject.FetchedBenchmark{Entries: []valueobject.BenchmarkEntry{benchEntry(valueobject.SourceSwebench, "M", "k", 70)}, UpstreamDate: "2026-02-26"}}
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{Entries: []valueobject.BenchmarkEntry{{Source: valueobject.SourceArena, ModelDisplay: "A", Key: "a", Score: 1400}}, UpstreamDate: "2026-11-22"}}
	swe.hold, arena.hold = make(chan struct{}), make(chan struct{})
	cache := &fakeCache{}
	svc := New(Deps{
		Cache:    cache,
		Fetchers: map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher{valueobject.SourceSwebench: swe, valueobject.SourceArena: arena},
		Now:      func() time.Time { return now },
	})

	type result struct {
		st RefreshStatus
		jn bool
	}
	first := make(chan result, 1)
	second := make(chan result, 1)
	go func() {
		st, jn := svc.Refresh(context.Background())
		first <- result{st, jn}
	}()
	// Wait until both fetches are in flight, then join from a second caller.
	deadline := time.Now().Add(2 * time.Second)
	for swe.callCount()+arena.callCount() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	go func() {
		st, jn := svc.Refresh(context.Background())
		second <- result{st, jn}
	}()
	// Let the second caller reach the join wait, then release the fetches.
	time.Sleep(20 * time.Millisecond)
	close(swe.hold)
	close(arena.hold)
	res := <-first
	res2 := <-second
	if res.jn {
		t.Fatal("first Refresh must lead, not join")
	}
	if !res2.jn {
		t.Fatal("second Refresh must join the running one")
	}
	st2 := res2.st
	if swe.callCount() != 1 || arena.callCount() != 1 {
		t.Fatalf("fetcher calls = %d/%d, want 1 each", swe.callCount(), arena.callCount())
	}
	if len(res.st.Results) != 2 || len(st2.Results) != 2 {
		t.Fatalf("statuses = %+v / %+v", res.st, st2)
	}
	for _, r := range res.st.Results {
		if r.Error != "" {
			t.Fatalf("refresh result = %+v", r)
		}
	}
	// Both snapshots landed in the cache.
	stored, err := cache.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored[valueobject.SourceSwebench].Entries) != 1 || len(stored[valueobject.SourceArena].Entries) != 1 {
		t.Fatalf("cache = %+v", stored)
	}
}

func TestStartDoesNotBlockOnFetch(t *testing.T) {
	swe := &fakeFetcher{hold: make(chan struct{})}
	arena := &fakeFetcher{}
	svc := New(Deps{
		Cache:    &fakeCache{},
		Fetchers: map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher{valueobject.SourceSwebench: swe, valueobject.SourceArena: arena},
	})

	if joined := svc.Start(); joined {
		t.Fatal("first Start must lead, not join")
	}
	// Start returned while the swebench fetch is still gated.
	deadline := time.Now().Add(2 * time.Second)
	for swe.callCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if swe.callCount() != 1 {
		t.Fatalf("fetcher calls = %d, want 1", swe.callCount())
	}
	if !svc.Refreshing() {
		t.Fatal("Refreshing must be true while the fetch is gated")
	}
	if joined := svc.Start(); !joined {
		t.Fatal("second Start during a refresh must report joined")
	}
	if swe.callCount() != 1 || arena.callCount() > 1 {
		t.Fatalf("joined Start must not refetch: %d/%d", swe.callCount(), arena.callCount())
	}

	close(swe.hold)
	deadline = time.Now().Add(2 * time.Second)
	for svc.Refreshing() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if svc.Refreshing() {
		t.Fatal("refresh did not complete after the gate opened")
	}
}

func TestRefreshFailOpenPerSource(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	prev := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSwebench, valueobject.SourceSnapshot{
		Entries:   []valueobject.BenchmarkEntry{benchEntry(valueobject.SourceSwebench, "Old", "old", 55)},
		FetchedAt: prev,
	})
	swe := &fakeFetcher{err: errors.New("swebench: context deadline exceeded (after 3 attempts)")}
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries:      []valueobject.BenchmarkEntry{{Source: valueobject.SourceArena, ModelDisplay: "A", Key: "a", Score: 1400}},
		UpstreamDate: "2026-11-22",
	}}
	svc := New(Deps{
		Cache:    cache,
		Fetchers: map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher{valueobject.SourceSwebench: swe, valueobject.SourceArena: arena},
		Now:      func() time.Time { return now },
	})

	st, joined := svc.Refresh(context.Background())
	if joined {
		t.Fatal("unexpected join")
	}
	var sweRes, arenaRes *SourceRefresh
	for i := range st.Results {
		switch st.Results[i].Source {
		case valueobject.SourceSwebench:
			sweRes = &st.Results[i]
		case valueobject.SourceArena:
			arenaRes = &st.Results[i]
		}
	}
	if sweRes == nil || arenaRes == nil {
		t.Fatalf("results = %+v", st.Results)
	}
	if sweRes.Error == "" || arenaRes.Error != "" {
		t.Fatalf("swebench err=%q arena err=%q", sweRes.Error, arenaRes.Error)
	}

	stored, err := cache.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sweSnap := stored[valueobject.SourceSwebench]
	if len(sweSnap.Entries) != 1 || sweSnap.Entries[0].ModelDisplay != "Old" {
		t.Fatalf("fail-open lost previous entries: %+v", sweSnap.Entries)
	}
	if !sweSnap.FetchedAt.Equal(prev) {
		t.Fatalf("fail-open moved FetchedAt to %v", sweSnap.FetchedAt)
	}
	if sweSnap.LastError != "swebench: context deadline exceeded (after 3 attempts)" || !sweSnap.LastErrorAt.Equal(now) {
		t.Fatalf("fail-open error fields = %q @ %v", sweSnap.LastError, sweSnap.LastErrorAt)
	}
	arenaSnap := stored[valueobject.SourceArena]
	if len(arenaSnap.Entries) != 1 || arenaSnap.UpstreamDate != "2026-11-22" || arenaSnap.LastError != "" {
		t.Fatalf("arena snapshot = %+v", arenaSnap)
	}
}

func TestSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSwebench, valueobject.SourceSnapshot{
		Entries:      []valueobject.BenchmarkEntry{benchEntry(valueobject.SourceSwebench, "Claude Sonnet 4.5", "4 5 claude sonnet", 72.5)},
		FetchedAt:    now,
		UpstreamDate: "2026-02-26",
	})
	cache.seed(valueobject.SourceArena, valueobject.SourceSnapshot{
		Entries:   []valueobject.BenchmarkEntry{{Source: valueobject.SourceArena, ModelDisplay: "GPT-5", Key: "5 gpt", Score: 1500}},
		FetchedAt: now,
	})
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "anthropic/claude-sonnet-4.5", "openai/gpt-5", "other/unknown"),
	}}
	settings := Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceSwebench: {FrontierMin: f64p(80), MidMin: f64p(50)},
			valueobject.SourceArena:    {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
	}
	svc := New(Deps{Cache: cache, Providers: providers, Settings: settings, Now: func() time.Time { return now }})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Sources) != 2 {
		t.Fatalf("sources = %+v", snap.Sources)
	}
	if snap.Sources[0].ID != valueobject.SourceSwebench || snap.Sources[0].Name != "SWE-bench" ||
		snap.Sources[0].UpstreamDate != "2026-02-26" {
		t.Fatalf("source view = %+v", snap.Sources[0])
	}
	if len(snap.Swebench) != 1 || len(snap.Arena) != 1 {
		t.Fatalf("rows = %d/%d", len(snap.Swebench), len(snap.Arena))
	}
	if len(snap.Models) != 3 {
		t.Fatalf("models = %+v", snap.Models)
	}
	byID := map[string]ModelBenchmark{}
	for _, m := range snap.Models {
		byID[m.ModelID] = m
	}
	swe := byID["anthropic/claude-sonnet-4.5"]
	if swe.Verdict.Tier != valueobject.TierMid || swe.Verdict.Reason != valueobject.ReasonSwebench {
		t.Fatalf("swe verdict = %+v", swe.Verdict)
	}
	if swe.Swebench == nil || swe.Swebench.Score != 72.5 || swe.Arena != nil {
		t.Fatalf("matched entries = %+v/%+v", swe.Swebench, swe.Arena)
	}
	arenaM := byID["openai/gpt-5"]
	if arenaM.Verdict.Tier != valueobject.TierFrontier || arenaM.Verdict.Reason != valueobject.ReasonArena {
		t.Fatalf("arena verdict = %+v", arenaM.Verdict)
	}
	if arenaM.Arena == nil || arenaM.Arena.Score != 1500 || arenaM.Swebench != nil {
		t.Fatalf("matched entries = %+v/%+v", arenaM.Swebench, arenaM.Arena)
	}
	unknown := byID["other/unknown"]
	if unknown.Verdict.Reason != valueobject.ReasonUnmatched || unknown.Swebench != nil || unknown.Arena != nil {
		t.Fatalf("unknown verdict = %+v", unknown.Verdict)
	}
}

func TestRunRefreshesStaleCache(t *testing.T) {
	now := time.Now()
	old := now.Add(-25 * time.Hour)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSwebench, valueobject.SourceSnapshot{FetchedAt: old})
	cache.seed(valueobject.SourceArena, valueobject.SourceSnapshot{FetchedAt: old})
	swe := &fakeFetcher{result: valueobject.FetchedBenchmark{}}
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{}}
	svc := New(Deps{
		Cache:    cache,
		Fetchers: map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher{valueobject.SourceSwebench: swe, valueobject.SourceArena: arena},
		Now:      func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for swe.callCount()+arena.callCount() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if swe.callCount() != 1 || arena.callCount() != 1 {
		t.Fatalf("stale cache must refresh once at start: %d/%d", swe.callCount(), arena.callCount())
	}
}

func TestRunSkipsFreshCache(t *testing.T) {
	now := time.Now()
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSwebench, valueobject.SourceSnapshot{FetchedAt: now})
	cache.seed(valueobject.SourceArena, valueobject.SourceSnapshot{FetchedAt: now})
	swe := &fakeFetcher{}
	arena := &fakeFetcher{}
	svc := New(Deps{
		Cache:    cache,
		Fetchers: map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher{valueobject.SourceSwebench: swe, valueobject.SourceArena: arena},
		Now:      func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if swe.callCount() != 0 || arena.callCount() != 0 {
		t.Fatalf("fresh cache must not refresh at start: %d/%d", swe.callCount(), arena.callCount())
	}
}

func TestSnapshotEffortRows(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSwebench, valueobject.SourceSnapshot{FetchedAt: now})
	cache.seed(valueobject.SourceArena, valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			{Source: valueobject.SourceArena, ModelDisplay: "Claude Opus 5 (High)", Key: "5 claude opus", Score: 1500, Effort: enum.EffortHigh},
			{Source: valueobject.SourceArena, ModelDisplay: "Claude Opus 5 (Max)", Key: "5 claude opus", Score: 1520, Effort: enum.EffortMax},
		},
		FetchedAt: now,
	})
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithSpecs(t, "prov_a",
			effortModelSpec{id: "anthropic/claude-opus-5", efforts: []enum.Effort{enum.EffortDefault, enum.EffortHigh, enum.EffortMax}},
			effortModelSpec{id: "other/plain"},
		),
	}}
	settings := Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceArena: {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
	}
	svc := New(Deps{Cache: cache, Providers: providers, Settings: settings, Now: func() time.Time { return now }})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	var opus []ModelBenchmark
	for _, m := range snap.Models {
		if m.ModelID == "anthropic/claude-opus-5" {
			opus = append(opus, m)
		}
	}
	if len(opus) != 3 {
		t.Fatalf("opus rows = %+v, want default+high+max", opus)
	}
	wantEfforts := []enum.Effort{"", enum.EffortHigh, enum.EffortMax}
	for i, m := range opus {
		if m.Effort != wantEfforts[i] {
			t.Fatalf("row %d effort = %q, want %q (default first, catalog order, default skipped)", i, m.Effort, wantEfforts[i])
		}
	}
	// The default row sees only the unstated arena rows — none exist, so
	// it is unmatched while high and max classify.
	if opus[0].Verdict.Reason != valueobject.ReasonUnmatched {
		t.Fatalf("default verdict = %+v, want unmatched", opus[0].Verdict)
	}
	if opus[0].Arena != nil {
		t.Fatalf("default row matched an effort row: %+v", opus[0].Arena)
	}
	if opus[1].Verdict.Reason != valueobject.ReasonArena || opus[1].Arena == nil || opus[1].Arena.Score != 1500 {
		t.Fatalf("high verdict = %+v arena=%+v", opus[1].Verdict, opus[1].Arena)
	}
	if opus[2].Verdict.Reason != valueobject.ReasonArena || opus[2].Arena == nil || opus[2].Arena.Score != 1520 {
		t.Fatalf("max verdict = %+v arena=%+v", opus[2].Verdict, opus[2].Arena)
	}
	// A model without SupportedEfforts yields exactly the default row.
	plain := 0
	for _, m := range snap.Models {
		if m.ModelID == "other/plain" {
			plain++
		}
	}
	if plain != 1 {
		t.Fatalf("plain rows = %d, want 1", plain)
	}
}

func TestSnapshotVerdictParityPerRow(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSwebench, valueobject.SourceSnapshot{
		Entries:   []valueobject.BenchmarkEntry{benchEntry(valueobject.SourceSwebench, "Claude Sonnet 4.5", "4 5 claude sonnet", 72.5)},
		FetchedAt: now,
	})
	cache.seed(valueobject.SourceArena, valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			{Source: valueobject.SourceArena, ModelDisplay: "Claude Opus 5 (High)", Key: "5 claude opus", Score: 1500, Effort: enum.EffortHigh},
		},
		FetchedAt: now,
	})
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithSpecs(t, "prov_a",
			effortModelSpec{id: "anthropic/claude-sonnet-4.5"},
			effortModelSpec{id: "anthropic/claude-opus-5", efforts: []enum.Effort{enum.EffortHigh, enum.EffortMax}},
		),
	}}
	settings := Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceSwebench: {FrontierMin: f64p(80), MidMin: f64p(50)},
			valueobject.SourceArena:    {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
		Overrides: map[string]valueobject.Tier{"prov_a:anthropic/claude-opus-5": valueobject.TierMid},
	}
	svc := New(Deps{Cache: cache, Providers: providers, Settings: settings, Now: func() time.Time { return now }})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Models) != 4 {
		t.Fatalf("models = %+v, want 1 + 3 effort rows", snap.Models)
	}
	for _, row := range snap.Models {
		got, err := svc.Verdict(context.Background(), row.ProviderID, row.ModelID, row.Effort)
		if err != nil {
			t.Fatalf("Verdict(%s,%s,%s): %v", row.ProviderID, row.ModelID, row.Effort, err)
		}
		if !reflect.DeepEqual(got, row.Verdict) {
			t.Errorf("row %s/%s effort %q: Verdict = %+v, snapshot = %+v", row.ProviderID, row.ModelID, row.Effort, got, row.Verdict)
		}
	}
}

func TestRefreshStoresAmbiguousArenaRows(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{
			{Source: valueobject.SourceArena, ModelDisplay: "Claude Opus 5 (High)", Key: "5 claude opus", Score: 1500, Effort: enum.EffortHigh},
			{Source: valueobject.SourceArena, ModelDisplay: "Claude Opus 5 (High)", Key: "5 claude opus", Score: 1490, Effort: enum.EffortHigh},
		},
	}}
	swe := &fakeFetcher{result: valueobject.FetchedBenchmark{}}
	svc := New(Deps{
		Cache: &fakeCache{},
		Fetchers: map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher{
			valueobject.SourceSwebench: swe,
			valueobject.SourceArena:    arena,
		},
		Now: func() time.Time { return now },
	})
	st, _ := svc.Refresh(context.Background())
	for _, r := range st.Results {
		if r.Error != "" {
			t.Fatalf("refresh result = %+v", r)
		}
	}
	stored, err := svc.deps.Cache.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	entries := stored[valueobject.SourceArena].Entries
	if len(entries) != 2 {
		t.Fatalf("stored entries = %+v, want both duplicates kept", entries)
	}
	for _, e := range entries {
		if !e.Ambiguous {
			t.Fatalf("stored entry not flagged ambiguous: %+v", e)
		}
	}
}

func TestSnapshotAliasReachesOnlyItsRow(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSwebench, valueobject.SourceSnapshot{FetchedAt: now})
	cache.seed(valueobject.SourceArena, valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			// Keys elsewhere — only the pinned display can find this row.
			{Source: valueobject.SourceArena, ModelDisplay: "Pinned Display", Key: "unrelated", Score: 1550, Effort: enum.EffortHigh},
			// A key+effort match that the alias must override.
			{Source: valueobject.SourceArena, ModelDisplay: "Natural Match", Key: "5 claude opus", Score: 1300, Effort: enum.EffortHigh},
		},
		FetchedAt: now,
	})
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithSpecs(t, "prov_a", effortModelSpec{
			id:      "anthropic/claude-opus-5",
			efforts: []enum.Effort{enum.EffortHigh},
		}),
	}}
	settings := Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceArena: {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
		Aliases: map[string]string{
			"prov_a:anthropic/claude-opus-5:high": "Pinned Display",
		},
	}
	svc := New(Deps{Cache: cache, Providers: providers, Settings: settings, Now: func() time.Time { return now }})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	var high, def *ModelBenchmark
	for i := range snap.Models {
		switch snap.Models[i].Effort {
		case enum.EffortHigh:
			high = &snap.Models[i]
		case "":
			def = &snap.Models[i]
		}
	}
	if high == nil || def == nil {
		t.Fatalf("rows = %+v, want default+high", snap.Models)
	}
	// The alias pins the high row to "Pinned Display" — frontier on 1550,
	// not the natural 1300 mid match.
	if high.Verdict.Reason != valueobject.ReasonArena || high.Verdict.Tier != valueobject.TierFrontier ||
		high.Verdict.Match == nil || high.Verdict.Match.ModelDisplay != "Pinned Display" {
		t.Fatalf("high verdict = %+v", high.Verdict)
	}
	// The Arena card is the same ArenaMatches step Decide ran — the
	// pinned row, identical to the verdict's match.
	if high.Arena == nil || high.Arena.ModelDisplay != "Pinned Display" || high.Arena.Score != 1550 {
		t.Fatalf("high arena match = %+v, want the pinned row", high.Arena)
	}
	if high.Verdict.Match != nil && high.Arena.ModelDisplay != high.Verdict.Match.ModelDisplay {
		t.Fatalf("arena card %q disagrees with matchedDisplay %q", high.Arena.ModelDisplay, high.Verdict.Match.ModelDisplay)
	}
	// The default row has no alias — the pinned display is effort-high
	// anyway, and no unstated arena row exists: unmatched.
	if def.Verdict.Reason != valueobject.ReasonUnmatched {
		t.Fatalf("default verdict = %+v, want unmatched", def.Verdict)
	}
	// Parity: Verdict on each row's own effort equals the snapshot row.
	for _, row := range snap.Models {
		got, err := svc.Verdict(context.Background(), row.ProviderID, row.ModelID, row.Effort)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, row.Verdict) {
			t.Errorf("row effort %q: Verdict = %+v, snapshot = %+v", row.Effort, got, row.Verdict)
		}
	}
}
