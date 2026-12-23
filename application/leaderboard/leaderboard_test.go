package leaderboard

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// fakeCache is an in-memory drepo.Leaderboard.
type fakeCache struct {
	mu      sync.Mutex
	snap    valueobject.SourceSnapshot
	loadErr error
}

func (f *fakeCache) Load(context.Context) (valueobject.SourceSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.loadErr != nil {
		return valueobject.SourceSnapshot{}, f.loadErr
	}
	return f.snap, nil
}

func (f *fakeCache) Save(_ context.Context, snap valueobject.SourceSnapshot) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snap = snap
	return nil
}

func (f *fakeCache) seed(snap valueobject.SourceSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snap = snap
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
	f.mu.Lock()
	defer f.mu.Unlock()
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
	name    string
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
		if spec.name != "" {
			model.SetName(spec.name)
		}
		if spec.efforts != nil {
			model.SetSupportedEfforts(spec.efforts)
		}
		entries = append(entries, model)
	}
	p.SetModels(entries)
	return p
}

func arenaBench(display, key string, score float64) valueobject.BenchmarkEntry {
	return valueobject.BenchmarkEntry{
		Source: valueobject.SourceArena, ModelDisplay: display, Key: key, Score: score,
	}
}

func arenaThresholds() valueobject.Thresholds {
	return valueobject.Thresholds{FrontierMin: new(1400.0), MidMin: new(1200.0)}
}

func TestVerdictParityWithDecide(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			arenaBench("Claude Sonnet 4.5", "4 5 claude sonnet", 1500),
			{Source: valueobject.SourceArena, ModelDisplay: "GPT-5 High", Key: "5 gpt", Score: 1520, Effort: enum.EffortHigh},
		},
		FetchedAt: now,
	})
	tier := valueobject.TierSmall
	settings := Settings{
		Thresholds: arenaThresholds(),
		Overrides:  map[string]valueobject.Tier{"prov_a:ovr-model": tier},
	}
	svc := New(Deps{Cache: cache, Settings: settings, Now: func() time.Time { return now }})

	for name, tc := range map[string]struct {
		providerID, modelID string
		effort              enum.Effort
	}{
		"arena classified":        {"prov_a", "anthropic/claude-sonnet-4.5", ""},
		"arena effort classified": {"prov_a", "openai/gpt-5", enum.EffortHigh},
		"override":                {"prov_a", "ovr-model", ""},
		"unmatched":               {"prov_a", "unknown/model-x", ""},
		"override other provider": {"prov_b", "ovr-model", ""},
	} {
		got, err := svc.Verdict(context.Background(), tc.providerID, tc.modelID, tc.effort)
		if err != nil {
			t.Fatalf("%s: Verdict: %v", name, err)
		}
		// Rebuild the same input Decide would see, independently.
		in := valueobject.TierInput{Key: valueobject.NameKey(tc.modelID), Effort: tc.effort}
		if ov, ok := settings.Overrides[tc.providerID+":"+tc.modelID]; ok {
			t := ov
			in.Override = &t
		}
		wireEffort := "default"
		if tc.effort != "" {
			wireEffort = tc.effort.String()
		}
		if alias, ok := settings.Aliases[tc.providerID+":"+tc.modelID+":"+wireEffort]; ok {
			a := alias
			in.ArenaAlias = &a
		}
		in.Arena = valueobject.SourceInput{
			Source:     valueobject.SourceArena,
			Entries:    cache.snap.Entries,
			FetchedAt:  cache.snap.FetchedAt,
			Thresholds: settings.Thresholds,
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

func TestVerdictCacheError(t *testing.T) {
	cache := &fakeCache{loadErr: errors.New("cache corrupt")}
	svc := New(Deps{Cache: cache})
	if _, err := svc.Verdict(context.Background(), "p", "m", ""); err == nil {
		t.Fatal("Verdict must surface the cache error")
	}
	if _, err := svc.Snapshot(context.Background()); err == nil {
		t.Fatal("Snapshot must surface the cache error")
	}
}

func TestRefreshSingleFlight(t *testing.T) {
	now := time.Now()
	arena := &fakeFetcher{
		result: valueobject.FetchedBenchmark{
			Entries:      []valueobject.BenchmarkEntry{arenaBench("A", "a", 1400)},
			UpstreamDate: "2026-11-22",
		},
		hold: make(chan struct{}),
	}
	cache := &fakeCache{}
	svc := New(Deps{Cache: cache, Fetcher: arena, Now: func() time.Time { return now }})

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
	// Wait until the fetch is in flight, then join from a second caller.
	deadline := time.Now().Add(2 * time.Second)
	for arena.callCount() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	go func() {
		st, jn := svc.Refresh(context.Background())
		second <- result{st, jn}
	}()
	// Let the second caller reach the join wait, then release the fetch.
	time.Sleep(20 * time.Millisecond)
	close(arena.hold)
	res := <-first
	res2 := <-second
	if res.jn {
		t.Fatal("first Refresh must lead, not join")
	}
	if !res2.jn {
		t.Fatal("second Refresh must join the running one")
	}
	if arena.callCount() != 1 {
		t.Fatalf("fetcher calls = %d, want 1", arena.callCount())
	}
	if res.st.Error != "" || res.st.Entries != 1 {
		t.Fatalf("refresh status = %+v", res.st)
	}
	if res2.st.Error != "" || res2.st.Entries != 1 {
		t.Fatalf("joined refresh status = %+v", res2.st)
	}
	// The snapshot landed in the cache.
	stored, err := cache.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Entries) != 1 {
		t.Fatalf("cache = %+v", stored)
	}
}

func TestStartDoesNotBlockOnFetch(t *testing.T) {
	arena := &fakeFetcher{hold: make(chan struct{})}
	svc := New(Deps{Cache: &fakeCache{}, Fetcher: arena})

	if joined := svc.Start(); joined {
		t.Fatal("first Start must lead, not join")
	}
	// Start returned while the fetch is still gated.
	deadline := time.Now().Add(2 * time.Second)
	for arena.callCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if arena.callCount() != 1 {
		t.Fatalf("fetcher calls = %d, want 1", arena.callCount())
	}
	if !svc.Refreshing() {
		t.Fatal("Refreshing must be true while the fetch is gated")
	}
	if joined := svc.Start(); !joined {
		t.Fatal("second Start during a refresh must report joined")
	}
	if arena.callCount() != 1 {
		t.Fatalf("joined Start must not refetch: %d", arena.callCount())
	}

	close(arena.hold)
	deadline = time.Now().Add(2 * time.Second)
	for svc.Refreshing() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if svc.Refreshing() {
		t.Fatal("refresh did not complete after the gate opened")
	}
}

func TestRefreshFailOpenKeepsPriorSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	prev := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{
		Entries:   []valueobject.BenchmarkEntry{arenaBench("Old", "old", 1300)},
		FetchedAt: prev,
	})
	arena := &fakeFetcher{err: errors.New("arena: HTTP 500 (after 3 attempts)")}
	svc := New(Deps{Cache: cache, Fetcher: arena, Now: func() time.Time { return now }})

	st, joined := svc.Refresh(context.Background())
	if joined {
		t.Fatal("unexpected join")
	}
	if st.Error != "arena: HTTP 500 (after 3 attempts)" {
		t.Fatalf("refresh status = %+v", st)
	}

	stored, err := cache.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Entries) != 1 || stored.Entries[0].ModelDisplay != "Old" {
		t.Fatalf("fail-open lost previous entries: %+v", stored.Entries)
	}
	if !stored.FetchedAt.Equal(prev) {
		t.Fatalf("fail-open moved FetchedAt to %v", stored.FetchedAt)
	}
	if stored.LastError != "arena: HTTP 500 (after 3 attempts)" || !stored.LastErrorAt.Equal(now) {
		t.Fatalf("fail-open error fields = %q @ %v", stored.LastError, stored.LastErrorAt)
	}
}

