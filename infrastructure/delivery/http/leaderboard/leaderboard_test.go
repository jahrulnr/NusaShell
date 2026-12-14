package leaderboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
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
// with the given fetcher, providers, and settings.
func newService(t *testing.T, fetcher dservice.BenchmarkFetcher, providers appleaderboard.ProviderModels, settings appleaderboard.Settings) *appleaderboard.Service {
	t.Helper()
	cache, err := repoleaderboard.New(filepath.Join(t.TempDir(), "cache.json"))
	if err != nil {
		t.Fatalf("cache: %v", err)
	}
	return appleaderboard.New(appleaderboard.Deps{
		Cache:     cache,
		Fetcher:   fetcher,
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

var arenaEntry = valueobject.BenchmarkEntry{
	Source: valueobject.SourceArena, ModelDisplay: "GPT-5",
	Key: "5 gpt", Score: 1500, Submitted: "2026-11-22",
}

func arenaThresholds() valueobject.Thresholds {
	return valueobject.Thresholds{FrontierMin: f64p(1400), MidMin: f64p(1200)}
}

func TestGetEmptySnapshot(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "anthropic/claude-sonnet-4.5", "openai/gpt-5"),
	}}
	svc := newService(t, &fakeFetcher{}, providers, appleaderboard.Settings{})
	r := router(t, svc)

	code, body := do(t, r, http.MethodGet, "/api/leaderboard")
	if code != 200 {
		t.Fatalf("GET = %d %v", code, body)
	}
	if body["refreshing"] != false {
		t.Fatalf("refreshing = %v", body["refreshing"])
	}
	sources := arrayOf(t, body, "sources")
	if len(sources) != 1 {
		t.Fatalf("sources = %v", sources)
	}
	s, _ := sources[0].(map[string]any)
	if s["id"] != "arena" || s["name"] != "LMArena" {
		t.Fatalf("source = %v", s)
	}
	if s["fetchedAt"] != nil || s["lastErrorAt"] != nil || s["lastError"] != "" {
		t.Fatalf("unfetched source = %v", s)
	}
	if got := arrayOf(t, body, "arena"); len(got) != 0 {
		t.Fatalf("arena = %v", got)
	}
	if _, ok := body["swebench"]; ok {
		t.Fatalf("swebench key must be gone from the wire shape: %v", body["swebench"])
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
	svc := newService(t, &fakeFetcher{}, providers, appleaderboard.Settings{})
	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")
	for _, key := range []string{"arena", "models"} {
		if got := arrayOf(t, body, key); len(got) != 0 {
			t.Fatalf("%s = %v, want []", key, got)
		}
	}
	if got := arrayOf(t, body, "sources"); len(got) != 1 {
		t.Fatalf("sources = %v, want the one arena record", got)
	}
}

func TestGetAfterRefresh(t *testing.T) {
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{arenaEntry}, UpstreamDate: "2026-11-22",
	}}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "anthropic/claude-sonnet-4.5", "openai/gpt-5", "other/unknown"),
	}}
	settings := appleaderboard.Settings{Thresholds: arenaThresholds()}
	svc := newService(t, arena, providers, settings)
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
	if body["tab"] != "mine" {
		t.Fatalf("tab = %v", body["tab"])
	}
	// The mine tab pages models; the arena entries ride the arena tab.
	if got := arrayOf(t, body, "arena"); len(got) != 0 {
		t.Fatalf("arena on the mine tab = %v, want []", got)
	}
	_, arenaBody := do(t, r, http.MethodGet, "/api/leaderboard?tab=arena")
	arenaRows := arrayOf(t, arenaBody, "arena")
	if len(arenaRows) != 1 {
		t.Fatalf("arena rows = %v", arenaRows)
	}
	if got := arrayOf(t, arenaBody, "models"); len(got) != 0 {
		t.Fatalf("models on the arena tab = %v, want []", got)
	}
	arenaRow, _ := arenaRows[0].(map[string]any)
	if arenaRow["modelDisplay"] != "GPT-5" || arenaRow["score"] != float64(1500) ||
		arenaRow["key"] != "5 gpt" || arenaRow["source"] != "arena" ||
		arenaRow["submitted"] != "2026-11-22" {
		t.Fatalf("arena row = %v", arenaRow)
	}

	gptModel := modelRow(t, body, "openai/gpt-5")
	if gptModel["tier"] != "frontier" || gptModel["reason"] != "arena" ||
		gptModel["score"] != float64(1500) || gptModel["source"] != "arena" ||
		gptModel["effort"] != "default" || gptModel["matchedDisplay"] != "GPT-5" {
		t.Fatalf("arena model row = %v", gptModel)
	}
	arenaMatch, _ := gptModel["arena"].(map[string]any)
	if arenaMatch["rating"] != float64(1500) || arenaMatch["display"] != "GPT-5" {
		t.Fatalf("arena match = %v", arenaMatch)
	}
	unmatched := modelRow(t, body, "anthropic/claude-sonnet-4.5")
	if unmatched["tier"] != "unknown" || unmatched["reason"] != "unmatched" ||
		unmatched["score"] != nil || unmatched["arena"] != nil ||
		unmatched["matchedDisplay"] != nil {
		t.Fatalf("unmatched model row = %v", unmatched)
	}
	unknown := modelRow(t, body, "other/unknown")
	if unknown["tier"] != "unknown" || unknown["reason"] != "unmatched" ||
		unknown["score"] != nil || unknown["arena"] != nil ||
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
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{Entries: []valueobject.BenchmarkEntry{arenaEntry}}}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "openai/gpt-5"),
	}}
	// Arena thresholds unset — the match shows its score but the tier
	// stays unknown/threshold_unset.
	svc := newService(t, arena, providers, appleaderboard.Settings{})
	svc.Refresh(context.Background())
	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")
	m := modelRow(t, body, "openai/gpt-5")
	if m["tier"] != "unknown" || m["reason"] != "threshold_unset" {
		t.Fatalf("verdict = %v/%v", m["tier"], m["reason"])
	}
	if m["score"] != float64(1500) || m["source"] != "arena" || m["matchedDisplay"] != "GPT-5" {
		t.Fatalf("matched score fields = %v", m)
	}
}

