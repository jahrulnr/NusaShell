// Package leaderboard owns the benchmark data layer: the scheduled fetch
// of the SWE-bench and LMArena leaderboards into a local cache, the owner
// overrides and thresholds passed in from config, and the tier decision
// every consumer — the leaderboard page and the reviewer brief — reads.
// It coordinates; the matching rule lives in the domain, the wire shapes
// in the service adapters, and the cache file in the repository.
package leaderboard

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	// refreshInterval is the daily cadence Run keeps.
	refreshInterval = 24 * time.Hour
	// maxCacheAge is how old the oldest source snapshot may be before Run
	// refreshes at start.
	maxCacheAge = 24 * time.Hour
	// sourceFetchTimeout bounds one source's fetch leg: the worst case is
	// every page of a source paying getWithRetry's attempts and backoff,
	// so without it one stalled upstream holds the whole flight open.
	sourceFetchTimeout = 5 * time.Minute
)

// sources is the fixed fetch order — also the display order of SourceView.
var sources = []valueobject.BenchmarkSource{valueobject.SourceSwebench, valueobject.SourceArena}

// ProviderModels is the read port the service needs: every configured
// provider with its model catalog. drepo.Provider satisfies it.
type ProviderModels interface {
	List(ctx context.Context) ([]aggregate.Provider, error)
}

// Settings carries the owner-configured thresholds, overrides, and
// aliases into the use case as values; config parsing stays in
// infrastructure/config.
type Settings struct {
	Thresholds map[valueobject.BenchmarkSource]valueobject.Thresholds
	Overrides  map[string]valueobject.Tier
	// Aliases pins a provider row's Arena match to an exact upstream
	// display name, keyed "<providerId>:<modelId>:<wireEffort>" where
	// wireEffort is "default" for the effort-unset row.
	Aliases map[string]string
}

// Deps are the use case's outside capabilities.
type Deps struct {
	Cache     drepo.Leaderboard
	Fetchers  map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher
	Providers ProviderModels
	Settings  Settings
	// Now is the cache clock; nil uses time.Now.
	Now func() time.Time
	// Lifetime bounds the background fetch work so a closed request does
	// not kill it; nil uses context.Background().
	Lifetime context.Context
}

// SourceRefresh is one source's outcome inside a RefreshStatus.
type SourceRefresh struct {
	Source  valueobject.BenchmarkSource
	Error   string // empty = the fetch and save succeeded
	Entries int    // rows stored after dedupe; meaningless on Error
}

// RefreshStatus reports what one refresh did, one entry per source.
type RefreshStatus struct {
	Results []SourceRefresh
}

// SourceView is one source's cache status for the leaderboard page.
type SourceView struct {
	ID           valueobject.BenchmarkSource
	Name         string
	SourceURL    string
	FetchedAt    time.Time
	UpstreamDate string
	LastError    string
	LastErrorAt  time.Time
}

// ModelBenchmark is one configured model row's leaderboard entry: a
// model at one effort ("" = the default row), its verdict, and the
// entry each source matched it with — nil where unmatched or ambiguous.
type ModelBenchmark struct {
	ProviderID   string
	ProviderName string
	ModelID      string
	ModelName    string
	Effort       enum.Effort
	Key          string
	Verdict      valueobject.Verdict
	Swebench     *valueobject.BenchmarkEntry
	Arena        *valueobject.BenchmarkEntry
}

// Snapshot is the leaderboard read model: per-source cache status, the
// deduplicated rows of each source, and every configured model's verdict.
type Snapshot struct {
	Sources  []SourceView
	Swebench []valueobject.BenchmarkEntry
	Arena    []valueobject.BenchmarkEntry
	Models   []ModelBenchmark
}

type refreshFlight struct {
	done   chan struct{}
	status RefreshStatus
}

// Service is the leaderboard use case.
type Service struct {
	deps Deps
	now  func() time.Time

	mu     sync.Mutex
	flight *refreshFlight
}