func TestRefreshReplacesSnapshotOnSuccess(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	prev := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{
		Entries:     []valueobject.BenchmarkEntry{arenaBench("Old", "old", 1300)},
		FetchedAt:   prev,
		LastError:   "arena: HTTP 500 (after 3 attempts)",
		LastErrorAt: prev,
	})
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries:      []valueobject.BenchmarkEntry{arenaBench("New", "new", 1500)},
		UpstreamDate: "2026-11-22",
	}}
	svc := New(Deps{Cache: cache, Fetcher: arena, Now: func() time.Time { return now }})

	st, _ := svc.Refresh(context.Background())
	if st.Error != "" || st.Entries != 1 {
		t.Fatalf("refresh status = %+v", st)
	}
	stored, err := cache.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Entries) != 1 || stored.Entries[0].ModelDisplay != "New" ||
		!stored.FetchedAt.Equal(now) || stored.UpstreamDate != "2026-11-22" ||
		stored.LastError != "" || !stored.LastErrorAt.IsZero() {
		t.Fatalf("snapshot = %+v", stored)
	}
}

func TestSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			arenaBench("Claude Sonnet 4.5", "4 5 claude sonnet", 1500),
			{Source: valueobject.SourceArena, ModelDisplay: "GPT-5 High", Key: "5 gpt", Score: 1520, Effort: enum.EffortHigh},
		},
		FetchedAt:    now,
		UpstreamDate: "2026-11-22",
	})
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "anthropic/claude-sonnet-4.5", "openai/gpt-5", "other/unknown"),
	}}
	svc := New(Deps{Cache: cache, Providers: providers, Settings: Settings{Thresholds: arenaThresholds()}, Now: func() time.Time { return now }})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Sources) != 1 {
		t.Fatalf("sources = %+v", snap.Sources)
	}
	if snap.Sources[0].ID != valueobject.SourceArena || snap.Sources[0].Name != "LMArena" ||
		snap.Sources[0].UpstreamDate != "2026-11-22" {
		t.Fatalf("source view = %+v", snap.Sources[0])
	}
	if len(snap.Arena) != 2 {
		t.Fatalf("arena rows = %d", len(snap.Arena))
	}
	// Model rows: sonnet (default effort) matches the unstated arena row;
	// gpt-5's only arena row is effort-high, so its default row is
	// unmatched; unknown matches nothing.
	if len(snap.Models) != 3 {
		t.Fatalf("models = %+v", snap.Models)
	}
	byID := map[string]ModelBenchmark{}
	for _, m := range snap.Models {
		byID[m.ModelID+"/"+string(m.Effort)] = m
	}
	sonnet := byID["anthropic/claude-sonnet-4.5/"]
	if sonnet.Verdict.Tier != valueobject.TierFrontier || sonnet.Verdict.Reason != valueobject.ReasonArena {
		t.Fatalf("sonnet verdict = %+v", sonnet.Verdict)
	}
	if sonnet.Arena == nil || sonnet.Arena.Score != 1500 {
		t.Fatalf("matched entry = %+v", sonnet.Arena)
	}
	gpt := byID["openai/gpt-5/"]
	if gpt.Verdict.Reason != valueobject.ReasonUnmatched || gpt.Arena != nil {
		t.Fatalf("gpt-5 default verdict = %+v arena=%+v", gpt.Verdict, gpt.Arena)
	}
	unknown := byID["other/unknown/"]
	if unknown.Verdict.Reason != valueobject.ReasonUnmatched || unknown.Arena != nil {
		t.Fatalf("unknown verdict = %+v", unknown.Verdict)
	}
}