func TestGetOverrideNeedsNoScore(t *testing.T) {
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{Entries: []valueobject.BenchmarkEntry{arenaEntry}}}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "openai/gpt-5", "other/unknown"),
	}}
	mid := valueobject.TierMid
	settings := appleaderboard.Settings{
		Thresholds: arenaThresholds(),
		Overrides:  map[string]valueobject.Tier{"prov_a:other/unknown": mid},
	}
	svc := newService(t, arena, providers, settings)
	svc.Refresh(context.Background())
	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")
	m := modelRow(t, body, "other/unknown")
	if m["tier"] != "mid" || m["reason"] != "override" {
		t.Fatalf("override verdict = %v/%v", m["tier"], m["reason"])
	}
	if m["score"] != nil || m["source"] != nil {
		t.Fatalf("override match fields = %v", m)
	}
}

func TestGetFailOpenKeepsEntriesAndReportsError(t *testing.T) {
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
		providerWithModels(t, "prov_a", "openai/gpt-5"),
	}}
	settings := appleaderboard.Settings{Thresholds: arenaThresholds()}
	svc := newService(t, arena, providers, settings)
	svc.Refresh(context.Background())

	// Second refresh fails: the previous snapshot stays and the error is
	// recorded on the source.
	arena.set(valueobject.FetchedBenchmark{}, errors.New("arena down"))
	svc.Refresh(context.Background())

	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")
	sources := arrayOf(t, body, "sources")
	if len(sources) != 1 {
		t.Fatalf("sources = %v", sources)
	}
	arenaSrc, _ := sources[0].(map[string]any)
	if arenaSrc["id"] != "arena" {
		t.Fatalf("source = %v", arenaSrc)
	}
	if arenaSrc["lastError"] != "arena down" || arenaSrc["lastErrorAt"] == nil {
		t.Fatalf("arena source = %v", arenaSrc)
	}
	if arenaSrc["fetchedAt"] == nil {
		t.Fatal("fail-open must keep the previous fetchedAt")
	}
	_, arenaBody := do(t, router(t, svc), http.MethodGet, "/api/leaderboard?tab=arena")
	arenaRows := arrayOf(t, arenaBody, "arena")
	if len(arenaRows) != 1 {
		t.Fatalf("arena rows after fail-open = %v", arenaRows)
	}
	arenaRow, _ := arenaRows[0].(map[string]any)
	if arenaRow["score"] != float64(1500) {
		t.Fatalf("arena row = %v, want the retained score", arenaRow)
	}
	m := modelRow(t, body, "openai/gpt-5")
	if m["tier"] != "frontier" || m["reason"] != "arena" {
		t.Fatalf("model verdict on retained data = %v/%v", m["tier"], m["reason"])
	}

	// A later good fetch replaces the snapshot and clears the error.
	arena.set(arenaV2, nil)
	svc.Refresh(context.Background())
	_, body = do(t, router(t, svc), http.MethodGet, "/api/leaderboard?tab=arena")
	arenaRows = arrayOf(t, body, "arena")
	arenaRow, _ = arenaRows[0].(map[string]any)
	if arenaRow["score"] != float64(1510) {
		t.Fatalf("arena row after recovery = %v", arenaRow)
	}
	sources = arrayOf(t, body, "sources")
	arenaSrc, _ = sources[0].(map[string]any)
	if arenaSrc["lastError"] != "" || arenaSrc["upstreamDate"] != "2026-12-01" {
		t.Fatalf("arena source after recovery = %v", arenaSrc)
	}
}

