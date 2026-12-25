// Package leaderboard owns the benchmark data layer: the scheduled fetch
// of the LMArena leaderboard into a local cache, the owner overrides and
// thresholds passed in from config, and the tier decision every consumer —
// the leaderboard page and the reviewer brief — reads. It coordinates;
// the matching rule lives in the domain, the wire shapes in the service
// adapters, and the cache file in the repository.
package leaderboard

import (
	"context"
	"slices"
	"sort"
	"strings"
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
	// maxCacheAge is how old the snapshot may be before Run refreshes at
	// start.
	maxCacheAge = 24 * time.Hour
	// sourceFetchTimeout bounds the fetch leg: the worst case is every
	// page paying getWithRetry's attempts and backoff, so without it one
	// stalled upstream holds the whole flight open.
	sourceFetchTimeout = 5 * time.Minute
)

// ProviderModels is the read port the service needs: every configured
// provider with its model catalog. drepo.Provider satisfies it.
type ProviderModels interface {
	List(ctx context.Context) ([]aggregate.Provider, error)
}

// Settings carries the owner-configured thresholds, overrides, and
// aliases into the use case as values; config parsing stays in
// infrastructure/config.
type Settings struct {
	Thresholds valueobject.Thresholds
	Overrides  map[string]valueobject.Tier
	// Aliases pins a provider row's Arena match to an exact upstream
	// display name, keyed "<providerId>:<modelId>:<wireEffort>" where
	// wireEffort is "default" for the effort-unset row.
	Aliases map[string]string
}

// Deps are the use case's outside capabilities.
type Deps struct {
	Cache     drepo.Leaderboard
	Fetcher   dservice.BenchmarkFetcher
	Providers ProviderModels
	Settings  Settings
	// Now is the cache clock; nil uses time.Now.
	Now func() time.Time
	// Lifetime bounds the background fetch work so a closed request does
	// not kill it; nil uses context.Background().
	Lifetime context.Context
}

