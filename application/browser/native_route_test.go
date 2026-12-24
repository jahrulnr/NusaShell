package appbrowser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// nativeRoutePause builds one request-stage pause the way the bridge's
// fetch_wait reports it.
func nativeRoutePause(id, url string) dservice.NativeFetchPause {
	return dservice.NativeFetchPause{
		RequestID:    id,
		Stage:        "request",
		URL:          url,
		Method:       "GET",
		ResourceType: "XHR",
		Headers:      map[string]string{"Accept": "*/*"},
	}
}

// nativeRouteResponsePause builds the response-stage pause for the same
// request: the bridge gives it its own requestId but the same CDP id
// inside, which is what the response-ops stash correlates on.
func nativeRouteResponsePause(id, url string, status int) dservice.NativeFetchPause {
	p := nativeRoutePause(id, url)
	p.Stage = "response"
	p.ResponseStatus = status
	p.ResponseHeaders = []dservice.HeaderEntry{{Name: "Content-Type", Value: "text/plain"}}
	return p
}

// nativeRouteHeaderValue finds one header's value in an entry list —
// response headers keep duplicates, so a name can appear more than once.
func nativeRouteHeaderValue(entries []dservice.HeaderEntry, name string) (string, bool) {
	for _, e := range entries {
		if strings.EqualFold(e.Name, name) {
			return e.Value, true
		}
	}
	return "", false
}