func TestGetFirstFetchErrorKeepsEmptySnapshot(t *testing.T) {
	arena := &fakeFetcher{err: errors.New("arena down")}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "openai/gpt-5"),
	}}
	svc := newService(t, arena, providers, appleaderboard.Settings{Thresholds: arenaThresholds()})
	svc.Refresh(context.Background())

	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")
	sources := arrayOf(t, body, "sources")
	arenaSrc, _ := sources[0].(map[string]any)
	if arenaSrc["id"] != "arena" || arenaSrc["lastError"] != "arena down" ||
		arenaSrc["lastErrorAt"] == nil || arenaSrc["fetchedAt"] != nil {
		t.Fatalf("arena source = %v", arenaSrc)
	}
	if got := arrayOf(t, body, "arena"); len(got) != 0 {
		t.Fatalf("arena rows = %v, want []", got)
	}
	m := modelRow(t, body, "openai/gpt-5")
	if m["reason"] != "not_fetched" || m["tier"] != "unknown" {
		t.Fatalf("first-fetch-error verdict = %v/%v, want unknown/not_fetched", m["tier"], m["reason"])
	}
}

func TestPostRefreshIsAcceptedAndSingleFlight(t *testing.T) {
	arena := &fakeFetcher{hold: make(chan struct{})}
	svc := newService(t, arena, fakeProviders{}, appleaderboard.Settings{})
	r := router(t, svc)

	// The POST must answer while the fetch is still gated — a blocking
	// handler would hang this request.
	code, body := do(t, r, http.MethodPost, "/api/leaderboard/refresh")
	if code != http.StatusAccepted {
		t.Fatalf("POST = %d %v", code, body)
	}
	if body["joined"] != false || body["refreshing"] != true {
		t.Fatalf("POST body = %v", body)
	}
	deadline := time.Now().Add(2 * time.Second)
	for arena.callCount() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if arena.callCount() != 1 {
		t.Fatalf("fetcher calls = %d, want 1", arena.callCount())
	}

	code, body = do(t, r, http.MethodPost, "/api/leaderboard/refresh")
	if code != http.StatusAccepted {
		t.Fatalf("second POST = %d %v", code, body)
	}
	if body["joined"] != true {
		t.Fatalf("joined POST body = %v", body)
	}
	if arena.callCount() != 1 {
		t.Fatalf("joined POST must not refetch: %d", arena.callCount())
	}

	// GET reports the in-flight refresh, then the landed rows.
	_, getBody := do(t, r, http.MethodGet, "/api/leaderboard")
	if getBody["refreshing"] != true {
		t.Fatalf("refreshing during flight = %v", getBody["refreshing"])
	}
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
	settings := appleaderboard.Settings{Thresholds: arenaThresholds()}
	svc := newService(t, arena, providers, settings)
	svc.Refresh(context.Background())
	_, body := do(t, router(t, svc), http.MethodGet, "/api/leaderboard")

	// The high-effort row: matched arena entry with rating CI and votes.
	high := modelRowAt(t, body, "anthropic/claude-opus-5.5", "high")
	wantKeys := map[string]bool{
		"providerId": true, "providerName": true, "modelId": true, "modelName": true,
		"effort": true, "tier": true, "reason": true, "source": true, "score": true,
		"matchedDisplay": true, "arena": true, "candidates": true,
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

func TestGetPageDefaultShape(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "openai/gpt-5", "other/unknown"),
	}}
	svc := newService(t, &fakeFetcher{}, providers, appleaderboard.Settings{})
	r := router(t, svc)

	code, body := do(t, r, http.MethodGet, "/api/leaderboard")
	if code != 200 {
		t.Fatalf("GET = %d %v", code, body)
	}
	if body["tab"] != "mine" {
		t.Fatalf("tab = %v", body["tab"])
	}
	page, _ := body["page"].(map[string]any)
	if page == nil {
		t.Fatalf("page missing: %v", body)
	}
	if page["offset"] != float64(0) || page["limit"] != float64(50) ||
		page["total"] != float64(2) || page["hasMore"] != false {
		t.Fatalf("page = %v", page)
	}
	counts, _ := body["counts"].(map[string]any)
	if counts == nil || counts["mine"] != float64(2) || counts["arena"] != float64(0) {
		t.Fatalf("counts = %v", counts)
	}
	if got := arrayOf(t, body, "models"); len(got) != 2 {
		t.Fatalf("models = %v", got)
	}
	if got := arrayOf(t, body, "arena"); len(got) != 0 {
		t.Fatalf("arena on mine tab = %v", got)
	}
}