// RefreshStatus reports what one refresh did.
type RefreshStatus struct {
	Error   string // empty = the fetch and save succeeded
	Entries int    // rows stored after dedupe; meaningless on Error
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
// entry the verdict matched it with — nil where unmatched or ambiguous.
type ModelBenchmark struct {
	ProviderID   string
	ProviderName string
	ModelID      string
	ModelName    string
	Effort       enum.Effort
	Key          string
	Verdict      valueobject.Verdict
	Arena        *valueobject.BenchmarkEntry
}

// Snapshot is the leaderboard read model: the source's cache status, its
// deduplicated rows, and every configured model's verdict.
type Snapshot struct {
	Sources []SourceView
	Arena   []valueobject.BenchmarkEntry
	Models  []ModelBenchmark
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
	snap, err := s.deps.Cache.Load(ctx)
	if err != nil {
		return valueobject.Verdict{}, err
	}
	return valueobject.Decide(s.tierInput(snap, providerID, modelID, effort)), nil
}

// tierInput assembles everything Decide reads for one provider row —
// key, effort, override, alias pin, and the source's cache input.
func (s *Service) tierInput(snap valueobject.SourceSnapshot, providerID, modelID string, effort enum.Effort) valueobject.TierInput {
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
	in.Arena = valueobject.SourceInput{
		Source:     valueobject.SourceArena,
		Entries:    snap.Entries,
		FetchedAt:  snap.FetchedAt,
		Thresholds: s.deps.Settings.Thresholds,
	}
	return in
}

// Snapshot reads the cache and the configured providers — no network.
func (s *Service) Snapshot(ctx context.Context) (Snapshot, error) {
	snap, err := s.deps.Cache.Load(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	out := Snapshot{
		Sources: []SourceView{{
			ID:           valueobject.SourceArena,
			Name:         valueobject.SourceArena.Name(),
			SourceURL:    valueobject.SourceArena.URL(),
			FetchedAt:    snap.FetchedAt,
			UpstreamDate: snap.UpstreamDate,
			LastError:    snap.LastError,
			LastErrorAt:  snap.LastErrorAt,
		}},
		Arena:  snap.Entries,
		Models: []ModelBenchmark{},
	}
	if out.Arena == nil {
		out.Arena = []valueobject.BenchmarkEntry{}
	}
	if s.deps.Providers == nil {
		return out, nil
	}
	providers, err := s.deps.Providers.List(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	for _, prov := range providers {
		// An aggregator catalog repeats one model per route prefix and
		// per effort/fast marker; entries whose id parses collapse into
		// one group keyed by the canonical slug, in first-appearance
		// order. Every other entry — and every entry of a non-aggregator
		// provider — is a group of one.
		aggregator := prov.Aggregator() != enum.AggregatorNone
		groups := map[string][]entity.Model{}
		var order []string
		for _, m := range prov.Models() {
			modelID := m.ID()
			if aggregator {
				if v, ok := valueobject.ParseAggregatorVariant(modelID); ok {
					modelID = v.Canonical
				}
			}
			if _, ok := groups[modelID]; !ok {
				order = append(order, modelID)
			}
			groups[modelID] = append(groups[modelID], m)
		}
		for _, modelID := range order {
			members := groups[modelID]
			key := valueobject.NameKey(modelID)
			for _, effort := range effortRows(members) {
				verdict := valueobject.Decide(s.tierInput(snap, prov.ID(), modelID, effort))
				out.Models = append(out.Models, ModelBenchmark{
					ProviderID:   prov.ID(),
					ProviderName: prov.Name(),
					ModelID:      modelID,
					ModelName:    members[0].Name(),
					Effort:       effort,
					Key:          key,
					Verdict:      verdict,
					Arena:        verdict.Match,
				})
			}
		}
	}
	// Highest rating first, unrated rows last; ties and unrated rows read
	// by provider, then model, and the stable sort keeps a model's effort
	// rows in order.
	sort.SliceStable(out.Models, func(i, j int) bool {
		a, b := out.Models[i], out.Models[j]
		if (a.Arena != nil) != (b.Arena != nil) {
			return a.Arena != nil
		}
		if a.Arena != nil && a.Arena.Score != b.Arena.Score {
			return a.Arena.Score > b.Arena.Score
		}
		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		return a.ModelID < b.ModelID
	})
	return out, nil
}

// effortRows is one model group's leaderboard row set: the default row
// first, then one row per effort any member declares — the union in
// first-appearance order across the group's members. "default" and the
// zero value are the default row itself, never a second row.
func effortRows(members []entity.Model) []enum.Effort {
	rows := []enum.Effort{""}
	seen := map[enum.Effort]bool{}
	for _, m := range members {
		for _, e := range m.SupportedEfforts() {
			if e == "" || e == enum.EffortDefault || seen[e] {
				continue
			}
			seen[e] = true
			rows = append(rows, e)
		}
	}
	return rows
}

// Query narrows and pages one leaderboard tab for the owner's page.
type Query struct {
	Tab    string             // "mine" or "arena"; anything else reads as mine
	Q      string             // case-insensitive substring over the tab's name fields
	Mapped string             // mine only: "mapped"/"unmapped" split on the Arena match; anything else keeps every row
	Sort   string             // arena only: "rating"/"rating-asc" order by score descending/ascending, stable on ties; anything else keeps cache order
	Tiers  []valueobject.Tier // mine only: empty keeps every tier; otherwise the verdict's tier must be listed
	Offset int
	Limit  int
}

// Counts are the totals the page header shows. They ignore Q and Mapped:
// Mine is every configured model row, Mapped and Unmapped split it on
// whether the verdict matched an Arena entry, and Arena is every cache
// entry.
type Counts struct {
	Mine     int
	Mapped   int
	Unmapped int
	Arena    int
}

// Page is one tab's slice of the snapshot plus the totals behind it.
// Models carries the page when Tab is "mine" and is nil otherwise; Arena
// carries it when Tab is "arena". Sources comes through unchanged so the
// response keeps the cache status beside the page.
type Page struct {
	Tab     string
	Sources []SourceView
	Models  []ModelBenchmark
	Arena   []valueobject.BenchmarkEntry
	Total   int
	Counts  Counts
}

// Page answers one filtered, paged slice of the snapshot. The snapshot's
// own order is the contract's: mine rows already run from the highest
// rating down, unrated rows last, and arena rows stay in cache order
// unless Sort asks for rating order, so filtering preserves both.
// Counts come from the whole snapshot, before Q, Mapped, and Tiers
// narrow the page.
func (s *Service) Page(ctx context.Context, q Query) (Page, error) {
	snap, err := s.Snapshot(ctx)
	if err != nil {
		return Page{}, err
	}
	out := Page{
		Tab:     "mine",
		Sources: snap.Sources,
		Counts:  Counts{Mine: len(snap.Models), Arena: len(snap.Arena)},
	}
	for _, m := range snap.Models {
		if m.Arena != nil {
			out.Counts.Mapped++
		} else {
			out.Counts.Unmapped++
		}
	}
	if q.Tab == "arena" {
		out.Tab = "arena"
		rows := make([]valueobject.BenchmarkEntry, 0, len(snap.Arena))
		for _, e := range snap.Arena {
			if arenaMatchQ(e, q.Q) {
				rows = append(rows, e)
			}
		}
		if q.Sort == "rating" {
			sort.SliceStable(rows, func(i, j int) bool { return rows[i].Score > rows[j].Score })
		} else if q.Sort == "rating-asc" {
			sort.SliceStable(rows, func(i, j int) bool { return rows[i].Score < rows[j].Score })
		}
		out.Total = len(rows)
		out.Arena = pageSlice(rows, q.Offset, q.Limit)
		return out, nil
	}
	rows := make([]ModelBenchmark, 0, len(snap.Models))
	for _, m := range snap.Models {
		if modelMatchQ(m, q.Q) && mappedMatch(m, q.Mapped) && tierMatch(m, q.Tiers) {
			rows = append(rows, m)
		}
	}
	out.Total = len(rows)
	out.Models = pageSlice(rows, q.Offset, q.Limit)
	return out, nil
}

// modelMatchQ is the mine tab's word rule: every whitespace-separated
// word of q must appear in the lower-cased model name, model id, or
// provider name — a word may match any of the three, and word order does
// not matter. No words means no filter.
func modelMatchQ(m ModelBenchmark, q string) bool {
	words := strings.Fields(strings.ToLower(strings.TrimSpace(q)))
	if len(words) == 0 {
		return true
	}
	fields := []string{
		strings.ToLower(m.ModelName),
		strings.ToLower(m.ModelID),
		strings.ToLower(m.ProviderName),
	}
	for _, w := range words {
		ok := false
		for _, f := range fields {
			if strings.Contains(f, w) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// arenaMatchQ is the arena tab's substring rule: modelDisplay or key.
func arenaMatchQ(e valueobject.BenchmarkEntry, q string) bool {
	if q == "" {
		return true
	}
	q = strings.ToLower(q)
	return strings.Contains(strings.ToLower(e.ModelDisplay), q) ||
		strings.Contains(strings.ToLower(e.Key), q)
}

// mappedMatch applies the mine tab's mapped filter: a row is mapped when
// its verdict matched an Arena entry.
func mappedMatch(m ModelBenchmark, mapped string) bool {
	switch mapped {
	case "mapped":
		return m.Arena != nil
	case "unmapped":
		return m.Arena == nil
	default:
		return true
	}
}

// tierMatch applies the mine tab's tier filter: an empty set keeps every
// row; otherwise the verdict's tier must be one of the requested values.
func tierMatch(m ModelBenchmark, tiers []valueobject.Tier) bool {
	return len(tiers) == 0 || slices.Contains(tiers, m.Verdict.Tier)
}

// pageSlice cuts rows to the requested window; an offset past the end
// answers an empty slice, never an error.
func pageSlice[T any](rows []T, offset, limit int) []T {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(rows) {
		return []T{}
	}
	end := len(rows)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return rows[offset:end]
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
// Lifetime context — a closed request must not kill it — while the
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

// refresh is the fail-open fetch leg: a good fetch replaces the
// snapshot; a failed one keeps the previous entries and only records the
// error and its time.
func (s *Service) refresh() RefreshStatus {
	now := s.now()
	st := RefreshStatus{}
	if s.deps.Fetcher == nil {
		st.Error = "no fetcher configured"
		return st
	}
	fetchCtx, cancel := context.WithTimeout(s.deps.Lifetime, sourceFetchTimeout)
	fetched, err := s.deps.Fetcher.Fetch(fetchCtx)
	cancel()
	if err != nil {
		st.Error = err.Error()
		if saveErr := s.failOpen(err, now); saveErr != nil {
			st.Error += "; cache save failed: " + saveErr.Error()
		}
		return st
	}
	snap := valueobject.SourceSnapshot{
		Entries:      valueobject.DedupeBenchmarkEntries(fetched.Entries),
		FetchedAt:    now,
		UpstreamDate: fetched.UpstreamDate,
	}
	if err := s.deps.Cache.Save(s.deps.Lifetime, snap); err != nil {
		st.Error = err.Error()
		return st
	}
	st.Entries = len(snap.Entries)
	return st
}

// failOpen preserves the snapshot's previous entries and records the
// failed refresh's error and time.
func (s *Service) failOpen(cause error, now time.Time) error {
	snap, err := s.deps.Cache.Load(s.deps.Lifetime)
	if err != nil {
		return err
	}
	snap.LastError = cause.Error()
	snap.LastErrorAt = now
	return s.deps.Cache.Save(s.deps.Lifetime, snap)
}

// Run is the daily scheduler: refresh at start when the cache is missing
// or its snapshot is over a day old, then every day until ctx is done.
func (s *Service) Run(ctx context.Context) {
	snap, err := s.deps.Cache.Load(ctx)
	stale := err != nil || snap.FetchedAt.IsZero() || s.now().Sub(snap.FetchedAt) > maxCacheAge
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
