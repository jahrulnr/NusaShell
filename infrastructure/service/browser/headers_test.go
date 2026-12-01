package browser

import (
	"reflect"
	"testing"

	"github.com/chromedp/cdproto/fetch"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func op(kind, name, value string) valueobject.BrowserHeaderOp {
	return valueobject.BrowserHeaderOp{Op: kind, Name: name, Value: value}
}

func TestApplyRequestHeaders(t *testing.T) {
	base := map[string]string{"X-Multi": "a", "cookie": "sid=1", "Accept": "*/*"}
	cases := []struct {
		name string
		ops  []valueobject.BrowserHeaderOp
		want map[string]string
	}{
		{"set adds a new header", []valueobject.BrowserHeaderOp{op("set", "X-Nusa", "one")},
			map[string]string{"X-Multi": "a", "cookie": "sid=1", "Accept": "*/*", "X-Nusa": "one"}},
		{"set replaces every case variant", []valueobject.BrowserHeaderOp{op("set", "x-multi", "b")},
			map[string]string{"x-multi": "b", "cookie": "sid=1", "Accept": "*/*"}},
		{"add joins with comma", []valueobject.BrowserHeaderOp{op("add", "X-MULTI", "b")},
			map[string]string{"X-Multi": "a, b", "cookie": "sid=1", "Accept": "*/*"}},
		{"add to Cookie joins with semicolon", []valueobject.BrowserHeaderOp{op("add", "Cookie", "t=2")},
			map[string]string{"X-Multi": "a", "cookie": "sid=1; t=2", "Accept": "*/*"}},
		{"add creates a missing header", []valueobject.BrowserHeaderOp{op("add", "X-New", "v")},
			map[string]string{"X-Multi": "a", "cookie": "sid=1", "Accept": "*/*", "X-New": "v"}},
		{"remove drops every variant", []valueobject.BrowserHeaderOp{op("remove", "x-Multi", "ignored")},
			map[string]string{"cookie": "sid=1", "Accept": "*/*"}},
		{"ops apply in order", []valueobject.BrowserHeaderOp{op("remove", "Accept", ""), op("set", "Accept", "text/plain")},
			map[string]string{"X-Multi": "a", "cookie": "sid=1", "Accept": "text/plain"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := applyRequestHeaders(base, tc.ops)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
	if base["X-Multi"] != "a" {
		t.Fatal("applyRequestHeaders must not modify its input")
	}
}

func TestApplyResponseHeaders(t *testing.T) {
	entry := func(n, v string) *fetch.HeaderEntry { return &fetch.HeaderEntry{Name: n, Value: v} }
	base := []*fetch.HeaderEntry{entry("Set-Cookie", "a=1"), entry("content-type", "text/html"), entry("Set-Cookie", "b=2")}
	cases := []struct {
		name string
		ops  []valueobject.BrowserHeaderOp
		want []*fetch.HeaderEntry
	}{
		{"set drops every entry of the name and appends one", []valueobject.BrowserHeaderOp{op("set", "set-cookie", "c=3")},
			[]*fetch.HeaderEntry{entry("content-type", "text/html"), entry("set-cookie", "c=3")}},
		{"add appends a second entry", []valueobject.BrowserHeaderOp{op("add", "Set-Cookie", "c=3")},
			[]*fetch.HeaderEntry{entry("Set-Cookie", "a=1"), entry("content-type", "text/html"), entry("Set-Cookie", "b=2"), entry("Set-Cookie", "c=3")}},
		{"remove drops every entry", []valueobject.BrowserHeaderOp{op("remove", "SET-COOKIE", "")},
			[]*fetch.HeaderEntry{entry("content-type", "text/html")}},
		{"set on a missing name appends", []valueobject.BrowserHeaderOp{op("set", "X-Resp", "yes")},
			[]*fetch.HeaderEntry{entry("Set-Cookie", "a=1"), entry("content-type", "text/html"), entry("Set-Cookie", "b=2"), entry("X-Resp", "yes")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := applyResponseHeaders(base, tc.ops)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", entries(got), entries(tc.want))
			}
		})
	}
	if len(base) != 3 {
		t.Fatal("applyResponseHeaders must not modify its input length")
	}
}

func entries(es []*fetch.HeaderEntry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Name+": "+e.Value)
	}
	return out
}

func TestHeaderOpsFor(t *testing.T) {
	rules, err := compileHeaderRules([]valueobject.BrowserHeaderRule{
		{BrowserHeaderOp: op("set", "X-All", "1")},
		{BrowserHeaderOp: op("set", "X-API", "2"), Pattern: "https://api.example/**"},
		{BrowserHeaderOp: op("set", "X-Off", "3"), Disabled: true},
		{BrowserHeaderOp: valueobject.BrowserHeaderOp{Op: "set", Name: "X-Resp", Value: "4", Response: true}, Pattern: "https://api.example/*"},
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
	if got := names(headerOpsFor(rules, "https://api.example/v1/x", false)); !reflect.DeepEqual(got, []string{"X-All", "X-API"}) {
		t.Fatalf("request ops for api = %v", got)
	}
	if got := names(headerOpsFor(rules, "https://other.test/", false)); !reflect.DeepEqual(got, []string{"X-All"}) {
		t.Fatalf("request ops for other = %v", got)
	}
	if got := names(headerOpsFor(rules, "https://api.example/v1/x", true)); len(got) != 0 {
		t.Fatalf("response ops for a deep path = %v, want none (* stops at /)", got)
	}
	if got := names(headerOpsFor(rules, "https://api.example/v1", true)); !reflect.DeepEqual(got, []string{"X-Resp"}) {
		t.Fatalf("response ops = %v", got)
	}
	if _, err := compileHeaderRules([]valueobject.BrowserHeaderRule{{BrowserHeaderOp: op("set", "X", "1"), Pattern: "[bad"}}); err != nil {
		t.Fatalf("a literal pattern must compile: %v", err)
	}
}

// Route header ops are a continue-or-delay affair: a fulfilled or aborted
// request has no request to change.
func TestRouteHeaderOpsNeedContinue(t *testing.T) {
	ops := []valueobject.BrowserHeaderOp{op("set", "X-Agent", "1")}
	if _, err := prepareRouteRule(RouteRule{Pattern: "https://a.test/**", Action: RouteFulfill, HeaderOps: ops}); err == nil {
		t.Fatal("fulfill with headerOps must be refused")
	}
	if _, err := prepareRouteRule(RouteRule{Pattern: "https://a.test/**", Action: RouteDelay, DelayMS: 5, HeaderOps: ops}); err != nil {
		t.Fatalf("delay with headerOps: %v", err)
	}
	if _, err := prepareRouteRule(RouteRule{Pattern: "https://a.test/**", Action: RouteContinue,
		HeaderOps: []valueobject.BrowserHeaderOp{op("set", "Bad Name", "1")}}); err == nil {
		t.Fatal("an invalid header op must be refused")
	}
}
