package toolweb

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/searchwire"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	networkpkg "github.com/jahrulnr/nusashell/infrastructure/service/network"
)

func stubDef(name string, out string, runErr error) searchwire.ToolDef {
	return searchwire.ToolDef{
		Name:        name,
		Description: "stub " + name,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`),
		Run: func(_ context.Context, args json.RawMessage) (json.RawMessage, error) {
			if runErr != nil {
				return nil, runErr
			}
			return json.RawMessage(out), nil
		},
	}
}

func TestNewPrefixesWebName(t *testing.T) {
	tool, err := New(stubDef("search", "{}", nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if tool.Schema().Name() != "web_search" {
		t.Fatalf("name = %q", tool.Schema().Name())
	}
	if !tool.Schema().CallableByAgent() {
		t.Fatal("expected agent-callable schema")
	}
}

func TestExecutePassesInputThroughAndReturnsText(t *testing.T) {
	var gotArgs json.RawMessage
	def := stubDef("fetch", "", nil)
	def.Run = func(_ context.Context, args json.RawMessage) (json.RawMessage, error) {
		gotArgs = args
		return json.RawMessage(`{"text":"page"}`), nil
	}
	tool, err := New(def, nil)
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "web_fetch", `{"url":"https://example.com"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	result, err := tool.Execute(context.Background(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotArgs) != `{"url":"https://example.com"}` {
		t.Fatalf("args = %s", gotArgs)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(result.Text), &doc); err != nil {
		t.Fatalf("text = %q: %v", result.Text, err)
	}
	if doc["text"] != "page" || doc["backend"] != "searchwire" {
		t.Fatalf("doc = %#v", doc)
	}
}

func TestExecuteSurfacesRunErrorAsToolError(t *testing.T) {
	runErr := errors.New("upstream failed")
	tool, err := New(stubDef("search", "", runErr), nil)
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "web_search", `{"query":"x"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), call, nil); !errors.Is(err, runErr) {
		t.Fatalf("err = %v", err)
	}
}

func TestToolsFiltersNamedCapabilities(t *testing.T) {
	tools, err := Tools(nil, nil, nil, nil, searchwire.ToolSearch, searchwire.ToolFetch, searchwire.ToolSearchMedia)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool.Schema().Name()] = true
	}
	if !names["web_search"] || !names["web_fetch"] || !names["web_search_media"] || names["web_answer"] {
		t.Fatalf("names = %#v", names)
	}
}

// web_search_media has no provider-native path: even with the provider
// backend naming an OmniRoute aggregator the call lands on searchwire,
// and the provider endpoint is never touched.
func TestSearchMediaRunsOnSearchwire(t *testing.T) {
	var providerHits atomic.Int32
	mediaBody := `{"results":[{"title":"Cat","foreign_landing_url":"https://example.com/cat","source":"flickr","url":"https://img.example.com/cat.jpg","thumbnail":"https://img.example.com/cat_t.jpg","creator":"ana","license":"by","license_version":"4.0","license_url":"https://creativecommons.org/licenses/by/4.0/","width":100,"height":100}]}`
	client := &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Host, "router.local") {
			providerHits.Add(1)
		}
		return omniResponse(mediaBody), nil
	})}
	st := defaults
	st.Backend = service.WebBackendProvider
	st.Provider = service.WebProvider{Aggregator: enum.AggregatorOmniRoute, Endpoint: "http://router.local:20128/v1", APIKey: "k"}
	tools, err := toolsWithHTTPClient(nil, &fixedSettings{st: st}, nil, nil, client,
		searchwire.ToolSearch, searchwire.ToolFetch, searchwire.ToolSearchMedia)
	if err != nil {
		t.Fatal(err)
	}
	var media service.Tool
	for _, tool := range tools {
		if tool.Schema().Name() == "web_search_media" {
			media = tool
		}
	}
	if media == nil {
		t.Fatal("web_search_media was not built")
	}
	call, err := entity.NewToolCall("c1", "web_search_media", `{"query":"cats","limit":5}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := media.Execute(context.Background(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(res.Text), &doc); err != nil {
		t.Fatalf("text = %q: %v", res.Text, err)
	}
	if doc["backend"] != "searchwire" {
		t.Fatalf("backend = %#v", doc["backend"])
	}
	if !strings.Contains(res.Text, "Cat") {
		t.Fatalf("media results missing: %s", res.Text)
	}
	if got := providerHits.Load(); got != 0 {
		t.Fatalf("provider endpoint hits = %d, want 0", got)
	}
}

// The paged media document passes through untouched: Execute's backend
// annotation adds fields but never drops page or the per-result links.
func TestSearchMediaPassesPageAndMediaURLs(t *testing.T) {
	out := `{"query":"cats","page":2,"results":[{"kind":"video","title":"t","pageUrl":"https://example.test/p","mediaUrl":"https://example.test/m.mp4","thumbnailUrl":"https://example.test/t.jpg","attribution":"a","licenseKind":"cc-by","sources":["internetarchive"],"score":1}]}`
	tool, err := New(stubDef("search_media", out, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "web_search_media", `{"query":"cats"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(res.Text), &doc); err != nil {
		t.Fatalf("text = %q: %v", res.Text, err)
	}
	if doc["page"] != float64(2) {
		t.Fatalf("page = %#v", doc["page"])
	}
	if doc["backend"] != "searchwire" {
		t.Fatalf("backend = %#v", doc["backend"])
	}
	results, _ := doc["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("results = %#v", doc["results"])
	}
	r, _ := results[0].(map[string]any)
	if r["mediaUrl"] != "https://example.test/m.mp4" || r["thumbnailUrl"] != "https://example.test/t.jpg" {
		t.Fatalf("result = %#v", r)
	}
}

// A provider error body can echo the Authorization header back — the
// fallback note lands in tool output and model context, so the key must
// be scrubbed alongside the endpoint and model id.
func TestSanitizeFallbackNoteRedactsAPIKey(t *testing.T) {
	p := service.WebProvider{
		Endpoint: "https://api.example.com",
		APIKey:   "sk-live-secret",
		Model:    "m1",
	}
	note := sanitizeFallbackNote(errors.New(`401 from https://api.example.com: {"key":"sk-live-secret"} for m1`), p)
	for _, leak := range []string{"sk-live-secret", "https://api.example.com", "m1"} {
		if strings.Contains(note, leak) {
			t.Fatalf("note leaks %q: %q", leak, note)
		}
	}
}

// A scoped contact's web_fetch cannot reach a private listener — the
// confined transport resolves then dials only public addresses — while the
// same call unscoped reaches it through the injected client.
func TestConfinedWebFetchRefusesPrivateAddress(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>private page</body></html>"))
	}))
	defer srv.Close()

	tools, err := toolsWithHTTPClient(nil, nil, nil, nil, srv.Client(), "fetch")
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "web_fetch", `{"url":"`+srv.URL+`"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}

	scoped := service.WithContactAccess(context.Background(), valueobject.AccessRules{})
	if _, err := tools[0].Execute(scoped, call, nil); err == nil {
		t.Fatal("confined web_fetch reached a private listener")
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("private listener hits = %d, want 0", got)
	}

	if _, err := tools[0].Execute(context.Background(), call, nil); err != nil {
		t.Fatalf("unscoped web_fetch = %v", err)
	}
	if got := hits.Load(); got == 0 {
		t.Fatal("unscoped web_fetch never reached the listener")
	}
}

// A confined web_fetch re-checks every hop: a page that answers a redirect
// to a private address is refused at the redirect's dial, so the private
// listener is never touched. The first hop stands in for a public site —
// the transport's dialer is swapped for one that reaches only that
// listener and delegates every other address to network.DialPublic, which
// is what proves the redirect hop goes through the same public-only rule.
func TestConfinedWebFetchRefusesRedirectToPrivate(t *testing.T) {
	var secretHits, edgeHits atomic.Int32
	secret := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secretHits.Add(1)
		_, _ = w.Write([]byte("<html><body>private loot</body></html>"))
	}))
	defer secret.Close()
	edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		edgeHits.Add(1)
		http.Redirect(w, r, secret.URL+"/loot", http.StatusFound)
	}))
	defer edge.Close()

	saved := contactWebTransport
	defer func() { contactWebTransport = saved }()
	tr := saved.Clone()
	tr.DialContext = func(ctx context.Context, networkName, address string) (net.Conn, error) {
		if address == strings.TrimPrefix(edge.URL, "http://") {
			var d net.Dialer
			return d.DialContext(ctx, networkName, address)
		}
		return networkpkg.DialPublic(ctx, networkName, address)
	}
	contactWebTransport = tr

	tools, err := toolsWithHTTPClient(nil, nil, nil, nil, nil, "fetch")
	if err != nil {
		t.Fatal(err)
	}
	call, err := entity.NewToolCall("c1", "web_fetch", `{"url":"`+edge.URL+`"}`, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	scoped := service.WithContactAccess(context.Background(), valueobject.AccessRules{})
	if _, err := tools[0].Execute(scoped, call, nil); err == nil {
		t.Fatal("confined web_fetch followed a redirect to a private listener")
	}
	if got := edgeHits.Load(); got == 0 {
		t.Fatal("the first hop never ran — the refusal proves nothing about redirects")
	}
	if got := secretHits.Load(); got != 0 {
		t.Fatalf("private listener hits = %d, want 0", got)
	}
}