func TestRunRefreshesStaleCache(t *testing.T) {
	now := time.Now()
	old := now.Add(-25 * time.Hour)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{FetchedAt: old})
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{}}
	svc := New(Deps{
		Cache:   cache,
		Fetcher: arena,
		Now:     func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for arena.callCount() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if arena.callCount() != 1 {
		t.Fatalf("stale cache must refresh once at start: %d", arena.callCount())
	}
}

func TestRunRefreshesMissingCache(t *testing.T) {
	now := time.Now()
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{}}
	svc := New(Deps{
		Cache:   &fakeCache{},
		Fetcher: arena,
		Now:     func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for arena.callCount() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if arena.callCount() != 1 {
		t.Fatalf("missing cache must refresh once at start: %d", arena.callCount())
	}
}

func TestRunSkipsFreshCache(t *testing.T) {
	now := time.Now()
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{FetchedAt: now})
	arena := &fakeFetcher{}
	svc := New(Deps{
		Cache:   cache,
		Fetcher: arena,
		Now:     func() time.Time { return now },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { svc.Run(ctx); close(done) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if arena.callCount() != 0 {
		t.Fatalf("fresh cache must not refresh at start: %d", arena.callCount())
	}
}

func TestSnapshotEffortRows(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{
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
	svc := New(Deps{Cache: cache, Providers: providers, Settings: Settings{Thresholds: arenaThresholds()}, Now: func() time.Time { return now }})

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
	// Rated rows sort by score — max 1520, then high 1500 — and the
	// unrated default row lands last.
	wantEfforts := []enum.Effort{enum.EffortMax, enum.EffortHigh, ""}
	for i, m := range opus {
		if m.Effort != wantEfforts[i] {
			t.Fatalf("row %d effort = %q, want %q (rating order, unrated last)", i, m.Effort, wantEfforts[i])
		}
	}
	// The default row sees only the unstated arena rows — none exist, so
	// it is unmatched while high and max classify.
	if opus[2].Verdict.Reason != valueobject.ReasonUnmatched {
		t.Fatalf("default verdict = %+v, want unmatched", opus[2].Verdict)
	}
	if opus[2].Arena != nil {
		t.Fatalf("default row matched an effort row: %+v", opus[2].Arena)
	}
	if opus[1].Verdict.Reason != valueobject.ReasonArena || opus[1].Arena == nil || opus[1].Arena.Score != 1500 {
		t.Fatalf("high verdict = %+v arena=%+v", opus[1].Verdict, opus[1].Arena)
	}
	if opus[0].Verdict.Reason != valueobject.ReasonArena || opus[0].Arena == nil || opus[0].Arena.Score != 1520 {
		t.Fatalf("max verdict = %+v arena=%+v", opus[0].Verdict, opus[0].Arena)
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
	cache.seed(valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			arenaBench("Claude Sonnet 4.5", "4 5 claude sonnet", 1500),
			{Source: valueobject.SourceArena, ModelDisplay: "Claude Opus 5 (High)", Key: "5 claude opus", Score: 1520, Effort: enum.EffortHigh},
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
		Thresholds: arenaThresholds(),
		Overrides:  map[string]valueobject.Tier{"prov_a:anthropic/claude-opus-5": valueobject.TierMid},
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
	svc := New(Deps{
		Cache:   &fakeCache{},
		Fetcher: arena,
		Now:     func() time.Time { return now },
	})
	st, _ := svc.Refresh(context.Background())
	if st.Error != "" {
		t.Fatalf("refresh status = %+v", st)
	}
	stored, err := svc.deps.Cache.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	entries := stored.Entries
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
	cache.seed(valueobject.SourceSnapshot{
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
		Thresholds: arenaThresholds(),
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

func TestPageMineOrdering(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithSpecs(t, "prov_b",
			effortModelSpec{id: "m/one", efforts: []enum.Effort{enum.EffortHigh, enum.EffortLow}}),
		providerWithSpecs(t, "prov_a",
			effortModelSpec{id: "m/two"}, effortModelSpec{id: "m/one"}),
	}}
	svc := New(Deps{Cache: &fakeCache{}, Providers: providers})

	page, err := svc.Page(context.Background(), Query{Tab: "mine", Limit: 200})
	if err != nil {
		t.Fatalf("Page: %v", err)
	}
	if page.Tab != "mine" {
		t.Fatalf("tab = %q", page.Tab)
	}
	if page.Total != 5 || len(page.Models) != 5 {
		t.Fatalf("total = %d rows = %d, want 5", page.Total, len(page.Models))
	}
	want := []struct{ provider, model, effort string }{
		{"prov_a", "m/one", ""},
		{"prov_a", "m/two", ""},
		{"prov_b", "m/one", ""},
		{"prov_b", "m/one", "high"},
		{"prov_b", "m/one", "low"},
	}
	for i, w := range want {
		m := page.Models[i]
		gotEffort := ""
		if m.Effort != "" {
			gotEffort = m.Effort.String()
		}
		if m.ProviderID != w.provider || m.ModelID != w.model || gotEffort != w.effort {
			t.Fatalf("row %d = %s/%s/%q, want %s/%s/%q", i, m.ProviderID, m.ModelID, gotEffort, w.provider, w.model, w.effort)
		}
	}
	if page.Counts.Mine != 5 || page.Counts.Arena != 0 {
		t.Fatalf("counts = %+v", page.Counts)
	}
}

// The mine tab's only order: highest Arena rating first, unrated rows
// last; ties and the unrated tail read by provider, then model.
func TestSnapshotOrdersModelsByRating(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	rated := func(modelID string, score float64) valueobject.BenchmarkEntry {
		return valueobject.BenchmarkEntry{
			Source: valueobject.SourceArena, ModelDisplay: modelID,
			Key: valueobject.NameKey(modelID), Score: score,
		}
	}
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			rated("vendor/rated-b", 1500),
			rated("vendor/rated-a", 1300),
			rated("vendor/rated-c", 1300),
		},
		FetchedAt: now,
	})
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "vendor/rated-a", "vendor/unrated-a"),
		providerWithModels(t, "prov_b", "vendor/rated-b", "vendor/rated-c"),
	}}
	svc := New(Deps{Cache: cache, Providers: providers,
		Settings: Settings{Thresholds: arenaThresholds()},
		Now:      func() time.Time { return now }})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	want := []struct{ provider, model string }{
		{"prov_b", "vendor/rated-b"}, // 1500 leads
		{"prov_a", "vendor/rated-a"}, // the 1300 tie breaks by provider
		{"prov_b", "vendor/rated-c"},
		{"prov_a", "vendor/unrated-a"}, // unrated rows last
	}
	if len(snap.Models) != len(want) {
		t.Fatalf("models = %+v", snap.Models)
	}
	for i, w := range want {
		m := snap.Models[i]
		if m.ProviderID != w.provider || m.ModelID != w.model {
			t.Fatalf("row %d = %s/%s, want %s/%s", i, m.ProviderID, m.ModelID, w.provider, w.model)
		}
	}

	// Paging slices the same order: offset 1, limit 2 lands on the two
	// 1300 rows, prov_a's first.
	page, err := svc.Page(context.Background(), Query{Tab: "mine", Offset: 1, Limit: 2})
	if err != nil {
		t.Fatalf("Page: %v", err)
	}
	if page.Total != 4 || len(page.Models) != 2 {
		t.Fatalf("page = total %d rows %d", page.Total, len(page.Models))
	}
	if page.Models[0].ProviderID != "prov_a" || page.Models[0].ModelID != "vendor/rated-a" ||
		page.Models[1].ProviderID != "prov_b" || page.Models[1].ModelID != "vendor/rated-c" {
		t.Fatalf("page rows = %+v", page.Models)
	}
}

func TestPageMineQueryMappedAndCounts(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			arenaBench("Claude Sonnet 4.5", "4 5 claude sonnet", 1500),
			arenaBench("Llama 3.3 70B", "3 3 70b llama", 1300),
		},
		FetchedAt: now,
	})
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a",
			"anthropic/claude-sonnet-4.5", "meta/llama-3.3-70b", "other/unknown"),
	}}
	svc := New(Deps{Cache: cache, Providers: providers,
		Settings: Settings{Thresholds: arenaThresholds()},
		Now:      func() time.Time { return now }})

	page, err := svc.Page(context.Background(), Query{Tab: "mine", Limit: 200})
	if err != nil {
		t.Fatalf("Page: %v", err)
	}
	// sonnet and llama match an arena row; unknown does not.
	if page.Counts != (Counts{Mine: 3, Mapped: 2, Unmapped: 1, Arena: 2}) {
		t.Fatalf("counts = %+v", page.Counts)
	}
	if page.Total != 3 {
		t.Fatalf("total = %d", page.Total)
	}

	mapped, err := svc.Page(context.Background(), Query{Tab: "mine", Mapped: "mapped", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if mapped.Total != 2 || len(mapped.Models) != 2 {
		t.Fatalf("mapped page = total %d rows %d", mapped.Total, len(mapped.Models))
	}
	for _, m := range mapped.Models {
		if m.Arena == nil {
			t.Fatalf("mapped row %s has no arena match", m.ModelID)
		}
	}
	// Counts ignore the mapped filter.
	if mapped.Counts != page.Counts {
		t.Fatalf("mapped counts = %+v, want %+v", mapped.Counts, page.Counts)
	}

	unmapped, err := svc.Page(context.Background(), Query{Tab: "mine", Mapped: "unmapped", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if unmapped.Total != 1 || unmapped.Models[0].ModelID != "other/unknown" {
		t.Fatalf("unmapped page = %+v", unmapped.Models)
	}

	// q matches modelId and providerName case-insensitively.
	byProv, err := svc.Page(context.Background(), Query{Tab: "mine", Q: "PROV_A", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if byProv.Total != 3 {
		t.Fatalf("provider q total = %d", byProv.Total)
	}
	byModel, err := svc.Page(context.Background(), Query{Tab: "mine", Q: "SONNET", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if byModel.Total != 1 || byModel.Models[0].ModelID != "anthropic/claude-sonnet-4.5" {
		t.Fatalf("model q page = %+v", byModel.Models)
	}
	// q does not move the counts either.
	if byModel.Counts != page.Counts {
		t.Fatalf("q counts = %+v, want %+v", byModel.Counts, page.Counts)
	}
}

// providerNamed is providerWithModels with an explicit display name —
// the mine search matches providerName, so the tests need real names.
func providerNamed(t *testing.T, id, name string, models ...string) aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider(id, name, "https://example.com", enum.StyleCompletion)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	entries := make([]entity.Model, 0, len(models))
	for _, m := range models {
		model, err := entity.NewModel(m)
		if err != nil {
			t.Fatalf("NewModel: %v", err)
		}
		entries = append(entries, model)
	}
	p.SetModels(entries)
	return p
}

// TestPageMineQueryWords is the mine tab's word rule: q splits on
// whitespace and every word must appear in the lower-cased model name,
// model id, or provider name — any of the three, in any order.
func TestPageMineQueryWords(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{FetchedAt: now})
	providers := fakeProviders{list: []aggregate.Provider{
		providerNamed(t, "growth00", "Growth Provider 00", "growth-model-00042", "growth-model-00043"),
		providerNamed(t, "growth01", "Growth Provider 01", "growth-model-00042", "growth-model-00099"),
	}}
	svc := New(Deps{Cache: cache, Providers: providers,
		Settings: Settings{Thresholds: arenaThresholds()},
		Now:      func() time.Time { return now }})

	page := func(q string) Page {
		p, err := svc.Page(context.Background(), Query{Tab: "mine", Q: q, Limit: 200})
		if err != nil {
			t.Fatalf("Page q=%q: %v", q, err)
		}
		return p
	}
	ids := func(p Page) []string {
		out := make([]string, 0, len(p.Models))
		for _, m := range p.Models {
			out = append(out, m.ProviderID+"/"+m.ModelID)
		}
		return out
	}

	// G1: one word in the provider name, one in the model id.
	if got := ids(page("growth 00042")); !reflect.DeepEqual(got, []string{"growth00/growth-model-00042", "growth01/growth-model-00042"}) {
		t.Fatalf("G1 growth 00042 = %v", got)
	}
	// G2: word order does not matter.
	if got := ids(page("00042 growth")); !reflect.DeepEqual(got, []string{"growth00/growth-model-00042", "growth01/growth-model-00042"}) {
		t.Fatalf("G2 00042 growth = %v", got)
	}
	// G3: a word nothing contains fails the row.
	if got := page("growth zzz").Total; got != 0 {
		t.Fatalf("G3 growth zzz total = %d", got)
	}
	// G4: empty and whitespace-only match every row.
	for _, q := range []string{"", "   "} {
		if got := page(q).Total; got != 4 {
			t.Fatalf("G4 q=%q total = %d", q, got)
		}
	}
	// G5: case and repeated whitespace fold away.
	if got := page("GROWTH   Model 00042").Total; got != 2 {
		t.Fatalf("G5 total = %d", got)
	}
	// G6: "provider 01" keeps provider 01's rows only — "provider" is in
	// both names but "01" is not in provider 00's, and no model id has it.
	if got := ids(page("provider 01")); !reflect.DeepEqual(got, []string{"growth01/growth-model-00042", "growth01/growth-model-00099"}) {
		t.Fatalf("G6 provider 01 = %v", got)
	}
}

func TestPageArenaOrderQueryAndPaging(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			arenaBench("Zeta Model", "zeta", 1400),
			arenaBench("Alpha Model", "alpha", 1500),
			{Source: valueobject.SourceArena, ModelDisplay: "Beta Entry", Key: "shared key", Score: 1200},
		},
		FetchedAt: now,
	})
	svc := New(Deps{Cache: cache, Now: func() time.Time { return now }})

	page, err := svc.Page(context.Background(), Query{Tab: "arena", Limit: 200})
	if err != nil {
		t.Fatalf("Page: %v", err)
	}
	if page.Tab != "arena" || page.Total != 3 || len(page.Arena) != 3 {
		t.Fatalf("arena page = tab %q total %d rows %d", page.Tab, page.Total, len(page.Arena))
	}
	// Cache order is the contract — the seed order must survive.
	for i, want := range []string{"zeta", "alpha", "shared key"} {
		if page.Arena[i].Key != want {
			t.Fatalf("arena row %d key = %q, want %q", i, page.Arena[i].Key, want)
		}
	}
	if len(page.Models) != 0 {
		t.Fatalf("models on arena tab = %d", len(page.Models))
	}
	if page.Counts.Arena != 3 || page.Counts.Mine != 0 {
		t.Fatalf("counts = %+v", page.Counts)
	}

	// q matches modelDisplay and key, case-insensitive.
	byDisplay, err := svc.Page(context.Background(), Query{Tab: "arena", Q: "alpha MODEL", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if byDisplay.Total != 1 || byDisplay.Arena[0].ModelDisplay != "Alpha Model" {
		t.Fatalf("display q = %+v", byDisplay.Arena)
	}
	byKey, err := svc.Page(context.Background(), Query{Tab: "arena", Q: "SHARED", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if byKey.Total != 1 || byKey.Arena[0].Key != "shared key" {
		t.Fatalf("key q = %+v", byKey.Arena)
	}

	// Paging: a window slices the filtered rows; an offset past the end
	// answers an empty page, never an error.
	window, err := svc.Page(context.Background(), Query{Tab: "arena", Offset: 1, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if window.Total != 3 || len(window.Arena) != 1 || window.Arena[0].Key != "alpha" {
		t.Fatalf("window = total %d rows %+v", window.Total, window.Arena)
	}
	past, err := svc.Page(context.Background(), Query{Tab: "arena", Offset: 9, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if past.Total != 3 || len(past.Arena) != 0 {
		t.Fatalf("past-end page = total %d rows %d", past.Total, len(past.Arena))
	}
}

func TestPageArenaSortRating(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	entries := make([]valueobject.BenchmarkEntry, 0, 105)
	for i := range 104 {
		key := fmt.Sprintf("k%03d", i)
		entries = append(entries, arenaBench("Model "+key, key, 1000))
	}
	// The top score sits beyond the first 100-row page in cache order.
	entries = append(entries, arenaBench("Top Model", "ktop", 2000))
	cache.seed(valueobject.SourceSnapshot{Entries: entries, FetchedAt: now})
	svc := New(Deps{Cache: cache, Now: func() time.Time { return now }})

	def, err := svc.Page(context.Background(), Query{Tab: "arena", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if def.Arena[0].Key != "k000" || def.Arena[99].Key != "k099" || def.Total != 105 {
		t.Fatalf("default page = first %q last %q total %d", def.Arena[0].Key, def.Arena[99].Key, def.Total)
	}

	p1, err := svc.Page(context.Background(), Query{Tab: "arena", Sort: "rating", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if p1.Total != 105 || len(p1.Arena) != 100 {
		t.Fatalf("sorted page1 = total %d rows %d", p1.Total, len(p1.Arena))
	}
	if p1.Arena[0].Key != "ktop" || p1.Arena[0].Score != 2000 {
		t.Fatalf("sorted page1 head = %+v, want the beyond-page-1 top score", p1.Arena[0])
	}
	for i := 1; i < len(p1.Arena); i++ {
		if p1.Arena[i].Score > p1.Arena[i-1].Score {
			t.Fatalf("sorted page1 not monotonic at %d: %v > %v", i, p1.Arena[i].Score, p1.Arena[i-1].Score)
		}
	}
	p2, err := svc.Page(context.Background(), Query{Tab: "arena", Sort: "rating", Offset: 100, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Arena) != 5 || p2.Arena[0].Key != "k099" || p2.Arena[4].Key != "k103" {
		t.Fatalf("sorted page2 = %+v, want the tied tail in cache order", p2.Arena)
	}
	// Ties keep cache order across the page boundary: the full sorted
	// order is ktop then k000..k103.
	want := []string{"ktop"}
	for i := range 104 {
		want = append(want, fmt.Sprintf("k%03d", i))
	}
	got := make([]string, 0, 105)
	for _, e := range append(append([]valueobject.BenchmarkEntry{}, p1.Arena...), p2.Arena...) {
		got = append(got, e.Key)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sorted order = %v, want %v", got, want)
	}
	// The cache snapshot itself is untouched.
	if cache.snap.Entries[0].Key != "k000" || cache.snap.Entries[104].Key != "ktop" {
		t.Fatalf("cache order mutated: %q .. %q", cache.snap.Entries[0].Key, cache.snap.Entries[104].Key)
	}

	// q narrows first, then the same rating order applies to the rest.
	q, err := svc.Page(context.Background(), Query{Tab: "arena", Sort: "rating", Q: "k1", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	// "k1" matches k100..k103 only — all tied at 1000, so cache order holds.
	if q.Total != 4 || q.Arena[0].Key != "k100" || q.Arena[3].Key != "k103" {
		t.Fatalf("q+sort page = total %d rows %d", q.Total, len(q.Arena))
	}

	// "cache" and the zero value both mean the snapshot order.
	for _, sort := range []string{"", "cache"} {
		c, err := svc.Page(context.Background(), Query{Tab: "arena", Sort: sort, Limit: 3})
		if err != nil {
			t.Fatal(err)
		}
		if c.Arena[0].Key != "k000" || c.Arena[2].Key != "k002" {
			t.Fatalf("sort %q page head = %q %q %q, want cache order", sort, c.Arena[0].Key, c.Arena[1].Key, c.Arena[2].Key)
		}
	}
}

func TestPageArenaSortRatingAsc(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	entries := make([]valueobject.BenchmarkEntry, 0, 105)
	// Scores fall with the key order, so cache order is the exact reverse
	// of ascending score order — a missing sort cannot pass for one.
	for i := range 104 {
		key := fmt.Sprintf("k%03d", i)
		entries = append(entries, arenaBench("Model "+key, key, float64(2000-i)))
	}
	// The lowest score sits at the cache tail — ascending order leads
	// with it, descending order would bury it last-but-one.
	entries = append(entries, arenaBench("Bottom Model", "kbot", 1500))
	cache.seed(valueobject.SourceSnapshot{Entries: entries, FetchedAt: now})
	svc := New(Deps{Cache: cache, Now: func() time.Time { return now }})

	p1, err := svc.Page(context.Background(), Query{Tab: "arena", Sort: "rating-asc", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if p1.Total != 105 || len(p1.Arena) != 100 {
		t.Fatalf("asc page1 = total %d rows %d", p1.Total, len(p1.Arena))
	}
	if p1.Arena[0].Key != "kbot" || p1.Arena[0].Score != 1500 {
		t.Fatalf("asc page1 head = %+v, want the lowest score first", p1.Arena[0])
	}
	for i := 1; i < len(p1.Arena); i++ {
		if p1.Arena[i].Score < p1.Arena[i-1].Score {
			t.Fatalf("asc page1 not monotonic at %d: %v < %v", i, p1.Arena[i].Score, p1.Arena[i-1].Score)
		}
	}
	p2, err := svc.Page(context.Background(), Query{Tab: "arena", Sort: "rating-asc", Offset: 100, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Arena) != 5 || p2.Arena[0].Key != "k004" || p2.Arena[4].Key != "k000" {
		t.Fatalf("asc page2 = %+v, want the high-score tail in ascending order", p2.Arena)
	}
	// The full ascending order is kbot then k103 down to k000 — every
	// score distinct here, so any stable-sort mistake shows.
	want := []string{"kbot"}
	for i := 103; i >= 0; i-- {
		want = append(want, fmt.Sprintf("k%03d", i))
	}
	got := make([]string, 0, 105)
	for _, e := range append(append([]valueobject.BenchmarkEntry{}, p1.Arena...), p2.Arena...) {
		got = append(got, e.Key)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("asc order = %v, want %v", got, want)
	}
	// The cache snapshot itself is untouched.
	if cache.snap.Entries[0].Key != "k000" || cache.snap.Entries[104].Key != "kbot" {
		t.Fatalf("cache order mutated: %q .. %q", cache.snap.Entries[0].Key, cache.snap.Entries[104].Key)
	}

	// q narrows first, then the same ascending order applies to the rest:
	// k100..k103 hold scores 1900, 1899, 1898, 1897 — reversed by asc.
	q, err := svc.Page(context.Background(), Query{Tab: "arena", Sort: "rating-asc", Q: "k1", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if q.Total != 4 || q.Arena[0].Key != "k103" || q.Arena[3].Key != "k100" {
		t.Fatalf("q+asc page = total %d rows %d", q.Total, len(q.Arena))
	}
}

func TestPageMineTierFilter(t *testing.T) {
	now := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	cache := &fakeCache{}
	cache.seed(valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			arenaBench("Frontier X", "frontier x", 1500),
			arenaBench("Mid Y", "mid y", 1300),
			arenaBench("Small Z", "small z", 1100),
		},
		FetchedAt: now,
	})
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a",
			"vendor/frontier-x", "vendor/lone-w", "vendor/mid-y", "vendor/override-v", "vendor/small-z"),
	}}
	settings := Settings{
		Thresholds: arenaThresholds(),
		Overrides:  map[string]valueobject.Tier{"prov_a:vendor/override-v": valueobject.TierMid},
	}
	svc := New(Deps{Cache: cache, Providers: providers, Settings: settings,
		Now: func() time.Time { return now }})

	base, err := svc.Page(context.Background(), Query{Tab: "mine", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	// frontier-x/mid-y/small-z classify from their match; lone-w is
	// unmatched-unknown; override-v is an owner-pinned mid with no match.
	wantCounts := Counts{Mine: 5, Mapped: 3, Unmapped: 2, Arena: 3}
	if base.Counts != wantCounts || base.Total != 5 {
		t.Fatalf("base = counts %+v total %d", base.Counts, base.Total)
	}
	// Rated rows lead by score (1500, 1300, 1100); the unrated lone-w
	// and override-v tail reads by model id.
	wantOrder := []string{"vendor/frontier-x", "vendor/mid-y", "vendor/small-z", "vendor/lone-w", "vendor/override-v"}
	for i, m := range base.Models {
		if m.ModelID != wantOrder[i] {
			t.Fatalf("row %d = %s, want %s", i, m.ModelID, wantOrder[i])
		}
	}

	keys := func(p Page) []string {
		out := make([]string, 0, len(p.Models))
		for _, m := range p.Models {
			out = append(out, m.ModelID)
		}
		return out
	}
	for name, tc := range map[string]struct {
		tiers []valueobject.Tier
		want  []string
	}{
		"frontier":          {[]valueobject.Tier{valueobject.TierFrontier}, []string{"vendor/frontier-x"}},
		"mid both kinds":    {[]valueobject.Tier{valueobject.TierMid}, []string{"vendor/mid-y", "vendor/override-v"}},
		"unknown":           {[]valueobject.Tier{valueobject.TierUnknown}, []string{"vendor/lone-w"}},
		"or mid+unknown":    {[]valueobject.Tier{valueobject.TierMid, valueobject.TierUnknown}, []string{"vendor/mid-y", "vendor/lone-w", "vendor/override-v"}},
		"or frontier+small": {[]valueobject.Tier{valueobject.TierFrontier, valueobject.TierSmall}, []string{"vendor/frontier-x", "vendor/small-z"}},
	} {
		p, err := svc.Page(context.Background(), Query{Tab: "mine", Tiers: tc.tiers, Limit: 200})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p.Total != len(tc.want) || !reflect.DeepEqual(keys(p), tc.want) {
			t.Fatalf("%s = total %d rows %v, want %v", name, p.Total, keys(p), tc.want)
		}
		// Tier narrows Total only; the header counts are untouched.
		if p.Counts != wantCounts {
			t.Fatalf("%s counts = %+v, want %+v", name, p.Counts, wantCounts)
		}
	}

	// tier ANDs with q: "lone" selects the unknown row, so a mid filter
	// empties the page while an unknown filter keeps it.
	empty, err := svc.Page(context.Background(), Query{Tab: "mine", Q: "lone", Tiers: []valueobject.Tier{valueobject.TierMid}, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if empty.Total != 0 || len(empty.Models) != 0 {
		t.Fatalf("q+tier = total %d rows %v, want empty", empty.Total, keys(empty))
	}
	kept, err := svc.Page(context.Background(), Query{Tab: "mine", Q: "lone", Tiers: []valueobject.Tier{valueobject.TierUnknown}, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if kept.Total != 1 || kept.Models[0].ModelID != "vendor/lone-w" {
		t.Fatalf("q+tier kept = %+v", keys(kept))
	}

	// tier ANDs with mapped: mid splits into the matched row and the
	// override's unmapped one.
	mappedOnly, err := svc.Page(context.Background(), Query{Tab: "mine", Mapped: "mapped", Tiers: []valueobject.Tier{valueobject.TierMid}, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if mappedOnly.Total != 1 || mappedOnly.Models[0].ModelID != "vendor/mid-y" {
		t.Fatalf("mapped+tier = %+v", keys(mappedOnly))
	}
	unmappedOnly, err := svc.Page(context.Background(), Query{Tab: "mine", Mapped: "unmapped", Tiers: []valueobject.Tier{valueobject.TierMid}, Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	if unmappedOnly.Total != 1 || unmappedOnly.Models[0].ModelID != "vendor/override-v" {
		t.Fatalf("unmapped+tier = %+v", keys(unmappedOnly))
	}
}

// aggregatorProvider is providerWithSpecs with the OmniRoute aggregator
// declared — the variant grouping only runs for aggregator providers.
func aggregatorProvider(t *testing.T, id string, specs ...effortModelSpec) aggregate.Provider {
	t.Helper()
	p := providerWithSpecs(t, id, specs...)
	if err := p.SetAggregator(enum.AggregatorOmniRoute); err != nil {
		t.Fatalf("SetAggregator: %v", err)
	}
	return p
}

// providerRows is the snapshot's model rows for one provider id.
func providerRows(snap Snapshot, providerID string) []ModelBenchmark {
	var out []ModelBenchmark
	for _, m := range snap.Models {
		if m.ProviderID == providerID {
			out = append(out, m)
		}
	}
	return out
}

// L1: route and effort/fast variants of one aggregator model collapse
// into a single ModelID whose effort rows are the union of the members'
// declared efforts — the fast marker never becomes an effort row.
func TestSnapshotAggregatorVariantsCollapse(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		aggregatorProvider(t, "omni",
			effortModelSpec{id: "cu/claude-opus-5-5-high", efforts: []enum.Effort{enum.EffortLow}},
			effortModelSpec{id: "cu/claude-opus-5-5-high-fast", efforts: []enum.Effort{enum.EffortHigh}},
			effortModelSpec{id: "cursor/claude-opus-5-5-low", efforts: []enum.Effort{enum.EffortLow}},
		),
	}}
	svc := New(Deps{Cache: &fakeCache{}, Providers: providers})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	rows := providerRows(snap, "omni")
	if len(rows) != 3 {
		t.Fatalf("rows = %+v, want default+low+high for one collapsed model", rows)
	}
	want := []enum.Effort{"", enum.EffortLow, enum.EffortHigh}
	for i, m := range rows {
		if m.ModelID != "claude-opus-5-5" {
			t.Fatalf("row %d ModelID = %q, want the canonical claude-opus-5-5", i, m.ModelID)
		}
		if m.Effort != want[i] {
			t.Fatalf("row %d effort = %q, want %q", i, m.Effort, want[i])
		}
	}
}

// L2: the same variant-looking ids on a non-aggregator provider are
// ordinary slugs — every id stays its own row.
func TestSnapshotVariantIdsUngroupedWithoutAggregator(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithSpecs(t, "or",
			effortModelSpec{id: "cu/claude-opus-5-5-high"},
			effortModelSpec{id: "cu/claude-opus-5-5-high-fast"},
			effortModelSpec{id: "cursor/claude-opus-5-5-low"},
		),
	}}
	svc := New(Deps{Cache: &fakeCache{}, Providers: providers})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	rows := providerRows(snap, "or")
	wantIDs := map[string]bool{
		"cu/claude-opus-5-5-high":      false,
		"cu/claude-opus-5-5-high-fast": false,
		"cursor/claude-opus-5-5-low":   false,
	}
	for _, m := range rows {
		if m.Effort != "" {
			t.Fatalf("non-aggregator row effort = %q, want only default rows", m.Effort)
		}
		if _, ok := wantIDs[m.ModelID]; !ok {
			t.Fatalf("unexpected ModelID %q", m.ModelID)
		}
		wantIDs[m.ModelID] = true
	}
	for id, seen := range wantIDs {
		if !seen {
			t.Fatalf("missing row for %q", id)
		}
	}
}

// L3: an id the variant grammar cannot parse stays its own row even on
// an aggregator provider, beside the collapsed group.
func TestSnapshotAggregatorUnparsedIdStaysOwnRow(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		aggregatorProvider(t, "omni",
			effortModelSpec{id: "cu/claude-opus-5-5-max-low"},
			effortModelSpec{id: "cu/claude-opus-5-5-high", efforts: []enum.Effort{enum.EffortHigh}},
		),
	}}
	svc := New(Deps{Cache: &fakeCache{}, Providers: providers})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	rows := providerRows(snap, "omni")
	if len(rows) != 3 {
		t.Fatalf("rows = %+v, want group default+high plus the unparsed id", rows)
	}
	var group, unparsed int
	for _, m := range rows {
		switch m.ModelID {
		case "claude-opus-5-5":
			group++
		case "cu/claude-opus-5-5-max-low":
			unparsed++
		default:
			t.Fatalf("unexpected ModelID %q", m.ModelID)
		}
	}
	if group != 2 || unparsed != 1 {
		t.Fatalf("group rows = %d, unparsed rows = %d, want 2 and 1", group, unparsed)
	}
}

// L4: a plain id that parses to the same canonical merges with the
// routed variants — "claude-opus-5-5" and "cu/claude-opus-5-5-high" are
// one group.
func TestSnapshotAggregatorPlainIdJoinsGroup(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		aggregatorProvider(t, "omni",
			effortModelSpec{id: "claude-opus-5-5"},
			effortModelSpec{id: "cu/claude-opus-5-5-high", efforts: []enum.Effort{enum.EffortHigh}},
		),
	}}
	svc := New(Deps{Cache: &fakeCache{}, Providers: providers})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	rows := providerRows(snap, "omni")
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want one group with default+high", rows)
	}
	for _, m := range rows {
		if m.ModelID != "claude-opus-5-5" {
			t.Fatalf("ModelID = %q, want claude-opus-5-5", m.ModelID)
		}
	}
	if rows[0].Effort != "" || rows[1].Effort != enum.EffortHigh {
		t.Fatalf("efforts = %q, %q, want default then high", rows[0].Effort, rows[1].Effort)
	}
}

// L5: the group's display name is the first member's name in catalog
// order, not a later variant's.
func TestSnapshotAggregatorGroupNameIsFirstMember(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		aggregatorProvider(t, "omni",
			effortModelSpec{id: "cu/claude-opus-5-5-high", name: "Claude Opus 5.5 (High)", efforts: []enum.Effort{enum.EffortHigh}},
			effortModelSpec{id: "cursor/claude-opus-5-5-low", name: "Claude Opus 5.5 (Low)", efforts: []enum.Effort{enum.EffortLow}},
		),
	}}
	svc := New(Deps{Cache: &fakeCache{}, Providers: providers})

	snap, err := svc.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	rows := providerRows(snap, "omni")
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	for _, m := range rows {
		if m.ModelName != "Claude Opus 5.5 (High)" {
			t.Fatalf("ModelName = %q, want the first member's name", m.ModelName)
		}
	}
}
