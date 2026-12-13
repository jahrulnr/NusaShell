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
)

// sources is the fixed fetch order — also the display order of SourceView.
var sources = []valueobject.BenchmarkSource{valueobject.SourceSwebench, valueobject.SourceArena}

// ProviderModels is the read port the service needs: every configured
// provider with its model catalog. drepo.Provider satisfies it.
type ProviderModels interface {
	List(ctx context.Context) ([]aggregate.Provider, error)
}

// Settings carries the owner-configured thresholds and overrides into the
// use case as values; config parsing stays in infrastructure/config.
type Settings struct {
	Thresholds map[valueobject.BenchmarkSource]valueobject.Thresholds
	Overrides  map[string]valueobject.Tier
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

// ModelBenchmark is one configured model's leaderboard row: its verdict
// plus the score each source matched it with, nil where unmatched.
type ModelBenchmark struct {
	ProviderID   string
	ProviderName string
	ModelID      string
	ModelName    string
	Key          string
	Verdict      valueobject.Verdict
	Swebench     *float64
	Arena        *float64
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

// Verdict decides one model's tier from the cache alone — no network.
// providerID and modelID name the configured model; the override lookup
// key is "<providerId>:<modelId>".
func (s *Service) Verdict(ctx context.Context, providerID, modelID string) (valueobject.Verdict, error) {
	cache, err := s.deps.Cache.Load(ctx)
	if err != nil {
		return valueobject.Verdict{}, err
	}
	return s.decide(cache, providerID, modelID), nil
}

// decide is the shared path Verdict and Snapshot both take: cache plus
// settings in, the domain's Decide out.
func (s *Service) decide(cache drepo.BenchmarkCache, providerID, modelID string) valueobject.Verdict {
	in := valueobject.TierInput{Key: valueobject.NameKey(modelID)}
	if tier, ok := s.deps.Settings.Overrides[providerID+":"+modelID]; ok {
		t := tier
		in.Override = &t
	}
	in.Swebench = s.sourceInput(cache, valueobject.SourceSwebench)
	in.Arena = s.sourceInput(cache, valueobject.SourceArena)
	return valueobject.Decide(in)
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
			mb := ModelBenchmark{
				ProviderID:   prov.ID(),
				ProviderName: prov.Name(),
				ModelID:      modelID,
				ModelName:    m.Name(),
				Key:          key,
				Verdict:      s.decide(cache, prov.ID(), modelID),
			}
			mb.Swebench = matchedScore(cache[valueobject.SourceSwebench].Entries, key)
			mb.Arena = matchedScore(cache[valueobject.SourceArena].Entries, key)
			out.Models = append(out.Models, mb)
		}
	}
	sort.Slice(out.Models, func(i, j int) bool {
		a, b := out.Models[i], out.Models[j]
		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		return a.ModelID < b.ModelID
	})
	return out, nil
}

// matchedScore returns the score of the deduplicated row a model key hit
// in one source, or nil when nothing matched.
func matchedScore(entries []valueobject.BenchmarkEntry, key string) *float64 {
	for _, e := range entries {
		if e.Key == key {
			score := e.Score
			return &score
		}
	}
	return nil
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
	fetched, err := fetcher.Fetch(s.deps.Lifetime)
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