// waitNative polls cond until it holds or the bound passes.
func waitNative(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// fetchAnswerFor returns the completed answer for one requestId, if any.
func fetchAnswerFor(log []fetchAnswerRecord, requestID string) (fetchAnswerRecord, bool) {
	for _, r := range log {
		if r.requestID == requestID {
			return r, true
		}
	}
	return fetchAnswerRecord{}, false
}

// openNativeRouteTab navigates the fixture's room to one tab and returns
// the fake and the tab id.
func openNativeRouteTab(t *testing.T, app *App, conn *connectorFake) (*nativeFake, string) {
	t.Helper()
	ctx := context.Background()
	nb := conn.live(t)
	if _, err := app.Navigate(ctx, "c1", "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	return nb, "tab-1"
}

// A fulfill rule answers the matching pause with the rule's status,
// headers, and body — once.
func TestNativeRouteFulfill(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, tabID := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	r, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/api/data", Action: "fulfill", Status: 201,
		Headers: map[string]string{"Content-Type": "text/plain", "X-Tag": "rt"},
		Body:    "hello-from-core",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !nb.called("FetchEnable") {
		t.Fatalf("route must arm Fetch, calls = %v", nb.calls)
	}
	var payload struct {
		Rule dservice.BrowserRouteState `json:"rule"`
	}
	if err := json.Unmarshal([]byte(r.Text), &payload); err != nil {
		t.Fatalf("route result text = %q: %v", r.Text, err)
	}
	if payload.Rule.ID == "" || payload.Rule.Action != "fulfill" {
		t.Fatalf("rule state = %+v", payload.Rule)
	}

	nb.pushFetch(tabID, nativeRoutePause("f1-1", "https://a.test/api/data"))
	waitNative(t, "the fulfill answer", func() bool {
		return len(nb.fetchAnswerLog()) == 1
	})
	got := nb.fetchAnswerLog()[0]
	if got.requestID != "f1-1" || got.answer.Action != "fulfill" {
		t.Fatalf("answer = %+v", got)
	}
	if got.answer.Status != 201 {
		t.Fatalf("status = %d, want 201", got.answer.Status)
	}
	if got.answer.Headers["Content-Type"] != "text/plain" || got.answer.Headers["X-Tag"] != "rt" {
		t.Fatalf("headers = %v", got.answer.Headers)
	}
	if got.answer.BodyBase64 != base64.StdEncoding.EncodeToString([]byte("hello-from-core")) {
		t.Fatalf("bodyBase64 = %q", got.answer.BodyBase64)
	}

	// A non-matching pause continues unchanged.
	nb.pushFetch(tabID, nativeRoutePause("f1-2", "https://a.test/other"))
	waitNative(t, "the continue answer", func() bool {
		return len(nb.fetchAnswerLog()) == 2
	})
	got = nb.fetchAnswerLog()[1]
	if got.requestID != "f1-2" || got.answer.Action != "continue" || got.answer.URL != "" {
		t.Fatalf("continue answer = %+v", got)
	}
	cf.assertQuiet(t)
}

// A times:1 rule spends its budget on the first match; the second
// identical pause falls through to a plain continue, and route_list
// reports the hit.
func TestNativeRouteTimes(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, tabID := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/once", Action: "fulfill", Body: "x", Times: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// Pushes are serialized: workers race like the chromedp pool's, so
	// which pause spends a times budget is arrival order, not answer
	// order.
	nb.pushFetch(tabID, nativeRoutePause("f2-1", "https://a.test/once"))
	waitNative(t, "the first answer", func() bool {
		return len(nb.fetchAnswerLog()) == 1
	})
	nb.pushFetch(tabID, nativeRoutePause("f2-2", "https://a.test/once"))
	waitNative(t, "both answers", func() bool {
		return len(nb.fetchAnswerLog()) == 2
	})
	first, _ := fetchAnswerFor(nb.fetchAnswerLog(), "f2-1")
	second, _ := fetchAnswerFor(nb.fetchAnswerLog(), "f2-2")
	if first.answer.Action != "fulfill" {
		t.Fatalf("first answer = %+v", first)
	}
	if second.answer.Action != "continue" {
		t.Fatalf("spent rule must fall through, answer = %+v", second)
	}

	listed, err := app.Routes(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Rules []dservice.BrowserRouteState `json:"rules"`
	}
	if err := json.Unmarshal([]byte(listed.Text), &payload); err != nil {
		t.Fatalf("route_list text = %q: %v", listed.Text, err)
	}
	if len(payload.Rules) != 1 || payload.Rules[0].Hits != 1 || payload.Rules[0].Remaining != 0 {
		t.Fatalf("rules = %+v", payload.Rules)
	}
	cf.assertQuiet(t)
}

// A delay rule's answer waits the delay: the pause is not answered
// before it elapses.
func TestNativeRouteDelay(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, tabID := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/slow", Action: "delay", DelayMS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	nb.pushFetch(tabID, nativeRoutePause("f3-1", "https://a.test/slow"))
	waitNative(t, "the delayed answer", func() bool {
		return len(nb.fetchAnswerLog()) == 1
	})
	if elapsed := time.Since(start); elapsed < 250*time.Millisecond {
		t.Fatalf("delay answered after %s, want ~300ms", elapsed)
	}
	got := nb.fetchAnswerLog()[0]
	if got.answer.Action != "continue" {
		t.Fatalf("delay answer = %+v", got)
	}
	cf.assertQuiet(t)
}

// A worker that cannot finish inside the disposition budget answers a
// plain continue first — the injected deadline stands in for the
// production constant.
func TestNativeRouteDispositionTimeout(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	app.routeDeadline = 80 * time.Millisecond
	nb, tabID := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/slow", Action: "delay", DelayMS: 30000,
	}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	nb.pushFetch(tabID, nativeRoutePause("f4-1", "https://a.test/slow"))
	waitNative(t, "the fallback continue", func() bool {
		return len(nb.fetchAnswerLog()) == 1
	})
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("fallback took %s — the 60s delay was not cut", elapsed)
	}
	got := nb.fetchAnswerLog()[0]
	if got.requestID != "f4-1" || got.answer.Action != "continue" || got.answer.URL != "" {
		t.Fatalf("fallback answer = %+v", got)
	}
	cf.assertQuiet(t)
}

