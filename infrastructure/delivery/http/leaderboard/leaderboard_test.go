package leaderboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appleaderboard "github.com/jahrulnr/nusashell/application/leaderboard"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoleaderboard "github.com/jahrulnr/nusashell/infrastructure/repository/leaderboard"
)

// fakeFetcher is a BenchmarkFetcher whose answer and gate tests control.
type fakeFetcher struct {
	mu     sync.Mutex
	calls  int
	result valueobject.FetchedBenchmark
	err    error
	hold   chan struct{}
}

func (f *fakeFetcher) set(result valueobject.FetchedBenchmark, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.result, f.err = result, err
}

func (f *fakeFetcher) Fetch(ctx context.Context) (valueobject.FetchedBenchmark, error) {
	f.mu.Lock()
	f.calls++
	result, err, hold := f.result, f.err, f.hold
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return valueobject.FetchedBenchmark{}, ctx.Err()
		}
	}
	return result, err
}

func (f *fakeFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeProviders struct {
	list []aggregate.Provider
}

func (f fakeProviders) List(context.Context) ([]aggregate.Provider, error) {
	return f.list, nil
}

func providerWithModels(t *testing.T, id string, models ...string) aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider(id, "Provider "+id, "https://example.com", enum.StyleCompletion)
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

// newService builds the real application service over a temp cache file
// with the given fetchers, providers, and settings.
func newService(t *testing.T, fetchers map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher, providers appleaderboard.ProviderModels, settings appleaderboard.Settings) *appleaderboard.Service {
	t.Helper()
	cache, err := repoleaderboard.New(filepath.Join(t.TempDir(), "cache.json"))
	if err != nil {
		t.Fatalf("cache: %v", err)
	}
	return appleaderboard.New(appleaderboard.Deps{
		Cache:     cache,
		Fetchers:  fetchers,
		Providers: providers,
		Settings:  settings,
		Lifetime:  context.Background(),
	})
}

func router(t *testing.T, svc Service) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), svc)
	return r
}

func do(t *testing.T, r *gin.Engine, method, path string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func arrayOf(t *testing.T, body map[string]any, key string) []any {
	t.Helper()
	arr, ok := body[key].([]any)
	if !ok {
		t.Fatalf("%s is not a JSON array (null?): %v", key, body[key])
	}
	return arr
}

func modelRow(t *testing.T, body map[string]any, modelID string) map[string]any {
	t.Helper()
	for _, raw := range arrayOf(t, body, "models") {
		m, _ := raw.(map[string]any)
		if m["modelId"] == modelID {
			return m
		}
	}
	t.Fatalf("no model row for %s in %v", modelID, body["models"])
	return nil
}

func f64p(v float64) *float64 { return &v }

var (
	sweEntry = valueobject.BenchmarkEntry{
		Source: valueobject.SourceSwebench, ModelDisplay: "Claude Sonnet 4.5",
		Key: "4 5 claude sonnet", Score: 72.5, Agent: "Sonar Foundation Agent",
	}
	arenaEntry = valueobject.BenchmarkEntry{
		Source: valueobject.SourceArena, ModelDisplay: "GPT-5",
		Key: "5 gpt", Score: 1500,
	}
)

func fetchers(swe, arena *fakeFetcher) map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher {
	return map[valueobject.BenchmarkSource]dservice.BenchmarkFetcher{
		valueobject.SourceSwebench: swe,
		valueobject.SourceArena:    arena,
	}
}

func TestGetEmptySnapshot(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "anthropic/claude-sonnet-4.5", "openai/gpt-5"),
	}}
	svc := newService(t, fetchers(&fakeFetcher{}, &fakeFetcher{}), providers, appleaderboard.Settings{})
	r := router(t, svc)

	code, body := do(t, r, http.MethodGet, "/api/leaderboard")
	if code != 200 {
		t.Fatalf("GET = %d %v", code, body)
	}
	if body["refreshing"] != false {
		t.Fatalf("refreshing = %v", body["refreshing"])
	}
	sources := arrayOf(t, body, "sources")
	if len(sources) != 2 {
		t.Fatalf("sources = %v", sources)
	}
	for _, raw := range sources {
		s, _ := raw.(map[string]any)
		if s["fetchedAt"] != nil || s["lastErrorAt"] != nil || s["lastError"] != "" {
			t.Fatalf("unfetched source = %v", s)
		}
	}
	if got := arrayOf(t, body, "swebench"); len(got) != 0 {
		t.Fatalf("swebench = %v", got)
	}
	if got := arrayOf(t, body, "arena"); len(got) != 0 {
		t.Fatalf("arena = %v", got)
	}
	for _, modelID := range []string{"anthropic/claude-sonnet-4.5", "openai/gpt-5"} {
		m := modelRow(t, body, modelID)
		if m["tier"] != "unknown" || m["reason"] != "not_fetched" {
			t.Fatalf("%s verdict = %v/%v", modelID, m["tier"], m["reason"])
		}
		if m["score"] != nil || m["source"] != nil {
			t.Fatalf("%s match fields = %v/%v", modelID, m["score"], m["source"])
		}
	}
}