func TestGetPageArenaTab(t *testing.T) {
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{arenaEntry},
	}}
	svc := newService(t, arena, fakeProviders{}, appleaderboard.Settings{})
	svc.Refresh(context.Background())
	r := router(t, svc)

	code, body := do(t, r, http.MethodGet, "/api/leaderboard?tab=arena")
	if code != 200 {
		t.Fatalf("GET = %d %v", code, body)
	}
	if body["tab"] != "arena" {
		t.Fatalf("tab = %v", body["tab"])
	}
	if got := arrayOf(t, body, "arena"); len(got) != 1 {
		t.Fatalf("arena = %v", got)
	}
	if got := arrayOf(t, body, "models"); len(got) != 0 {
		t.Fatalf("models on arena tab = %v", got)
	}
	page, _ := body["page"].(map[string]any)
	if page["total"] != float64(1) || page["hasMore"] != false {
		t.Fatalf("page = %v", page)
	}
}

func TestGetPageBadParams(t *testing.T) {
	svc := newService(t, &fakeFetcher{}, fakeProviders{}, appleaderboard.Settings{})
	r := router(t, svc)
	for _, path := range []string{
		"/api/leaderboard?tab=bogus",
		"/api/leaderboard?mapped=bogus",
		"/api/leaderboard?mapped=half",
		"/api/leaderboard?tab=arena&mapped=mapped",
		"/api/leaderboard?tab=arena&mapped=unmapped",
		"/api/leaderboard?limit=0",
		"/api/leaderboard?limit=201",
		"/api/leaderboard?limit=abc",
		"/api/leaderboard?offset=-1",
		"/api/leaderboard?offset=abc",
	} {
		code, body := do(t, r, http.MethodGet, path)
		if code != 400 {
			t.Fatalf("GET %s = %d %v, want 400", path, code, body)
		}
	}
	// mapped=all and empty mapped are legal on both tabs.
	for _, path := range []string{
		"/api/leaderboard?mapped=all",
		"/api/leaderboard?tab=arena&mapped=all",
		"/api/leaderboard?tab=arena",
	} {
		code, _ := do(t, r, http.MethodGet, path)
		if code != 200 {
			t.Fatalf("GET %s = %d, want 200", path, code)
		}
	}
}

