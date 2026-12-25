package service

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func routeOp(kind, name, value string) valueobject.BrowserHeaderOp {
	return valueobject.BrowserHeaderOp{Op: kind, Name: name, Value: value}
}

func headerEntry(n, v string) HeaderEntry { return HeaderEntry{Name: n, Value: v} }

func TestApplyRequestHeaders(t *testing.T) {
	base := map[string]string{"X-Multi": "a", "cookie": "sid=1", "Accept": "*/*"}
	cases := []struct {
		name string
		ops  []valueobject.BrowserHeaderOp
		want map[string]string
	}{
		{"set adds a new header", []valueobject.BrowserHeaderOp{routeOp("set", "X-Nusa", "one")},
			map[string]string{"X-Multi": "a", "cookie": "sid=1", "Accept": "*/*", "X-Nusa": "one"}},
		{"set replaces every case variant", []valueobject.BrowserHeaderOp{routeOp("set", "x-multi", "b")},
			map[string]string{"x-multi": "b", "cookie": "sid=1", "Accept": "*/*"}},
		{"add joins with comma", []valueobject.BrowserHeaderOp{routeOp("add", "X-MULTI", "b")},
			map[string]string{"X-Multi": "a, b", "cookie": "sid=1", "Accept": "*/*"}},
		{"add to Cookie joins with semicolon", []valueobject.BrowserHeaderOp{routeOp("add", "Cookie", "t=2")},
			map[string]string{"X-Multi": "a", "cookie": "sid=1; t=2", "Accept": "*/*"}},
		{"add creates a missing header", []valueobject.BrowserHeaderOp{routeOp("add", "X-New", "v")},
			map[string]string{"X-Multi": "a", "cookie": "sid=1", "Accept": "*/*", "X-New": "v"}},
		{"remove drops every variant", []valueobject.BrowserHeaderOp{routeOp("remove", "x-Multi", "ignored")},
			map[string]string{"cookie": "sid=1", "Accept": "*/*"}},
		{"ops apply in order", []valueobject.BrowserHeaderOp{routeOp("remove", "Accept", ""), routeOp("set", "Accept", "text/plain")},
			map[string]string{"X-Multi": "a", "cookie": "sid=1", "Accept": "text/plain"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ApplyRequestHeaders(base, tc.ops)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	if base["X-Multi"] != "a" {
		t.Fatal("ApplyRequestHeaders must not modify its input")
	}
}

func TestApplyResponseHeaders(t *testing.T) {
	base := []HeaderEntry{headerEntry("Set-Cookie", "a=1"), headerEntry("content-type", "text/html"), headerEntry("Set-Cookie", "b=2")}
	cases := []struct {
		name string
		ops  []valueobject.BrowserHeaderOp
		want []HeaderEntry
	}{
		{"set drops every entry of the name and appends one", []valueobject.BrowserHeaderOp{routeOp("set", "set-cookie", "c=3")},
			[]HeaderEntry{headerEntry("content-type", "text/html"), headerEntry("set-cookie", "c=3")}},
		{"add appends a second entry", []valueobject.BrowserHeaderOp{routeOp("add", "Set-Cookie", "c=3")},
			[]HeaderEntry{headerEntry("Set-Cookie", "a=1"), headerEntry("content-type", "text/html"), headerEntry("Set-Cookie", "b=2"), headerEntry("Set-Cookie", "c=3")}},
		{"remove drops every entry", []valueobject.BrowserHeaderOp{routeOp("remove", "SET-COOKIE", "")},
			[]HeaderEntry{headerEntry("content-type", "text/html")}},
		{"set on a missing name appends", []valueobject.BrowserHeaderOp{routeOp("set", "X-Resp", "yes")},
			[]HeaderEntry{headerEntry("Set-Cookie", "a=1"), headerEntry("content-type", "text/html"), headerEntry("Set-Cookie", "b=2"), headerEntry("X-Resp", "yes")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ApplyResponseHeaders(base, tc.ops)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	if len(base) != 3 {
		t.Fatal("ApplyResponseHeaders must not modify its input length")
	}
}

func TestHeaderOpsFor(t *testing.T) {
	rules, err := CompileRouteHeaderRules([]valueobject.BrowserHeaderRule{
		{BrowserHeaderOp: routeOp("set", "X-All", "1")},
		{BrowserHeaderOp: routeOp("set", "X-API", "2"), Pattern: "https://api.example/**"},
		{BrowserHeaderOp: routeOp("set", "X-Off", "3"), Disabled: true},
		{Op: "set", Name: "X-Resp", Value: "4", Response: true, Pattern: "https://api.example/*"},
	})
	if err != nil {
		t.Fatal(err)
	}
	names := func(ops []valueobject.BrowserHeaderOp) []string {
		var out []string
		for _, o := range ops {
			out = append(out, o.Name)
		}
		return out
	}
	if got := names(HeaderOpsFor(rules, "https://api.example/v1/x", false)); !reflect.DeepEqual(got, []string{"X-All", "X-API"}) {
		t.Fatalf("request ops for api = %v", got)
	}
	if got := names(HeaderOpsFor(rules, "https://other.test/", false)); !reflect.DeepEqual(got, []string{"X-All"}) {
		t.Fatalf("request ops for other = %v", got)
	}
	if got := names(HeaderOpsFor(rules, "https://api.example/v1/x", true)); len(got) != 0 {
		t.Fatalf("response ops for a deep path = %v, want none (* stops at /)", got)
	}
	if got := names(HeaderOpsFor(rules, "https://api.example/v1", true)); !reflect.DeepEqual(got, []string{"X-Resp"}) {
		t.Fatalf("response ops = %v", got)
	}
	if _, err := CompileRouteHeaderRules([]valueobject.BrowserHeaderRule{{BrowserHeaderOp: routeOp("set", "X", "1"), Pattern: "[bad"}}); err != nil {
		t.Fatalf("a literal pattern must compile: %v", err)
	}
}

// Route header ops are a continue-or-delay affair: a fulfilled or aborted
// request has no request to change.
func TestRouteHeaderOpsNeedContinue(t *testing.T) {
	ops := []valueobject.BrowserHeaderOp{routeOp("set", "X-Agent", "1")}
	if _, err := NewRouteEntry(BrowserRouteRule{Pattern: "https://a.test/**", Action: RouteFulfill, HeaderOps: ops}); err == nil {
		t.Fatal("fulfill with headerOps must be refused")
	}
	if _, err := NewRouteEntry(BrowserRouteRule{Pattern: "https://a.test/**", Action: RouteDelay, DelayMS: 5, HeaderOps: ops}); err != nil {
		t.Fatalf("delay with headerOps: %v", err)
	}
	if _, err := NewRouteEntry(BrowserRouteRule{Pattern: "https://a.test/**", Action: RouteContinue,
		HeaderOps: []valueobject.BrowserHeaderOp{routeOp("set", "Bad Name", "1")}}); err == nil {
		t.Fatal("an invalid header op must be refused")
	}
}

func TestNewRouteEntryNormalizes(t *testing.T) {
	e, err := NewRouteEntry(BrowserRouteRule{
		Pattern: "https://a.test/**", Action: " FULFILL ", Method: " get ",
		ResourceType: "xhr", Status: 0, Body: `{"ok":true}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.Method != "GET" || e.ResourceType != "XHR" || e.Action != RouteFulfill || e.Status != 200 {
		t.Fatalf("normalized = %+v", e.BrowserRouteRule)
	}
	st := e.State()
	if st.Remaining != -1 || st.Hits != 0 || st.BodyBytes != len(`{"ok":true}`) {
		t.Fatalf("state = %+v", st)
	}
}

func TestNewRouteEntryRefuses(t *testing.T) {
	cases := []struct {
		name string
		rule BrowserRouteRule
		want string
	}{
		{"empty pattern", BrowserRouteRule{Action: RouteContinue}, "pattern is required"},
		{"bad glob is fine", BrowserRouteRule{Pattern: "[", Action: RouteContinue}, ""}, // literal [ compiles as glob
		{"bad regex", BrowserRouteRule{Pattern: "[", Regex: true, Action: RouteContinue}, "invalid regular expression"},
		{"negative times", BrowserRouteRule{Pattern: "**", Action: RouteContinue, Times: -1}, "times must be 0 or positive"},
		{"bad method", BrowserRouteRule{Pattern: "**", Action: RouteContinue, Method: "G ET"}, "invalid method"},
		{"unknown resourceType", BrowserRouteRule{Pattern: "**", Action: RouteContinue, ResourceType: "widget"}, "unknown resourceType"},
		{"websocket resourceType", BrowserRouteRule{Pattern: "**", Action: RouteContinue, ResourceType: "websocket"}, "browser_route_ws"},
		{"bad status", BrowserRouteRule{Pattern: "**", Action: RouteFulfill, Status: 99}, "status must be 100-599"},
		{"bad action", BrowserRouteRule{Pattern: "**", Action: "redirect"}, "action must be fulfill, abort, delay, or continue"},
		{"bad errorReason", BrowserRouteRule{Pattern: "**", Action: RouteAbort, ErrorReason: "bogus"}, "unknown errorReason"},
		{"zero delay", BrowserRouteRule{Pattern: "**", Action: RouteDelay, DelayMS: 0}, "delayMs must be positive"},
		{"huge delay", BrowserRouteRule{Pattern: "**", Action: RouteDelay, DelayMS: 31000}, "delayMs must not exceed 30000"},
		{"relative target", BrowserRouteRule{Pattern: "**", Action: RouteContinue, TargetURL: "/x"}, "targetUrl must be absolute"},
		{"bad target scheme", BrowserRouteRule{Pattern: "**", Action: RouteContinue, TargetURL: "ftp://x/"}, "targetUrl scheme must be http, https, ws, or wss"},
		{"bad base64", BrowserRouteRule{Pattern: "**", Action: RouteFulfill, BodyBase64: true, Body: "!!!"}, "bodyBase64 is not valid base64"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewRouteEntry(tc.rule)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("must compile: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
			if !strings.HasPrefix(err.Error(), "invalid route") {
				t.Fatalf("err = %q, want the invalid-route prefix", err)
			}
		})
	}
}

// MatchRoute is first-match-wins in insertion order; a spent times budget
// stops matching while the rule stays listed, and hits count matches.
func TestMatchRouteTimesAndOrder(t *testing.T) {
	first, err := NewRouteEntry(BrowserRouteRule{Pattern: "https://a.test/**", Action: RouteAbort, Times: 1})
	if err != nil {
		t.Fatal(err)
	}
	first.ID = "rt_1"
	second, err := NewRouteEntry(BrowserRouteRule{Pattern: "https://a.test/**", Action: RouteContinue, Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	second.ID = "rt_2"
	rules := []*RouteEntry{first, second}
	req := RouteRequest{Method: "GET", ResourceType: "Document", URL: "https://a.test/page"}

	if got := MatchRoute(rules, req); got == nil || got.ID != "rt_1" {
		t.Fatalf("first match = %+v", got)
	}
	if got := MatchRoute(rules, req); got == nil || got.ID != "rt_2" {
		t.Fatalf("after times spent, second rule must match = %+v", got)
	}
	if st := rules[0].State(); st.Remaining != 0 || st.Hits != 1 {
		t.Fatalf("spent rule state = %+v", st)
	}
	// Unlimited rule keeps matching.
	if got := MatchRoute(rules, req); got == nil || got.ID != "rt_2" {
		t.Fatalf("unlimited rule must keep matching = %+v", got)
	}
	if st := rules[1].State(); st.Remaining != -1 || st.Hits != 2 {
		t.Fatalf("unlimited rule state = %+v", st)
	}
	// Method and resourceType gates.
	if got := MatchRoute(rules, RouteRequest{Method: "POST", ResourceType: "Document", URL: "https://a.test/page"}); got != nil {
		t.Fatalf("method mismatch must not match = %+v", got)
	}
}

func TestNeedsFetch(t *testing.T) {
	respOp := valueobject.BrowserHeaderOp{Op: "set", Name: "X", Value: "1", Response: true}
	reqOp := valueobject.BrowserHeaderOp{Op: "set", Name: "X", Value: "1"}
	entry := func(ops ...valueobject.BrowserHeaderOp) *RouteEntry {
		return &RouteEntry{BrowserRouteRule: BrowserRouteRule{HeaderOps: ops}}
	}
	cases := []struct {
		name          string
		routes        []*RouteEntry
		profile       []RouteHeaderRule
		wantFetch     bool
		wantRespStage bool
	}{
		{"nothing", nil, nil, false, false},
		{"route only", []*RouteEntry{entry(reqOp)}, nil, true, false},
		{"route response op", []*RouteEntry{entry(respOp)}, nil, true, true},
		{"profile request op", nil, []RouteHeaderRule{{Op: reqOp}}, true, false},
		{"profile response op", nil, []RouteHeaderRule{{Op: respOp}}, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, resp := NeedsFetch(tc.routes, tc.profile)
			if want != tc.wantFetch || resp != tc.wantRespStage {
				t.Fatalf("NeedsFetch = %v,%v want %v,%v", want, resp, tc.wantFetch, tc.wantRespStage)
			}
		})
	}
}

func TestDecideRouteResponseStage(t *testing.T) {
	pause := RoutePause{
		Request:         &RouteRequest{Method: "GET", URL: "https://a.test/x", Headers: map[string]string{}},
		ResponseStatus:  200,
		ResponseHeaders: []HeaderEntry{headerEntry("content-type", "text/html"), headerEntry("set-cookie", "a=1")},
	}
	// No ops: the response continues untouched.
	d := DecideRoute(pause, nil, nil, nil)
	if d.Action != RouteActionContinueResponse || d.ApplyResponse {
		t.Fatalf("plain response decision = %+v", d)
	}
	// An error-reason response goes on as it is even with ops.
	errPause := pause
	errPause.ResponseError = "Failed"
	d = DecideRoute(errPause, nil, []RouteHeaderRule{{Op: valueobject.BrowserHeaderOp{Op: "set", Name: "X", Value: "1", Response: true}}}, nil)
	if d.ApplyResponse {
		t.Fatalf("error response must not take ops = %+v", d)
	}
	// Profile response op applies: status and transformed headers go back.
	profile := []RouteHeaderRule{{Op: valueobject.BrowserHeaderOp{Op: "set", Name: "set-cookie", Value: "b=2", Response: true}}}
	d = DecideRoute(pause, nil, profile, nil)
	if d.Action != RouteActionContinueResponse || !d.ApplyResponse || d.ResponseStatus != 200 {
		t.Fatalf("response decision = %+v", d)
	}
	want := []HeaderEntry{headerEntry("content-type", "text/html"), headerEntry("set-cookie", "b=2")}
	if !reflect.DeepEqual(d.ResponseHeaders, want) {
		t.Fatalf("response headers = %v, want %v", d.ResponseHeaders, want)
	}
	// Stashed route ops join after the profile's.
	routeOps := []valueobject.BrowserHeaderOp{{Op: "add", Name: "X-Extra", Value: "v", Response: true}}
	d = DecideRoute(pause, nil, nil, routeOps)
	if !d.ApplyResponse || len(d.ResponseHeaders) != 3 || d.ResponseHeaders[2] != headerEntry("X-Extra", "v") {
		t.Fatalf("route response ops = %+v", d)
	}
}

func TestDecideRouteRequestStage(t *testing.T) {
	req := &RouteRequest{Method: "GET", ResourceType: "XHR", URL: "https://a.test/api", Headers: map[string]string{"Accept": "*/*"}}
	pause := RoutePause{Request: req}

	// No request: plain continue, nothing else.
	if d := DecideRoute(RoutePause{}, nil, nil, nil); d.Action != RouteActionContinue || d.SendHeaders {
		t.Fatalf("nil request decision = %+v", d)
	}
	// No rule: profile request ops still apply.
	profile := []RouteHeaderRule{{Op: routeOp("set", "X-Profile", "1")}}
	d := DecideRoute(pause, nil, profile, nil)
	if d.Action != RouteActionContinue || !d.SendHeaders {
		t.Fatalf("profile-op continue = %+v", d)
	}
	if len(d.RequestHeaders) != 2 || d.RequestHeaders[0] != headerEntry("Accept", "*/*") || d.RequestHeaders[1] != headerEntry("X-Profile", "1") {
		t.Fatalf("request headers = %v", d.RequestHeaders)
	}

	fulfill, err := NewRouteEntry(BrowserRouteRule{Pattern: "https://a.test/**", Action: RouteFulfill, Body: `{"ok":true}`})
	if err != nil {
		t.Fatal(err)
	}
	d = DecideRoute(pause, fulfill, nil, nil)
	if d.Action != RouteActionFulfill || d.Status != 200 || string(d.Body) != `{"ok":true}` {
		t.Fatalf("fulfill decision = %+v", d)
	}
	var hasJSON bool
	for _, h := range d.ResponseHeaders {
		if h == headerEntry("Content-Type", "application/json") {
			hasJSON = true
		}
	}
	if !hasJSON {
		t.Fatalf("inferred content type missing: %v", d.ResponseHeaders)
	}

	abort, err := NewRouteEntry(BrowserRouteRule{Pattern: "https://a.test/**", Action: RouteAbort, ErrorReason: "BlockedByClient"})
	if err != nil {
		t.Fatal(err)
	}
	if d := DecideRoute(pause, abort, nil, nil); d.Action != RouteActionFail || d.ErrorReason != "blockedbyclient" {
		t.Fatalf("fail decision = %+v", d)
	}

	delay, err := NewRouteEntry(BrowserRouteRule{Pattern: "https://a.test/**", Action: RouteDelay, DelayMS: 250,
		TargetURL: "https://b.test/x",
		HeaderOps: []valueobject.BrowserHeaderOp{{Op: "set", Name: "X-Req", Value: "1"}, {Op: "set", Name: "X-Resp", Value: "2", Response: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	d = DecideRoute(pause, delay, nil, nil)
	if d.Action != RouteActionContinue || d.Delay != 250*time.Millisecond || d.URL != "https://b.test/x" {
		t.Fatalf("delay decision = %+v", d)
	}
	if !d.SendHeaders {
		t.Fatal("route request op must send headers")
	}
	if len(d.ResponseOps) != 1 || !d.ResponseOps[0].Response {
		t.Fatalf("response ops to stash = %v", d.ResponseOps)
	}
}
