package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	apptelemetry "github.com/jahrulnr/nusashell/application/telemetry"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repomodelcall "github.com/jahrulnr/nusashell/infrastructure/repository/modelcall"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// fakeConvs answers room titles the way the conversation repository
// does: a known id, else the 404 a deleted room reads.
type fakeConvs struct {
	drepo.Conversation
	titles map[string]string
}

func (f *fakeConvs) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	if title, ok := f.titles[id]; ok {
		return drepo.ConversationInfo{ID: id, Title: title}, nil
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, errors.New("no meta"))
}

func router(t *testing.T) *gin.Engine {
	t.Helper()
	now := time.Now()
	// One priced harness call and one unpriced failed agent call, both
	// inside the default window.
	cost := 0.42
	return routerWithCalls(t, []valueobject.ModelCall{
		{
			At: now.Add(-time.Hour), ConversationID: "room-a",
			Runtime: enum.RuntimeHarness, RuntimeID: "prov-1", Model: "m1", Purpose: enum.CallPurposeTurn,
			FinishReason: "stop", Input: 100, CacheRead: 900, CacheWrite: 30, Output: 50,
			CostUSD: &cost, DurationMS: 2000, TTFTMS: 400,
			RequestBytes: 512, Messages: 3, Tools: 2, ToolSchemaBytes: 128,
		},
		{
			At: now.Add(-30 * time.Minute), ConversationID: "room-gone",
			Runtime: enum.RuntimeAgent, RuntimeID: "claude", Model: "opus", Purpose: enum.CallPurposeTurn,
			Failed: true, StatusCode: 429, ErrorKind: "too_many_requests", Error: "rate limited",
			Input: 10, Output: 5, OutputEstimated: true, DurationMS: 500, ModelMS: 250,
		},
	})
}

func routerWithCalls(t *testing.T, calls []valueobject.ModelCall) *gin.Engine {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repomodelcall.New(db)
	for _, c := range calls {
		if err := repo.Record(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), apptelemetry.New(apptelemetry.Options{Calls: repo, Convs: &fakeConvs{titles: map[string]string{"room-a": "First room"}}}))
	return r
}