func New(deps Deps) *Service {
	if deps.Lifetime == nil {
		deps.Lifetime = context.Background()
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Service{deps: deps, now: now}
}

// Verdict decides one model row's tier from the cache alone — no
// network. providerID and modelID name the configured model, effort its
// row ("" = default); the override lookup key is
// "<providerId>:<modelId>" and stays effort-independent.
func (s *Service) Verdict(ctx context.Context, providerID, modelID string, effort enum.Effort) (valueobject.Verdict, error) {
	cache, err := s.deps.Cache.Load(ctx)
	if err != nil {
		return valueobject.Verdict{}, err
	}
	return s.decide(cache, providerID, modelID, effort), nil
}

// decide is the shared path Verdict and Snapshot both take: cache plus
// settings in, the domain's Decide out.
func (s *Service) decide(cache drepo.BenchmarkCache, providerID, modelID string, effort enum.Effort) valueobject.Verdict {
	return valueobject.Decide(s.tierInput(cache, providerID, modelID, effort))
}

// tierInput assembles everything Decide reads for one provider row —
// key, effort, override, alias pin, and both sources' cache inputs.
func (s *Service) tierInput(cache drepo.BenchmarkCache, providerID, modelID string, effort enum.Effort) valueobject.TierInput {
	in := valueobject.TierInput{Key: valueobject.NameKey(modelID), Effort: effort}
	if tier, ok := s.deps.Settings.Overrides[providerID+":"+modelID]; ok {
		t := tier
		in.Override = &t
	}
	wireEffort := "default"
	if effort != "" {
		wireEffort = effort.String()
	}
	if alias, ok := s.deps.Settings.Aliases[providerID+":"+modelID+":"+wireEffort]; ok {
		a := alias
		in.ArenaAlias = &a
	}
	in.Swebench = s.sourceInput(cache, valueobject.SourceSwebench)
	in.Arena = s.sourceInput(cache, valueobject.SourceArena)
	return in
}

func (s *Service) sourceInput(cache drepo.BenchmarkCache, source valueobject.BenchmarkSource) valueobject.SourceInput {
	snap := cache[source]
	return valueobject.SourceInput{
		Source:     source,
		Entries:    snap.Entries,
		FetchedAt:  snap.FetchedAt,
		Thresholds: s.deps.Settings.Thresholds[source],
	}
}

// Snapshot reads the cache and the configured providers — no network.
func (s *Service) Snapshot(ctx context.Context) (Snapshot, error) {
	cache, err := s.deps.Cache.Load(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	out := Snapshot{
		Sources:  make([]SourceView, 0, len(sources)),
		Swebench: cache[valueobject.SourceSwebench].Entries,
		Arena:    cache[valueobject.SourceArena].Entries,
		Models:   []ModelBenchmark{},
	}
	if out.Swebench == nil {
		out.Swebench = []valueobject.BenchmarkEntry{}
	}
	if out.Arena == nil {
		out.Arena = []valueobject.BenchmarkEntry{}
	}
	for _, source := range sources {
		snap := cache[source]
		out.Sources = append(out.Sources, SourceView{
			ID:           source,
			Name:         source.Name(),
			SourceURL:    source.URL(),
			FetchedAt:    snap.FetchedAt,
			UpstreamDate: snap.UpstreamDate,
			LastError:    snap.LastError,
			LastErrorAt:  snap.LastErrorAt,
		})
	}
	if s.deps.Providers == nil {
		return out, nil
	}
	providers, err := s.deps.Providers.List(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	for _, prov := range providers {
		for _, m := range prov.Models() {
			modelID := m.ID()
			key := valueobject.NameKey(modelID)
			for _, effort := range effortRows(m) {
				in := s.tierInput(cache, prov.ID(), modelID, effort)
				mb := ModelBenchmark{
					ProviderID:   prov.ID(),
					ProviderName: prov.Name(),
					ModelID:      modelID,
					ModelName:    m.Name(),
					Effort:       effort,
					Key:          key,
					Verdict:      valueobject.Decide(in),
				}
				mb.Swebench = matchedEntry(valueobject.MatchEntries(in.Swebench.Entries, key, "", valueobject.SourceSwebench))
				mb.Arena = matchedEntry(valueobject.ArenaMatches(in))
				out.Models = append(out.Models, mb)
			}
		}
	}
	sort.SliceStable(out.Models, func(i, j int) bool {
		a, b := out.Models[i], out.Models[j]
		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		return a.ModelID < b.ModelID
	})
	return out, nil
}

// effortRows is one model's leaderboard row set: the default row first,
// then one row per catalog-declared effort in catalog order. "default"
// and the zero value are the default row itself, never a second row.
func effortRows(m entity.Model) []enum.Effort {
	rows := []enum.Effort{""}
	for _, e := range m.SupportedEfforts() {
		if e == "" || e == enum.EffortDefault {
			continue
		}
		rows = append(rows, e)
	}
	return rows
}

// matchedEntry returns the single entry a row hits — nil when nothing
// matched and nil when the match is ambiguous, since neither names one
// row the page could show as "the" match. The caller picks the match set
// (MatchEntries for the model-level SWE card, ArenaMatches — the same
// step Decide runs — for the effort row's Arena card).
func matchedEntry(matches []valueobject.BenchmarkEntry) *valueobject.BenchmarkEntry {
	if len(matches) != 1 {
		return nil
	}
	e := matches[0]
	return &e
}

// Start begins a refresh on the Lifetime context unless one is running;
// it never blocks on the fetch. joined reports whether an in-flight
// refresh was reused.
func (s *Service) Start() bool {
	_, joined := s.start()
	return joined
}

// Refreshing reports whether a refresh is in flight.
func (s *Service) Refreshing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flight != nil
}

// Refresh starts or joins a refresh and waits for its result or ctx.
// A refresh already running is joined, never duplicated: the caller
// waits for its result and gets joined=true. The fetch work runs on the
// Lifetime context — a closed request must not kill it — while each
// source fails open on its own.
func (s *Service) Refresh(ctx context.Context) (RefreshStatus, bool) {
	f, joined := s.start()
	select {
	case <-f.done:
		return f.status, joined
	case <-ctx.Done():
		return RefreshStatus{}, joined
	}
}

// start returns the flight Refresh waits on: the running one, or a new
// one spawned on its own goroutine.
func (s *Service) start() (*refreshFlight, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.flight; f != nil {
		return f, true
	}
	f := &refreshFlight{done: make(chan struct{})}
	s.flight = f
	go s.runFlight(f)
	return f, false
}

func (s *Service) runFlight(f *refreshFlight) {
	status := s.refresh()
	s.mu.Lock()
	f.status = status
	s.flight = nil
	close(f.done)
	s.mu.Unlock()
}

func (s *Service) refresh() RefreshStatus {
	now := s.now()
	results := make([]SourceRefresh, len(sources))
	var wg sync.WaitGroup
	for i, source := range sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = s.refreshSource(source, now)
		}()
	}
	wg.Wait()
	return RefreshStatus{Results: results}
}