func TestGetPagePagingAndHasMore(t *testing.T) {
	ids := make([]string, 0, 60)
	for i := 0; i < 60; i++ {
		ids = append(ids, "prov_a/m"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", ids...),
	}}
	svc := newService(t, &fakeFetcher{}, providers, appleaderboard.Settings{})
	r := router(t, svc)

	// Default limit 50 pages the 60 rows; hasMore while rows follow.
	_, body := do(t, r, http.MethodGet, "/api/leaderboard")
	page, _ := body["page"].(map[string]any)
	if got := arrayOf(t, body, "models"); len(got) != 50 {
		t.Fatalf("default page rows = %d", len(got))
	}
	if page["total"] != float64(60) || page["hasMore"] != true {
		t.Fatalf("page = %v", page)
	}

	// The tail page has fewer rows and hasMore false.
	_, body = do(t, r, http.MethodGet, "/api/leaderboard?offset=50&limit=50")
	page, _ = body["page"].(map[string]any)
	if got := arrayOf(t, body, "models"); len(got) != 10 {
		t.Fatalf("tail rows = %d", len(got))
	}
	if page["hasMore"] != false {
		t.Fatalf("tail page = %v", page)
	}

	// An offset past the end answers an empty page, hasMore false.
	_, body = do(t, r, http.MethodGet, "/api/leaderboard?offset=60")
	page, _ = body["page"].(map[string]any)
	if got := arrayOf(t, body, "models"); len(got) != 0 {
		t.Fatalf("past-end rows = %v", got)
	}
	if page["total"] != float64(60) || page["hasMore"] != false {
		t.Fatalf("past-end page = %v", page)
	}
}

func TestGetPageQueryParam(t *testing.T) {
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "openai/gpt-5", "other/unknown"),
	}}
	svc := newService(t, &fakeFetcher{}, providers, appleaderboard.Settings{})
	r := router(t, svc)

	_, body := do(t, r, http.MethodGet, "/api/leaderboard?q=gpt")
	page, _ := body["page"].(map[string]any)
	if page["total"] != float64(1) {
		t.Fatalf("q total = %v", page["total"])
	}
	m := modelRow(t, body, "openai/gpt-5")
	if m == nil {
		t.Fatalf("q page missing gpt-5: %v", body["models"])
	}
	// counts ignore q.
	counts, _ := body["counts"].(map[string]any)
	if counts["mine"] != float64(2) {
		t.Fatalf("counts with q = %v", counts)
	}
}

// captureService records the Query the transport routes and answers a
// minimal page — the routed-values tests assert on it, not on rendering.
type captureService struct {
	mu sync.Mutex
	q  appleaderboard.Query
}

func (c *captureService) Page(_ context.Context, q appleaderboard.Query) (appleaderboard.Page, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.q = q
	tab := q.Tab
	if tab == "" {
		tab = "mine"
	}
	return appleaderboard.Page{
		Tab:     tab,
		Sources: []appleaderboard.SourceView{},
		Models:  []appleaderboard.ModelBenchmark{},
		Arena:   []valueobject.BenchmarkEntry{},
	}, nil
}

func (c *captureService) Start() bool      { return false }
func (c *captureService) Refreshing() bool { return false }

func (c *captureService) last() appleaderboard.Query {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.q
}

func problemDetail(t *testing.T, body map[string]any) string {
	t.Helper()
	if body["code"] != "invalid_argument" {
		t.Fatalf("problem code = %v, want invalid_argument: %v", body["code"], body)
	}
	detail, _ := body["detail"].(string)
	return detail
}

func TestSortTierWireValidation(t *testing.T) {
	svc := &captureService{}
	r := router(t, svc)
	for _, tc := range []struct{ path, detail string }{
		{"/api/leaderboard?tab=mine&sort=rating", "sort applies to the arena tab only"},
		{"/api/leaderboard?sort=cache", "sort applies to the arena tab only"},
		{"/api/leaderboard?tab=arena&sort=bogus", "sort must be cache, rating, or rating-asc"},
		{"/api/leaderboard?tab=arena&sort=Rating", "sort must be cache, rating, or rating-asc"},
		{"/api/leaderboard?tab=arena&sort=cache&sort=rating", "sort must be cache, rating, or rating-asc"},
		{"/api/leaderboard?tab=arena&sort=rating-asc&sort=rating", "sort must be cache, rating, or rating-asc"},
		{"/api/leaderboard?tab=arena&tier=frontier", "tier applies to the mine tab only"},
		{"/api/leaderboard?tab=arena&tier=", "tier applies to the mine tab only"},
		{"/api/leaderboard?tier=bogus", "tier must be frontier, mid, small, or unknown"},
		{"/api/leaderboard?tier=Frontier", "tier must be frontier, mid, small, or unknown"},
		{"/api/leaderboard?tier=", "tier must be frontier, mid, small, or unknown"},
		{"/api/leaderboard?tier=frontier,mid", "tier must be frontier, mid, small, or unknown"},
	} {
		code, body := do(t, r, http.MethodGet, tc.path)
		if code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d %v, want 400", tc.path, code, body)
		}
		if got := problemDetail(t, body); got != tc.detail {
			t.Fatalf("GET %s detail = %q, want %q", tc.path, got, tc.detail)
		}
	}
}