func do(t *testing.T, r *gin.Engine, path string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestUsageHappyPath(t *testing.T) {
	r := router(t)
	code, body := do(t, r, "/api/telemetry/usage?range=7d")
	if code != 200 {
		t.Fatalf("usage = %d %v", code, body)
	}
	if body["range"] != "7d" || body["bucket"] != "day" || body["zone"] == "" || body["zone"] == nil {
		t.Fatalf("window fields: %v %v %v %v", body["range"], body["bucket"], body["zone"], body["from"])
	}
	fromS, _ := body["from"].(string)
	if !strings.Contains(fromS, "T") {
		t.Fatalf("from not RFC3339: %v", body["from"])
	}
	buckets, _ := body["buckets"].([]any)
	if len(buckets) < 7 {
		t.Fatalf("buckets = %v, want the week's day starts plus the current partial day", buckets)
	}
	totals, _ := body["totals"].(map[string]any)
	if totals["requests"] != float64(2) || totals["failed"] != float64(1) {
		t.Fatalf("totals: %v", totals)
	}
	if totals["input"] != float64(110) || totals["cacheRead"] != float64(900) || totals["output"] != float64(55) {
		t.Fatalf("token totals: %v", totals)
	}
	if totals["costUsd"] != 0.42 || totals["pricedRequests"] != float64(1) {
		t.Fatalf("cost: %v priced %v", totals["costUsd"], totals["pricedRequests"])
	}
	if totals["estimatedRequests"] != float64(0) {
		t.Fatalf("estimatedRequests = %v, want 0", totals["estimatedRequests"])
	}
	if totals["avgDurationMs"] != float64(1250) || totals["avgTtftMs"] != float64(400) {
		t.Fatalf("averages: %v", totals)
	}
	prev, _ := body["previous"].(map[string]any)
	if prev["requests"] != float64(0) || prev["costUsd"] != nil {
		t.Fatalf("previous must be zero with null cost: %v", prev)
	}
	models, _ := body["models"].([]any)
	if len(models) != 2 {
		t.Fatalf("models = %v", models)
	}
	first := models[0].(map[string]any)
	if first["model"] != "m1" || first["costUsd"] != 0.42 {
		t.Fatalf("first model: %v", first)
	}
	second := models[1].(map[string]any)
	if second["runtime"] != "agent" || second["costUsd"] != nil {
		t.Fatalf("agent model cost must be null: %v", second)
	}
	purposes, _ := body["purposes"].([]any)
	if len(purposes) != 1 || purposes[0].(map[string]any)["purpose"] != "turn" {
		t.Fatalf("purposes = %v", purposes)
	}
	threads, _ := body["threads"].([]any)
	if len(threads) != 2 {
		t.Fatalf("threads = %v", threads)
	}
	th0 := threads[0].(map[string]any)
	if th0["conversationId"] != "room-a" || th0["title"] != "First room" || th0["deleted"] != false {
		t.Fatalf("thread 0: %v", th0)
	}
	th1 := threads[1].(map[string]any)
	if th1["conversationId"] != "room-gone" || th1["title"] != "" || th1["deleted"] != true {
		t.Fatalf("thread 1: %v", th1)
	}
	series, _ := body["series"].([]any)
	if len(series) == 0 {
		t.Fatalf("series empty: %v", body["series"])
	}
}

func TestCallsHappyPathAndNext(t *testing.T) {
	r := router(t)
	code, body := do(t, r, "/api/telemetry/calls?range=7d&limit=1")
	if code != 200 {
		t.Fatalf("calls = %d %v", code, body)
	}
	calls, _ := body["calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("page = %v", calls)
	}
	row := calls[0].(map[string]any)
	// Newest first: the failed agent call.
	if row["runtime"] != "agent" || row["failed"] != true || row["errorKind"] != "too_many_requests" || row["costUsd"] != nil {
		t.Fatalf("newest row: %v", row)
	}
	if row["outputEstimated"] != true || row["modelMs"] != float64(250) {
		t.Fatalf("agent telemetry fields: %v", row)
	}
	if row["costEstimated"] != false {
		t.Fatalf("costEstimated = %v, want false", row["costEstimated"])
	}
	if row["deleted"] != true || row["title"] != "" {
		t.Fatalf("deleted room row: %v", row)
	}
	next, ok := body["next"].(float64)
	if !ok || next < 2 {
		t.Fatalf("full page next = %v, want the last row id", body["next"])
	}
	// Second page through the cursor: the harness call, cost as number.
	code, body = do(t, r, "/api/telemetry/calls?range=7d&limit=1&before="+jsonNumber(next))
	if code != 200 {
		t.Fatalf("page2 = %d %v", code, body)
	}
	calls, _ = body["calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("page2 = %v", calls)
	}
	row = calls[0].(map[string]any)
	if row["runtimeId"] != "prov-1" || row["costUsd"] != 0.42 || row["title"] != "First room" || row["deleted"] != false {
		t.Fatalf("page2 row: %v", row)
	}
	if row["finishReason"] != "stop" || row["ttftMs"] != float64(400) || row["toolSchemaBytes"] != float64(128) {
		t.Fatalf("page2 shape: %v", row)
	}
	// Page 2 came back full (1 of 1), so next names its last row; the
	// page after it is empty with a null next.
	if body["next"] == nil {
		t.Fatalf("full page2 next = nil, want the last row id")
	}
	code, body = do(t, r, "/api/telemetry/calls?range=7d&limit=1&before="+jsonNumber(body["next"].(float64)))
	if code != 200 {
		t.Fatalf("page3 = %d %v", code, body)
	}
	if calls, _ = body["calls"].([]any); len(calls) != 0 {
		t.Fatalf("page3 calls = %v, want empty", calls)
	}
	if body["next"] != nil {
		t.Fatalf("empty page next = %v, want null", body["next"])
	}
	if raw := body["calls"]; raw == nil {
		t.Fatalf("calls must be [] not null")
	}
	// Status filter: only the failed call.
	code, body = do(t, r, "/api/telemetry/calls?range=7d&status=error")
	if code != 200 {
		t.Fatalf("status filter = %d %v", code, body)
	}
	calls, _ = body["calls"].([]any)
	if len(calls) != 1 || calls[0].(map[string]any)["failed"] != true {
		t.Fatalf("status=error page = %v", calls)
	}
	// Runtime filter on usage.
	code, body = do(t, r, "/api/telemetry/usage?range=24h&runtime=agent")
	if code != 200 {
		t.Fatalf("usage filter = %d %v", code, body)
	}
	totals, _ := body["totals"].(map[string]any)
	if totals["requests"] != float64(1) || body["bucket"] != "hour" {
		t.Fatalf("agent-only 24h totals: %v bucket %v", totals, body["bucket"])
	}
}

// capRouter seeds 60 model groups, token totals 1..60 — enough to fold
// past the report's 50-group cap.
func capRouter(t *testing.T) *gin.Engine {
	t.Helper()
	now := time.Now()
	calls := make([]valueobject.ModelCall, 0, 60)
	for i := range 60 {
		calls = append(calls, valueobject.ModelCall{
			At: now.Add(-time.Hour), ConversationID: "room-cap",
			Runtime: enum.RuntimeHarness, RuntimeID: "prov-cap",
			Model: fmt.Sprintf("cap-%02d", i), Purpose: enum.CallPurposeTurn,
			Input: i + 1,
		})
	}
	return routerWithCalls(t, calls)
}

func TestUsageModelsCapJSON(t *testing.T) {
	r := capRouter(t)
	code, body := do(t, r, "/api/telemetry/usage?range=7d")
	if code != 200 {
		t.Fatalf("usage = %d %v", code, body)
	}
	models, _ := body["models"].([]any)
	if len(models) != 50 {
		t.Fatalf("models = %d, want 50", len(models))
	}
	if got := models[0].(map[string]any)["model"]; got != "cap-59" {
		t.Fatalf("largest group first = %v, want cap-59", got)
	}
	other, ok := body["modelsOther"].(map[string]any)
	if !ok {
		t.Fatalf("modelsOther missing: %v", body["modelsOther"])
	}
	if other["count"] != float64(10) {
		t.Fatalf("modelsOther.count = %v, want 10", other["count"])
	}
	// The folded ten carry input tokens 1..10.
	if other["input"] != float64(55) {
		t.Fatalf("modelsOther.input = %v, want 55", other["input"])
	}
}

func TestUsageModelsPageJSON(t *testing.T) {
	r := capRouter(t)
	code, body := do(t, r, "/api/telemetry/usage/models?range=7d")
	if code != 200 {
		t.Fatalf("models page = %d %v", code, body)
	}
	if body["total"] != float64(60) || body["offset"] != float64(0) || body["limit"] != float64(50) {
		t.Fatalf("page meta: %v", body)
	}
	data, _ := body["data"].([]any)
	if len(data) != 50 {
		t.Fatalf("data = %d, want the default page of 50", len(data))
	}
	if got := data[0].(map[string]any)["model"]; got != "cap-59" {
		t.Fatalf("first row = %v, want cap-59", got)
	}
	// q filters on model id and provider name; limit above 200 clamps.
	code, body = do(t, r, "/api/telemetry/usage/models?range=7d&q=cap-5&limit=500")
	if code != 200 {
		t.Fatalf("q page = %d %v", code, body)
	}
	if body["total"] != float64(10) || body["limit"] != float64(200) {
		t.Fatalf("q page meta: %v", body)
	}
	data, _ = body["data"].([]any)
	if len(data) != 10 {
		t.Fatalf("q data = %d, want the ten cap-5x models", len(data))
	}
	// offset pages past the first page.
	code, body = do(t, r, "/api/telemetry/usage/models?range=7d&offset=59&limit=50")
	if code != 200 {
		t.Fatalf("offset page = %d %v", code, body)
	}
	data, _ = body["data"].([]any)
	if body["total"] != float64(60) || len(data) != 1 {
		t.Fatalf("last page = %v rows %v", body["total"], len(data))
	}
}

// An estimated cost rides the same fields: costUsd carries the number and
// costEstimated/estimatedRequests mark it as an estimate.
func TestEstimatedCostJSON(t *testing.T) {
	cost := 0.11
	r := routerWithCalls(t, []valueobject.ModelCall{{
		At: time.Now().Add(-time.Hour), ConversationID: "room-a",
		Runtime: enum.RuntimeHarness, RuntimeID: "prov-1", Model: "m1", Purpose: enum.CallPurposeTurn,
		Input: 10, Output: 5, CostUSD: &cost, CostEstimated: true,
	}})
	code, body := do(t, r, "/api/telemetry/usage?range=7d")
	if code != 200 {
		t.Fatalf("usage = %d %v", code, body)
	}
	totals, _ := body["totals"].(map[string]any)
	if totals["estimatedRequests"] != float64(1) || totals["pricedRequests"] != float64(1) {
		t.Fatalf("totals: %v", totals)
	}
	code, body = do(t, r, "/api/telemetry/calls?range=7d")
	if code != 200 {
		t.Fatalf("calls = %d %v", code, body)
	}
	calls, _ := body["calls"].([]any)
	row := calls[0].(map[string]any)
	if row["costEstimated"] != true || row["costUsd"] != 0.11 {
		t.Fatalf("call row: %v", row)
	}
}

// Service rides every model identity on the wire: the same provider id
// and model recorded under two services stays two model groups, two
// series rows, and two filterable call sets — and the optional service
// param narrows each endpoint to the one captured value.
func TestServiceJSONAndFilter(t *testing.T) {
	now := time.Now()
	newCall := func(service enum.ProviderService, input int) valueobject.ModelCall {
		return valueobject.ModelCall{
			At: now.Add(-time.Hour), ConversationID: "room-a",
			Runtime: enum.RuntimeHarness, RuntimeID: "prov-1", Model: "gpt-test",
			Service: service, Purpose: enum.CallPurposeTurn, Input: input, Output: 5,
		}
	}
	r := routerWithCalls(t, []valueobject.ModelCall{
		newCall(enum.ServiceChatGPTPlan, 20),
		newCall(enum.ServiceOpenAIAPI, 10),
		newCall("", 30), // zero service: the write normalizes to unknown
	})

	code, body := do(t, r, "/api/telemetry/usage?range=7d")
	if code != 200 {
		t.Fatalf("usage = %d %v", code, body)
	}
	models, _ := body["models"].([]any)
	if len(models) != 3 {
		t.Fatalf("models = %v, want the three service-split groups", models)
	}
	services := map[string]float64{}
	for _, m := range models {
		row := m.(map[string]any)
		services[row["service"].(string)] = row["input"].(float64)
	}
	if services["chatgpt_plan"] != 20 || services["openai_api"] != 10 || services["unknown"] != 30 {
		t.Fatalf("model services = %v", services)
	}
	series, _ := body["series"].([]any)
	seriesServices := map[string]bool{}
	for _, s := range series {
		row := s.(map[string]any)
		if row["model"] == "gpt-test" {
			seriesServices[row["service"].(string)] = true
		}
	}
	for _, want := range []string{"chatgpt_plan", "openai_api", "unknown"} {
		if !seriesServices[want] {
			t.Fatalf("series services = %v, missing %s", seriesServices, want)
		}
	}

	// The filter narrows usage totals, the breakdown, and the calls list.
	code, body = do(t, r, "/api/telemetry/usage?range=7d&runtimeId=prov-1&service=chatgpt_plan")
	if code != 200 {
		t.Fatalf("filtered usage = %d %v", code, body)
	}
	totals, _ := body["totals"].(map[string]any)
	if totals["requests"] != float64(1) || totals["input"] != float64(20) {
		t.Fatalf("plan-filtered totals = %v", totals)
	}
	models, _ = body["models"].([]any)
	if len(models) != 1 || models[0].(map[string]any)["service"] != "chatgpt_plan" {
		t.Fatalf("plan-filtered models = %v", models)
	}

	code, body = do(t, r, "/api/telemetry/calls?range=7d&service=openai_api")
	if code != 200 {
		t.Fatalf("filtered calls = %d %v", code, body)
	}
	calls, _ := body["calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("service-filtered calls = %v, want 1", calls)
	}
	row := calls[0].(map[string]any)
	if row["service"] != "openai_api" || row["input"] != float64(10) {
		t.Fatalf("filtered call row = %v", row)
	}

	// Every call record names its captured service — unknown included.
	code, body = do(t, r, "/api/telemetry/calls?range=7d&limit=50")
	if code != 200 {
		t.Fatalf("calls = %d %v", code, body)
	}
	calls, _ = body["calls"].([]any)
	if len(calls) != 3 {
		t.Fatalf("calls = %v, want 3", calls)
	}
	seen := map[string]bool{}
	for _, c := range calls {
		seen[c.(map[string]any)["service"].(string)] = true
	}
	for _, want := range []string{"chatgpt_plan", "openai_api", "unknown"} {
		if !seen[want] {
			t.Fatalf("call services = %v, missing %s", seen, want)
		}
	}
}

func jsonNumber(f float64) string {
	return strconv.FormatInt(int64(f), 10)
}

func TestBadParamsAre400(t *testing.T) {
	r := router(t)
	for _, path := range []string{
		"/api/telemetry/usage?range=1y",
		"/api/telemetry/usage?runtime=studio",
		"/api/telemetry/usage?purpose=nope",
		"/api/telemetry/calls?range=week",
		"/api/telemetry/calls?status=maybe",
		"/api/telemetry/calls?before=-1",
		"/api/telemetry/calls?before=abc",
		"/api/telemetry/calls?limit=0",
		"/api/telemetry/calls?limit=-2",
		"/api/telemetry/calls?limit=1.5",
		"/api/telemetry/calls?runtime=HARNESS",
		"/api/telemetry/usage?service=bogus",
		"/api/telemetry/usage?service=OpenAI%20API",
		"/api/telemetry/calls?service=plan",
		"/api/telemetry/usage/models?range=1y",
		"/api/telemetry/usage/models?offset=-1",
		"/api/telemetry/usage/models?offset=abc",
		"/api/telemetry/usage/models?limit=0",
		"/api/telemetry/usage/models?limit=-2",
		"/api/telemetry/usage/models?limit=abc",
	} {
		code, body := do(t, r, path)
		if code != 400 {
			t.Errorf("%s = %d %v, want 400 problem+json", path, code, body)
		}
	}
}

func TestRawUsageJSONNullAndReportedZeroRoundTrip(t *testing.T) {
	zero, input := 0, 100
	r := routerWithCalls(t, []valueobject.ModelCall{
		{
			At: time.Now().Add(-time.Hour), ConversationID: "room-old",
			Runtime: enum.RuntimeHarness, RuntimeID: "prov-old", Model: "m-old", Purpose: enum.CallPurposeTurn,
			Input: 10, Output: 5,
		},
		{
			At: time.Now().Add(-time.Minute), ConversationID: "room-new",
			Runtime: enum.RuntimeHarness, RuntimeID: "prov-new", Model: "m-new", Purpose: enum.CallPurposeTurn,
			Input: 10, Output: 5,
			RawUsage: valueobject.RawTokenUsage{Input: &input, CacheRead: &zero, CacheWrite: &zero},
		},
	})
	code, body := do(t, r, "/api/telemetry/calls?range=7d")
	if code != 200 {
		t.Fatalf("calls = %d %v", code, body)
	}
	calls, _ := body["calls"].([]any)
	if len(calls) != 2 {
		t.Fatalf("calls = %v, want 2", calls)
	}
	newest := calls[0].(map[string]any)
	old := calls[1].(map[string]any)
	if newest["input"] != float64(10) || old["input"] != float64(10) {
		t.Fatalf("normalized input changed: new %v old %v", newest["input"], old["input"])
	}
	newRaw, _ := newest["rawUsage"].(map[string]any)
	if newRaw["input"] != float64(100) || newRaw["cacheRead"] != float64(0) || newRaw["cacheWrite"] != float64(0) {
		t.Fatalf("reported raw usage = %v", newRaw)
	}
	if newRaw["cacheCreationInput"] != nil || newRaw["output"] != nil || newRaw["total"] != nil {
		t.Fatalf("unreported raw fields must be null: %v", newRaw)
	}
	oldRaw, _ := old["rawUsage"].(map[string]any)
	for _, key := range []string{"input", "cacheRead", "cacheWrite", "cacheCreationInput", "output", "total"} {
		if v, ok := oldRaw[key]; !ok || v != nil {
			t.Fatalf("old row rawUsage.%s = %v present %v, want null", key, v, ok)
		}
	}
}