func TestGetSnapshotEmptyArrays(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a"),
	}}
	svc := newService(t, fetchers(&fakeFetcher{}, &fakeFetcher{}), providers, appleaderboard.Settings{})
	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")
	for _, key := range []string{"swebench", "arena", "models"} {
		if got := arrayOf(t, body, key); len(got) != 0 {
			t.Fatalf("%s = %v, want []", key, got)
		}
	}
}

func TestGetAfterRefresh(t *testing.T) {
	swe := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{sweEntry}, UpstreamDate: "2026-02-26",
	}}
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{arenaEntry}, UpstreamDate: "2026-11-22",
	}}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "anthropic/claude-sonnet-4.5", "openai/gpt-5", "other/unknown"),
	}}
	settings := appleaderboard.Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceSwebench: {FrontierMin: f64p(80), MidMin: f64p(50)},
			valueobject.SourceArena:    {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
	}
	svc := newService(t, fetchers(swe, arena), providers, settings)
	r := router(t, svc)

	if _, joined := svc.Refresh(context.Background()); joined {
		t.Fatal("unexpected join")
	}
	code, body := do(t, r, http.MethodGet, "/api/leaderboard")
	if code != 200 {
		t.Fatalf("GET = %d %v", code, body)
	}
	if body["refreshing"] != false {
		t.Fatalf("refreshing = %v", body["refreshing"])
	}

	sweRows := arrayOf(t, body, "swebench")
	if len(sweRows) != 1 {
		t.Fatalf("swebench rows = %v", sweRows)
	}
	sweRow, _ := sweRows[0].(map[string]any)
	if sweRow["modelDisplay"] != "Claude Sonnet 4.5" || sweRow["score"] != 72.5 ||
		sweRow["agent"] != "Sonar Foundation Agent" || sweRow["key"] != "4 5 claude sonnet" {
		t.Fatalf("swebench row = %v", sweRow)
	}
	arenaRows := arrayOf(t, body, "arena")
	if len(arenaRows) != 1 {
		t.Fatalf("arena rows = %v", arenaRows)
	}

	sweModel := modelRow(t, body, "anthropic/claude-sonnet-4.5")
	if sweModel["tier"] != "mid" || sweModel["reason"] != "swebench" ||
		sweModel["score"] != 72.5 || sweModel["source"] != "swebench" ||
		sweModel["harness"] != "Sonar Foundation Agent" ||
		sweModel["effort"] != "default" || sweModel["matchedDisplay"] != "Claude Sonnet 4.5" {
		t.Fatalf("swebench model row = %v", sweModel)
	}
	sweMatch, _ := sweModel["swebench"].(map[string]any)
	if sweMatch["score"] != 72.5 || sweMatch["display"] != "Claude Sonnet 4.5" ||
		sweMatch["harness"] != "Sonar Foundation Agent" {
		t.Fatalf("swebench match = %v", sweMatch)
	}
	if sweModel["arena"] != nil {
		t.Fatalf("arena match must be null: %v", sweModel["arena"])
	}
	arenaModel := modelRow(t, body, "openai/gpt-5")
	if arenaModel["tier"] != "frontier" || arenaModel["reason"] != "arena" ||
		arenaModel["score"] != float64(1500) || arenaModel["source"] != "arena" ||
		arenaModel["matchedDisplay"] != "GPT-5" {
		t.Fatalf("arena model row = %v", arenaModel)
	}
	arenaMatch, _ := arenaModel["arena"].(map[string]any)
	if arenaMatch["rating"] != float64(1500) || arenaMatch["display"] != "GPT-5" {
		t.Fatalf("arena match = %v", arenaMatch)
	}
	if arenaModel["swebench"] != nil {
		t.Fatalf("swebench match must be null: %v", arenaModel["swebench"])
	}
	unknown := modelRow(t, body, "other/unknown")
	if unknown["tier"] != "unknown" || unknown["reason"] != "unmatched" ||
		unknown["score"] != nil || unknown["swebench"] != nil || unknown["arena"] != nil ||
		unknown["matchedDisplay"] != nil {
		t.Fatalf("unmatched model row = %v", unknown)
	}

	// Parity: every row's tier and reason is exactly what Verdict decides
	// on the same cache — matched and unmatched alike.
	for _, raw := range arrayOf(t, body, "models") {
		m, _ := raw.(map[string]any)
		v, err := svc.Verdict(context.Background(), m["providerId"].(string), m["modelId"].(string), "")
		if err != nil {
			t.Fatalf("Verdict: %v", err)
		}
		if m["tier"] != v.Tier.String() || m["reason"] != v.Reason.String() {
			t.Fatalf("row %v disagrees with Verdict %+v", m, v)
		}
	}
}