// refreshSource is one source's fail-open leg: a good fetch replaces the
// snapshot; a failed one keeps the previous entries and only records the
// error and its time.
func (s *Service) refreshSource(source valueobject.BenchmarkSource, now time.Time) SourceRefresh {
	res := SourceRefresh{Source: source}
	fetcher := s.deps.Fetchers[source]
	if fetcher == nil {
		res.Error = "no fetcher configured"
		return res
	}
	fetchCtx, cancel := context.WithTimeout(s.deps.Lifetime, sourceFetchTimeout)
	fetched, err := fetcher.Fetch(fetchCtx)
	cancel()
	if err != nil {
		res.Error = err.Error()
		if saveErr := s.failOpen(source, err, now); saveErr != nil {
			res.Error += "; cache save failed: " + saveErr.Error()
		}
		return res
	}
	snap := valueobject.SourceSnapshot{
		Entries:      valueobject.DedupeBenchmarkEntries(fetched.Entries),
		FetchedAt:    now,
		UpstreamDate: fetched.UpstreamDate,
	}
	if err := s.deps.Cache.Save(s.deps.Lifetime, source, snap); err != nil {
		res.Error = err.Error()
		return res
	}
	res.Entries = len(snap.Entries)
	return res
}

// failOpen preserves a source's previous entries and records the failed
// refresh's error and time.
func (s *Service) failOpen(source valueobject.BenchmarkSource, cause error, now time.Time) error {
	cache, err := s.deps.Cache.Load(s.deps.Lifetime)
	if err != nil {
		return err
	}
	snap := cache[source]
	snap.LastError = cause.Error()
	snap.LastErrorAt = now
	return s.deps.Cache.Save(s.deps.Lifetime, source, snap)
}

// Run is the daily scheduler: refresh at start when the cache is missing
// or its oldest source is over a day old, then every day until ctx is
// done.
func (s *Service) Run(ctx context.Context) {
	cache, err := s.deps.Cache.Load(ctx)
	stale := err != nil
	for _, source := range sources {
		fetched := cache[source].FetchedAt
		if !stale && (fetched.IsZero() || s.now().Sub(fetched) > maxCacheAge) {
			stale = true
		}
	}
	if stale {
		s.Refresh(ctx)
	}
	t := time.NewTicker(refreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Refresh(ctx)
		}
	}
}