// The disposition pool is routeConcurrency wide across the room: with
// every answer parked, a 17th pause waits for a slot.
func TestNativeRoutePoolCap(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, tabID := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/*", Action: "continue",
	}); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	nb.blockFetchAnswers(gate)
	defer nb.unblockFetchAnswers()
	for i := 0; i < dservice.RouteConcurrency+1; i++ {
		nb.pushFetch(tabID, nativeRoutePause("f5-"+string(rune('a'+i)), "https://a.test/x"+string(rune('a'+i))))
	}
	waitNative(t, "the pool to fill", func() bool {
		return nb.fetchInFlightNow() == dservice.RouteConcurrency
	})
	// Give the 17th worker a beat to (wrongly) start, then check.
	time.Sleep(50 * time.Millisecond)
	if got := nb.fetchInFlightNow(); got != dservice.RouteConcurrency {
		t.Fatalf("in-flight answers = %d, want %d", got, dservice.RouteConcurrency)
	}
	close(gate)
	nb.unblockFetchAnswers()
	waitNative(t, "all answers", func() bool {
		return len(nb.fetchAnswerLog()) == dservice.RouteConcurrency+1
	})
	if got := nb.fetchMaxSeen(); got > dservice.RouteConcurrency {
		t.Fatalf("max in-flight answers = %d, want <= %d", got, dservice.RouteConcurrency)
	}
	cf.assertQuiet(t)
}

// Past routePendingCap accepted dispositions the next pause is
// continued unchanged — the room's pending bound, mirroring the cap
// the domain constants share with the chromedp path.
func TestNativeRoutePendingCap(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, tabID := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/*", Action: "continue",
	}); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	nb.blockFetchAnswers(gate)
	defer func() {
		nb.unblockFetchAnswers()
		select {
		case <-gate:
		default:
			close(gate)
		}
	}()
	total := dservice.RoutePendingCap + 2
	for i := 0; i < total; i++ {
		nb.pushFetch(tabID, nativeRoutePause(
			"f6-x"+strconv.Itoa(i), "https://a.test/x"))
	}
	// The pump must deliver cap+1 pauses before the overflow continue;
	// the last two stay queued behind the parked pump.
	waitNative(t, "the overflow continue", func() bool {
		for _, c := range nb.callsOf("FetchAnswer") {
			args, ok := c.args.(struct {
				TabID     string
				RequestID string
				Answer    dservice.NativeFetchAnswer
			})
			if ok && args.RequestID == "f6-x"+strconv.Itoa(dservice.RoutePendingCap) {
				return args.Answer.Action == "continue"
			}
		}
		return false
	})
	close(gate)
	cf.assertQuiet(t)
}

// route_list and route_clear answer the same JSON shapes the chromedp
// session's tools return.
func TestNativeRouteListClearShapes(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, _ := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/a", Action: "fulfill", Body: "1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/b", Action: "continue",
	}); err != nil {
		t.Fatal(err)
	}

	listed, err := app.Routes(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	var listPayload struct {
		Rules          []dservice.BrowserRouteState   `json:"rules"`
		WebSocketRules []dservice.BrowserWSRouteState `json:"webSocketRules"`
		InitScripts    []dservice.BrowserInitScript   `json:"initScripts"`
	}
	if err := json.Unmarshal([]byte(listed.Text), &listPayload); err != nil {
		t.Fatalf("route_list text = %q: %v", listed.Text, err)
	}
	if listPayload.Rules == nil || listPayload.WebSocketRules == nil || listPayload.InitScripts == nil {
		t.Fatalf("route_list must carry all three lists: %s", listed.Text)
	}
	if len(listPayload.Rules) != 2 || listPayload.Rules[0].Pattern != "**/a" || listPayload.Rules[1].Pattern != "**/b" {
		t.Fatalf("rules = %+v", listPayload.Rules)
	}

	cleared, err := app.ClearRoutes(ctx, "c1", listPayload.Rules[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var clearPayload struct {
		Cleared int                          `json:"cleared"`
		Rules   []dservice.BrowserRouteState `json:"rules"`
	}
	if err := json.Unmarshal([]byte(cleared.Text), &clearPayload); err != nil {
		t.Fatalf("route_clear text = %q: %v", cleared.Text, err)
	}
	if clearPayload.Cleared != 1 || len(clearPayload.Rules) != 1 || clearPayload.Rules[0].Pattern != "**/b" {
		t.Fatalf("clear payload = %+v", clearPayload)
	}

	// One rule remains, so interception stays armed; clearing it
	// disarms Fetch on the live tab.
	if nb.called("FetchDisable") {
		t.Fatal("FetchDisable while a rule remains")
	}
	if _, err := app.ClearRoutes(ctx, "c1", ""); err != nil {
		t.Fatal(err)
	}
	waitNative(t, "FetchDisable", func() bool { return nb.called("FetchDisable") })
	cf.assertQuiet(t)
}

// ClearRoutes disarms every live tab of the room; a tab opened after
// the rules are gone never sees FetchEnable.
func TestNativeRouteClearDisablesEveryTab(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, _ := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/*", Action: "continue",
	}); err != nil {
		t.Fatal(err)
	}
	var enabled []string
	for _, c := range nb.callsOf("FetchEnable") {
		args := c.args.(struct {
			TabID         string
			ResponseStage bool
		})
		enabled = append(enabled, args.TabID)
	}
	if len(enabled) != 2 {
		t.Fatalf("FetchEnable tabs = %v, want both live tabs", enabled)
	}

	if _, err := app.ClearRoutes(ctx, "c1", ""); err != nil {
		t.Fatal(err)
	}
	waitNative(t, "two FetchDisable calls", func() bool {
		return nb.count("FetchDisable") == 2
	})

	nb.reset()
	if _, err := app.NewTab(ctx, "c1", "https://c.test/"); err != nil {
		t.Fatal(err)
	}
	if nb.called("FetchEnable") {
		t.Fatal("a tab opened with no rules must not arm Fetch")
	}
	cf.assertQuiet(t)
}

// A stale answer — the pause already gone bridge-side — is ignored and
// the pump keeps serving later pauses.
func TestNativeRouteStaleAnswer(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, tabID := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/*", Action: "continue",
	}); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	nb.blockFetchAnswers(gate)
	nb.pushFetch(tabID, nativeRoutePause("f7-1", "https://a.test/x"))
	waitNative(t, "the parked answer", func() bool {
		return nb.fetchInFlightNow() == 1
	})
	// The bridge expires the pause before Core's answer lands.
	nb.expireFetch(tabID, "f7-1")
	close(gate)
	nb.unblockFetchAnswers()
	waitNative(t, "the stale answer to complete", func() bool {
		return len(nb.fetchAnswerLog()) == 1
	})
	if _, ok := fetchAnswerFor(nb.fetchAnswerLog(), "f7-1"); !ok {
		t.Fatal("stale answer was not sent")
	}

	// The pump is unharmed: the next pause answers normally.
	nb.pushFetch(tabID, nativeRoutePause("f7-2", "https://a.test/y"))
	waitNative(t, "the follow-up answer", func() bool {
		return len(nb.fetchAnswerLog()) == 2
	})
	if _, ok := fetchAnswerFor(nb.fetchAnswerLog(), "f7-2"); !ok {
		t.Fatal("pump stopped after a stale answer")
	}
	cf.assertQuiet(t)
}

// Validation failures carry the same texts the chromedp path reports.
func TestNativeRouteValidation(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	_, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/x", Action: "explode",
	})
	if err == nil {
		t.Fatal("a bad action must be refused")
	}
	ae := appErr(t, err)
	if ae.StatusCode() != 400 || !strings.Contains(err.Error(), "invalid route: action must be fulfill, abort, delay, or continue") {
		t.Fatalf("bad action error = %v (status %d)", err, ae.StatusCode())
	}

	_, err = app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "[", Regex: true, Action: "abort",
	})
	if err == nil {
		t.Fatal("a bad regex must be refused")
	}
	ae = appErr(t, err)
	if ae.StatusCode() != 400 || !strings.Contains(err.Error(), "invalid route") {
		t.Fatalf("bad regex error = %v (status %d)", err, ae.StatusCode())
	}
	cf.assertQuiet(t)
}

// Releasing the lease cancels every route pump: no FetchWait goes out
// after the release.
func TestNativeRouteLeaseReleaseStopsPumps(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, _ := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/*", Action: "continue",
	}); err != nil {
		t.Fatal(err)
	}
	waitNative(t, "the pump to poll", func() bool {
		return nb.count("FetchWait") > 0
	})
	app.ReleaseNative(nativeTestToken)
	before := nb.count("FetchWait")
	time.Sleep(1200 * time.Millisecond)
	if got := nb.count("FetchWait"); got != before {
		t.Fatalf("FetchWait calls after release = %d, was %d — pump still polling", got, before)
	}
	cf.assertQuiet(t)
}

// Closing the tab cancels its pump while the room's other state lives.
func TestNativeRouteTabCloseStopsPump(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, tabID := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.NewTab(ctx, "c1", "https://b.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/*", Action: "continue",
	}); err != nil {
		t.Fatal(err)
	}
	waitNative(t, "both pumps", func() bool {
		return nb.count("FetchWait") >= 2
	})
	if err := app.CloseTab(ctx, "c1", tabID); err != nil {
		t.Fatal(err)
	}
	// Only the closed tab's pump may stop; the survivor keeps polling.
	closedWaits := 0
	for _, c := range nb.callsOf("FetchWait") {
		if args, ok := c.args.(struct {
			TabID     string
			TimeoutMs int
		}); ok && args.TabID == tabID {
			closedWaits++
		}
	}
	before := closedWaits
	time.Sleep(1200 * time.Millisecond)
	closedWaits = 0
	for _, c := range nb.callsOf("FetchWait") {
		if args, ok := c.args.(struct {
			TabID     string
			TimeoutMs int
		}); ok && args.TabID == tabID {
			closedWaits++
		}
	}
	if closedWaits != before {
		t.Fatalf("closed tab FetchWait = %d, was %d — pump still polling", closedWaits, before)
	}
	cf.assertQuiet(t)
}

// A continue rule's response headerOps ride the response stage: the
// request pause continues, and the response pause for the same request
// comes back continueResponse with the op applied.
func TestNativeRouteResponseStage(t *testing.T) {
	app, conn, cf, _ := nativeFixture(t)
	nb, tabID := openNativeRouteTab(t, app, conn)
	ctx := context.Background()

	if _, err := app.Route(ctx, "c1", dservice.BrowserRouteRule{
		Pattern: "**/api", Action: "continue",
		HeaderOps: []valueobject.BrowserHeaderOp{
			{Op: "set", Name: "X-Resp", Value: "yes", Response: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// The response stage must be armed.
	waitNative(t, "response-stage FetchEnable", func() bool {
		for _, c := range nb.callsOf("FetchEnable") {
			if args, ok := c.args.(struct {
				TabID         string
				ResponseStage bool
			}); ok && args.ResponseStage {
				return true
			}
		}
		return false
	})

	// The bridge ids differ per pause; the shared CDP id inside is what
	// correlates them (f<seq>-<cdp> shape — same "100" suffix).
	nb.pushFetch(tabID, nativeRoutePause("f8-100", "https://a.test/api"))
	waitNative(t, "the request answer", func() bool {
		return len(nb.fetchAnswerLog()) == 1
	})
	respPause := nativeRouteResponsePause("f9-100", "https://a.test/api", 200)
	respPause.ResponseHeaders = append(respPause.ResponseHeaders,
		dservice.HeaderEntry{Name: "Set-Cookie", Value: "a=1"},
		dservice.HeaderEntry{Name: "Set-Cookie", Value: strings.Repeat("b", 3000)})
	nb.pushFetch(tabID, respPause)
	waitNative(t, "the response answer", func() bool {
		return len(nb.fetchAnswerLog()) == 2
	})
	resp, _ := fetchAnswerFor(nb.fetchAnswerLog(), "f9-100")
	if resp.answer.Action != "continueResponse" {
		t.Fatalf("response answer = %+v", resp)
	}
	if v, ok := nativeRouteHeaderValue(resp.answer.ResponseHeaders, "X-Resp"); !ok || v != "yes" {
		t.Fatalf("response headers = %v", resp.answer.ResponseHeaders)
	}
	// Both Set-Cookie entries survive the answer, in order and whole.
	var cookies []string
	for _, e := range resp.answer.ResponseHeaders {
		if strings.EqualFold(e.Name, "Set-Cookie") {
			cookies = append(cookies, e.Value)
		}
	}
	if len(cookies) != 2 || cookies[0] != "a=1" || len(cookies[1]) != 3000 {
		t.Fatalf("Set-Cookie entries = %v", cookies)
	}
	cf.assertQuiet(t)
}

// expireFetch marks a delivered pause gone bridge-side, so its answer
// reports answered:false.
func (f *nativeFake) expireFetch(tabID, requestID string) {
	f.fetchMu.Lock()
	delete(f.fetchLive[tabID], requestID)
	f.fetchMu.Unlock()
}