func TestGetThresholdUnsetKeepsScore(t *testing.T) {
	swe := &fakeFetcher{result: valueobject.FetchedBenchmark{Entries: []valueobject.BenchmarkEntry{sweEntry}}}
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{Entries: []valueobject.BenchmarkEntry{arenaEntry}}}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "anthropic/claude-sonnet-4.5"),
	}}
	// SWE-bench thresholds unset; arena's are set — the swebench match
	// must not fall back to arena.
	settings := appleaderboard.Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceArena: {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
	}
	svc := newService(t, fetchers(swe, arena), providers, settings)
	svc.Refresh(context.Background())
	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")
	m := modelRow(t, body, "anthropic/claude-sonnet-4.5")
	if m["tier"] != "unknown" || m["reason"] != "threshold_unset" {
		t.Fatalf("verdict = %v/%v", m["tier"], m["reason"])
	}
	if m["score"] != 72.5 || m["source"] != "swebench" || m["harness"] != "Sonar Foundation Agent" {
		t.Fatalf("matched score fields = %v", m)
	}
}

func TestGetOverrideNeedsNoScore(t *testing.T) {
	swe := &fakeFetcher{result: valueobject.FetchedBenchmark{Entries: []valueobject.BenchmarkEntry{sweEntry}}}
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{Entries: []valueobject.BenchmarkEntry{arenaEntry}}}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "anthropic/claude-sonnet-4.5", "other/unknown"),
	}}
	mid := valueobject.TierMid
	settings := appleaderboard.Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceSwebench: {FrontierMin: f64p(80), MidMin: f64p(50)},
			valueobject.SourceArena:    {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
		Overrides: map[string]valueobject.Tier{"prov_a:other/unknown": mid},
	}
	svc := newService(t, fetchers(swe, arena), providers, settings)
	svc.Refresh(context.Background())
	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")
	m := modelRow(t, body, "other/unknown")
	if m["tier"] != "mid" || m["reason"] != "override" {
		t.Fatalf("override verdict = %v/%v", m["tier"], m["reason"])
	}
	if m["score"] != nil || m["source"] != nil || m["harness"] != "" {
		t.Fatalf("override match fields = %v", m)
	}
}