func TestSortTierRoutedToQuery(t *testing.T) {
	svc := &captureService{}
	r := router(t, svc)

	code, _ := do(t, r, http.MethodGet, "/api/leaderboard?tab=arena&sort=rating&limit=5")
	if code != 200 {
		t.Fatalf("GET = %d", code)
	}
	q := svc.last()
	if q.Tab != "arena" || q.Sort != "rating" || q.Limit != 5 {
		t.Fatalf("routed query = %+v", q)
	}

	code, _ = do(t, r, http.MethodGet, "/api/leaderboard?tab=arena&sort=rating-asc")
	if code != 200 {
		t.Fatalf("GET rating-asc = %d", code)
	}
	if q := svc.last(); q.Sort != "rating-asc" {
		t.Fatalf("rating-asc routed %q", q.Sort)
	}

	// Absent and empty sort both route as no sort on the arena tab.
	for _, path := range []string{"/api/leaderboard?tab=arena", "/api/leaderboard?tab=arena&sort=", "/api/leaderboard?tab=arena&sort=cache"} {
		code, _ := do(t, r, http.MethodGet, path)
		if code != 200 {
			t.Fatalf("GET %s = %d", path, code)
		}
	}
	if q := svc.last(); q.Sort != "cache" {
		t.Fatalf("sort=cache routed %q", q.Sort)
	}

	// Repeated tier preserves order and lands on the default (mine) tab.
	code, _ = do(t, r, http.MethodGet, "/api/leaderboard?tier=frontier&tier=unknown")
	if code != 200 {
		t.Fatalf("GET = %d", code)
	}
	q = svc.last()
	if q.Tab != "" || len(q.Tiers) != 2 || q.Tiers[0] != valueobject.TierFrontier || q.Tiers[1] != valueobject.TierUnknown {
		t.Fatalf("routed tiers = %+v (tab %q)", q.Tiers, q.Tab)
	}

	code, _ = do(t, r, http.MethodGet, "/api/leaderboard?tab=mine&tier=mid")
	if code != 200 {
		t.Fatalf("GET = %d", code)
	}
	q = svc.last()
	if q.Tab != "mine" || len(q.Tiers) != 1 || q.Tiers[0] != valueobject.TierMid {
		t.Fatalf("routed tiers = %+v (tab %q)", q.Tiers, q.Tab)
	}

	// No filters: empty sort, no tiers.
	code, _ = do(t, r, http.MethodGet, "/api/leaderboard")
	if code != 200 {
		t.Fatalf("GET = %d", code)
	}
	q = svc.last()
	if q.Sort != "" || len(q.Tiers) != 0 {
		t.Fatalf("unfiltered query = %+v", q)
	}
}

func TestGetArenaSortRatingWire(t *testing.T) {
	// Seed the cache file directly: a refresh would dedupe-sort the rows
	// by score already, hiding the difference between cache and rating
	// order. The stored order here is deliberately unsorted.
	cachePath := filepath.Join(t.TempDir(), "cache.json")
	snap := valueobject.SourceSnapshot{
		Entries: []valueobject.BenchmarkEntry{
			{Source: valueobject.SourceArena, ModelDisplay: "Low One", Key: "low one", Score: 1100},
			{Source: valueobject.SourceArena, ModelDisplay: "Top Model", Key: "top model", Score: 1900},
			{Source: valueobject.SourceArena, ModelDisplay: "Mid Two", Key: "mid two", Score: 1500},
			{Source: valueobject.SourceArena, ModelDisplay: "Tie A", Key: "tie a", Score: 1500},
		},
		FetchedAt: time.Now(),
	}
	raw, err := json.Marshal(struct {
		Arena valueobject.SourceSnapshot `json:"arena"`
	}{Arena: snap})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cache, err := repoleaderboard.New(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	svc := appleaderboard.New(appleaderboard.Deps{Cache: cache, Lifetime: context.Background()})
	r := router(t, svc)

	keys := func(body map[string]any) []string {
		out := []string{}
		for _, raw := range arrayOf(t, body, "arena") {
			row, _ := raw.(map[string]any)
			out = append(out, row["key"].(string))
		}
		return out
	}
	_, body := do(t, r, http.MethodGet, "/api/leaderboard?tab=arena")
	if got, want := keys(body), []string{"low one", "top model", "mid two", "tie a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("cache order = %v, want %v", got, want)
	}
	_, body = do(t, r, http.MethodGet, "/api/leaderboard?tab=arena&sort=cache")
	if got, want := keys(body), []string{"low one", "top model", "mid two", "tie a"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sort=cache order = %v, want %v", got, want)
	}
	_, body = do(t, r, http.MethodGet, "/api/leaderboard?tab=arena&sort=rating")
	// Descending score; the 1500 tie keeps cache order (mid two before tie a).
	if got, want := keys(body), []string{"top model", "mid two", "tie a", "low one"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sort=rating order = %v, want %v", got, want)
	}
	_, body = do(t, r, http.MethodGet, "/api/leaderboard?tab=arena&sort=rating-asc")
	// Ascending score; the 1500 tie keeps cache order (mid two before tie a).
	if got, want := keys(body), []string{"low one", "mid two", "tie a", "top model"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("sort=rating-asc order = %v, want %v", got, want)
	}
	page := body["page"].(map[string]any)
	if page["total"] != float64(4) {
		t.Fatalf("page.total = %v", page["total"])
	}
}

func TestGetMineTierWire(t *testing.T) {
	arena := &fakeFetcher{result: valueobject.FetchedBenchmark{
		Entries: []valueobject.BenchmarkEntry{
			{Source: valueobject.SourceArena, ModelDisplay: "Frontier X", Key: "frontier x", Score: 1500},
			{Source: valueobject.SourceArena, ModelDisplay: "Lone W Arena", Key: "lone w", Score: 900},
		},
	}}
	providers := fakeProviders{list: []aggregate.Provider{
		providerWithModels(t, "prov_a", "vendor/frontier-x", "vendor/lone-w", "vendor/mid-y"),
	}}
	settings := appleaderboard.Settings{
		Thresholds: arenaThresholds(),
		Overrides:  map[string]valueobject.Tier{"prov_a:vendor/mid-y": valueobject.TierMid},
	}
	svc := newService(t, arena, providers, settings)
	svc.Refresh(context.Background())
	r := router(t, svc)

	modelIDs := func(body map[string]any) []string {
		out := []string{}
		for _, raw := range arrayOf(t, body, "models") {
			row, _ := raw.(map[string]any)
			out = append(out, row["modelId"].(string))
		}
		return out
	}
	counts := func(body map[string]any) map[string]any {
		c, _ := body["counts"].(map[string]any)
		return c
	}

	_, body := do(t, r, http.MethodGet, "/api/leaderboard")
	if got, want := modelIDs(body), []string{"vendor/frontier-x", "vendor/lone-w", "vendor/mid-y"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("default rows = %v, want %v", got, want)
	}
	baseCounts := counts(body)

	_, body = do(t, r, http.MethodGet, "/api/leaderboard?tier=frontier")
	if got, want := modelIDs(body), []string{"vendor/frontier-x"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tier=frontier rows = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(counts(body), baseCounts) {
		t.Fatalf("tier counts = %v, want unfiltered %v", counts(body), baseCounts)
	}
	if page := body["page"].(map[string]any); page["total"] != float64(1) {
		t.Fatalf("tier page.total = %v, want 1", page["total"])
	}

	// OR within tier: lone-w matched a 900 arena row → small; mid-y is
	// the override's mid — mid + small returns both, in snapshot order.
	_, body = do(t, r, http.MethodGet, "/api/leaderboard?tier=mid&tier=small")
	if got, want := modelIDs(body), []string{"vendor/lone-w", "vendor/mid-y"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tier=mid&small rows = %v, want %v", got, want)
	}

	// unknown parses and filters — no row carries it here.
	_, body = do(t, r, http.MethodGet, "/api/leaderboard?tier=unknown")
	if got := modelIDs(body); len(got) != 0 {
		t.Fatalf("tier=unknown rows = %v, want []", got)
	}

	// tier AND q: "frontier" selects only the frontier row anyway; use
	// q that matches two rows then tier to narrow.
	_, body = do(t, r, http.MethodGet, "/api/leaderboard?q=vendor&tier=small")
	if got, want := modelIDs(body), []string{"vendor/lone-w"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("q+tier rows = %v, want %v", got, want)
	}
}