func TestGetFailOpenKeepsEntriesAndReportsError(t *testing.T) {
	swe := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{sweEntry}, UpstreamDate: "2026-02-26",
	}}
	arenaV1 := valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{arenaEntry}, UpstreamDate: "2026-11-22",
	}
	arenaV2 := valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{{
			Source: valueobject.SourceArena, ModelDisplay: "GPT-5",
			Key: "5 gpt", Score: 1510,
		}}, UpstreamDate: "2026-12-01",
	}
	arena := &fakeFetcher{result: arenaV1}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "anthropic/claude-sonnet-4.5", "openai/gpt-5"),
	}}
	settings := appleaderboard.Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceSwebench: {FrontierMin: f64p(80), MidMin: f64p(50)},
			valueobject.SourceArena:    {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
	}
	svc := newService(t, fetchers(swe, arena), providers, settings)
	svc.Refresh(context.Background())

	// Second refresh: swebench fails, arena moves forward.
	swe.set(valueobject.FetchedBenchmark{}, errors.New("swebench down"))
	arena.set(arenaV2, nil)
	svc.Refresh(context.Background())

	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")
	sources := arrayOf(t, body, "sources")
	sweSrc, _ := sources[0].(map[string]any)
	arenaSrc, _ := sources[1].(map[string]any)
	if sweSrc["id"] != "swebench" || arenaSrc["id"] != "arena" {
		t.Fatalf("source order = %v", sources)
	}
	if sweSrc["lastError"] != "swebench down" || sweSrc["lastErrorAt"] == nil {
		t.Fatalf("swebench source = %v", sweSrc)
	}
	if sweSrc["fetchedAt"] == nil {
		t.Fatal("fail-open must keep the previous fetchedAt")
	}
	if arenaSrc["lastError"] != "" || arenaSrc["upstreamDate"] != "2026-12-01" {
		t.Fatalf("arena source = %v", arenaSrc)
	}
	// The failed source's rows survive; the healthy one updated.
	if got := arrayOf(t, body, "swebench"); len(got) != 1 {
		t.Fatalf("swebench rows after fail-open = %v", got)
	}
	arenaRows := arrayOf(t, body, "arena")
	if len(arenaRows) != 1 {
		t.Fatalf("arena rows = %v", arenaRows)
	}
	arenaRow, _ := arenaRows[0].(map[string]any)
	if arenaRow["score"] != float64(1510) {
		t.Fatalf("arena row = %v", arenaRow)
	}
}

func TestPostRefreshIsAcceptedAndSingleFlight(t *testing.T) {
	swe := &fakeFetcher{hold: make(chan struct{})}
	arena := &fakeFetcher{hold: make(chan struct{})}
	svc := newService(t, fetchers(swe, arena), fakeProviders{}, appleaderboard.Settings{})
	r := router(t, svc)

	// The POST must answer while both fetches are still gated — a
	// blocking handler would hang this request.
	code, body := do(t, r, http.MethodPost, "/api/leaderboard/refresh")
	if code != http.StatusAccepted {
		t.Fatalf("POST = %d %v", code, body)
	}
	if body["joined"] != false || body["refreshing"] != true {
		t.Fatalf("POST body = %v", body)
	}
	deadline := time.Now().Add(2 * time.Second)
	for swe.callCount()+arena.callCount() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if swe.callCount() != 1 || arena.callCount() != 1 {
		t.Fatalf("fetcher calls = %d/%d, want 1 each", swe.callCount(), arena.callCount())
	}

	code, body = do(t, r, http.MethodPost, "/api/leaderboard/refresh")
	if code != http.StatusAccepted {
		t.Fatalf("second POST = %d %v", code, body)
	}
	if body["joined"] != true {
		t.Fatalf("joined POST body = %v", body)
	}
	if swe.callCount() != 1 || arena.callCount() != 1 {
		t.Fatalf("joined POST must not refetch: %d/%d", swe.callCount(), arena.callCount())
	}

	// GET reports the in-flight refresh, then the landed rows.
	_, getBody := do(t, r, http.MethodGet, "/api/leaderboard")
	if getBody["refreshing"] != true {
		t.Fatalf("refreshing during flight = %v", getBody["refreshing"])
	}
	swe.hold <- struct{}{}
	arena.hold <- struct{}{}
	svc.Refresh(context.Background())
	_, getBody = do(t, r, http.MethodGet, "/api/leaderboard")
	if getBody["refreshing"] != false {
		t.Fatalf("refreshing after flight = %v", getBody["refreshing"])
	}
}

func providerWithEfforts(t *testing.T, id string, modelID string, efforts ...enum.Effort) aggregate.Provider {
	t.Helper()
	p, err := aggregate.NewProvider(id, "Provider "+id, "https://example.com", enum.StyleCompletion)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	model, err := entity.NewModel(modelID)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	model.SetSupportedEfforts(efforts)
	p.SetModels([]entity.Model{model})
	return p
}

func modelRowAt(t *testing.T, body map[string]any, modelID, effort string) map[string]any {
	t.Helper()
	for _, raw := range arrayOf(t, body, "models") {
		m, _ := raw.(map[string]any)
		if m["modelId"] == modelID && m["effort"] == effort {
			return m
		}
	}
	t.Fatalf("no model row for %s effort %s in %v", modelID, effort, body["models"])
	return nil
}

func TestGetModelRowWireShape(t *testing.T) {
	lower, upper := 1498.0, 1530.0
	votes := 2311
	swe := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{{
			Source: valueobject.SourceSwebench, ModelDisplay: "Claude Sonnet 4.5",
			Key: "4 5 claude sonnet", Score: 72.5, Agent: "Sonar Foundation Agent",
			Submitted: "2025-10-15",
		}},
		UpstreamDate: "2026-02-26",
	}}
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{
			{
				Source: valueobject.SourceArena, ModelDisplay: "Claude Opus 5.5 (High)",
				Key: "5 5 claude opus", Score: 1514, Effort: enum.EffortHigh,
				RatingLower: &lower, RatingUpper: &upper, VoteCount: &votes,
			},
			{
				Source: valueobject.SourceArena, ModelDisplay: "Twin A", Key: "a twin", Score: 1400, Effort: enum.EffortHigh,
			},
			{
				Source: valueobject.SourceArena, ModelDisplay: "Twin A", Key: "a twin", Score: 1390, Effort: enum.EffortHigh, Ambiguous: true,
			},
		},
		UpstreamDate: "2026-11-22",
	}}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithEfforts(t, "prov_a", "anthropic/claude-opus-5.5", enum.EffortHigh),
		providerWithEfforts(t, "prov_b", "vendor/twin-a", enum.EffortHigh),
	}}
	settings := appleaderboard.Settings{
		Thresholds: map[valueobject.BenchmarkSource]valueobject.Thresholds{
			valueobject.SourceSwebench: {FrontierMin: f64p(80), MidMin: f64p(50)},
			valueobject.SourceArena:    {FrontierMin: f64p(1400), MidMin: f64p(1200)},
		},
	}
	svc := newService(t, fetchers(swe, arena), providers, settings)
	svc.Refresh(context.Background())
	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")

	// The high-effort row: matched arena entry with rating CI and votes.
	high := modelRowAt(t, body, "anthropic/claude-opus-5.5", "high")
	wantKeys := map[string]bool{
		"providerId": true, "providerName": true, "modelId": true, "modelName": true,
		"effort": true, "tier": true, "reason": true, "source": true, "score": true,
		"harness": true, "matchedDisplay": true, "swebench": true, "arena": true, "candidates": true,
	}
	if len(high) != len(wantKeys) {
		t.Fatalf("model row keys = %v", high)
	}
	for k := range high {
		if !wantKeys[k] {
			t.Fatalf("unexpected key %q in model row: %v", k, high)
		}
	}
	if high["tier"] != "frontier" || high["reason"] != "arena" || high["score"] != float64(1514) ||
		high["source"] != "arena" || high["matchedDisplay"] != "Claude Opus 5.5 (High)" {
		t.Fatalf("high row verdict = %v", high)
	}
	am, _ := high["arena"].(map[string]any)
	if am["rating"] != float64(1514) || am["display"] != "Claude Opus 5.5 (High)" ||
		am["ratingLower"] != lower || am["ratingUpper"] != upper || am["voteCount"] != float64(votes) {
		t.Fatalf("arena match = %v", am)
	}
	// swebench/arena are objects-or-null now — never the old flat numbers.
	if _, isNum := high["swebench"].(float64); isNum {
		t.Fatalf("swebench must be an object or null, got %v", high["swebench"])
	}
	if high["swebench"] != nil {
		t.Fatalf("swebench must be null (no swe match for this model): %v", high["swebench"])
	}
	if cands := arrayOf(t, high, "candidates"); len(cands) != 0 {
		t.Fatalf("candidates = %v, want []", cands)
	}

	// The default row of the same model: effort "" matches no arena row.
	def := modelRowAt(t, body, "anthropic/claude-opus-5.5", "default")
	if def["reason"] != "unmatched" || def["arena"] != nil || def["matchedDisplay"] != nil {
		t.Fatalf("default row = %v", def)
	}

	// The ambiguous pair: two candidates, no single match anywhere.
	amb := modelRowAt(t, body, "vendor/twin-a", "high")
	if amb["reason"] != "ambiguous_match" || amb["tier"] != "unknown" ||
		amb["score"] != nil || amb["matchedDisplay"] != nil || amb["arena"] != nil {
		t.Fatalf("ambiguous row = %v", amb)
	}
	cands := arrayOf(t, amb, "candidates")
	if len(cands) != 2 {
		t.Fatalf("candidates = %v, want 2", cands)
	}
	for _, raw := range cands {
		c, _ := raw.(map[string]any)
		if c["modelDisplay"] != "Twin A" || c["ambiguous"] != true || c["effort"] != "high" {
			t.Fatalf("candidate = %v", c)
		}
	}
}
