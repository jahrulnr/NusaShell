package toolweb

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jahrulnr/searchwire"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// serperSt is defaults plus a live Serper key — the shape that offers the
// opt-in Serper tools and sources.
func serperSt() service.WebSearchSettings {
	st := defaults
	st.Serper = service.WebSearchSource{Enabled: true, Key: "serper-key"}
	return st
}

func optInCall(t *testing.T, name, input string) entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall("c1", name, input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return call
}

func toolsByName(t *testing.T, tools []service.Tool) map[string]service.Tool {
	t.Helper()
	byName := map[string]service.Tool{}
	for _, tool := range tools {
		byName[tool.Schema().Name()] = tool
	}
	return byName
}

// The opt-in Serper tools exist only while a Serper key resolves: without
// one their schemas are disabled and Execute refuses with the settings
// 409; a key offers them and taking it away hides them again — all
// without a restart, and reading schemas never touches the network.
func TestOptInToolsFollowTheSerperKey(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return omniResponse(`{}`), nil
	})}
	settings := &fixedSettings{st: defaults}
	tools, err := toolsWithHTTPClient(nil, settings, nil, nil, client,
		searchwire.ToolSearch, searchwire.ToolSearchMedia,
		searchwire.ToolSearchProducts, searchwire.ToolSearchPlaces)
	if err != nil {
		t.Fatal(err)
	}
	byName := toolsByName(t, tools)
	products, places := byName["web_search_products"], byName["web_search_places"]
	if products == nil || places == nil {
		t.Fatal("the opt-in tools were not built")
	}
	if products.Schema().Enabled() || places.Schema().Enabled() {
		t.Fatal("opt-in tools offered without a Serper key")
	}
	if _, err := products.Execute(context.Background(), optInCall(t, "web_search_products", `{"query":"x"}`), nil); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("products without a key = %v", err)
	}

	settings.st = serperSt()
	if !products.Schema().Enabled() || !places.Schema().Enabled() {
		t.Fatal("opt-in tools hidden with a Serper key")
	}
	settings.st = defaults
	if products.Schema().Enabled() || places.Schema().Enabled() {
		t.Fatal("opt-in tools still offered after the key left")
	}
	if _, err := products.Execute(context.Background(), optInCall(t, "web_search_products", `{"query":"x"}`), nil); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("products after the key left = %v", err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("schema reads made %d network calls", got)
	}
}

// recordingTransport answers each upstream path with a canned body and
// remembers every request, so a test can prove which sources a call
// reached — and which it never touched.
type recordingTransport struct {
	mu    sync.Mutex
	paths []string
	serve func(r *http.Request) string
}

func (rt *recordingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.paths = append(rt.paths, r.Method+" "+r.URL.Host+r.URL.Path)
	rt.mu.Unlock()
	body := `{}`
	if rt.serve != nil {
		body = rt.serve(r)
	}
	return omniResponse(body), nil
}

func (rt *recordingTransport) saw(substr string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, p := range rt.paths {
		if strings.Contains(p, substr) {
			return true
		}
	}
	return false
}

// The live schemas advertise the sources the settings register — the
// Serper opt-ins and the Google text sources by name — while an ordinary
// search still fans out only to the default set: no news, Scholar,
// media, shopping, or places request leaves the process.
func TestLiveSchemasNameOptInsDefaultSearchSkipsThem(t *testing.T) {
	rt := &recordingTransport{serve: func(r *http.Request) string {
		switch {
		case r.URL.Host == "google.serper.dev" && r.URL.Path == "/search":
			return `{"organic":[{"title":"Serper hit","link":"https://serper.example.com/1","snippet":"s"}]}`
		case r.URL.Host == "api.tavily.com":
			return `{"results":[{"title":"Tavily hit","url":"https://tavily.example.com/1","content":"c"}]}`
		}
		return `{}`
	}}
	client := &http.Client{Transport: rt}
	st := serperSt()
	st.Tavily = service.WebSearchSource{Enabled: true, Key: "tv-key"}
	st.Google = service.WebSearchSource{Enabled: true, Key: "gcp-key"}
	settings := &fixedSettings{st: st}
	tools, err := toolsWithHTTPClient(nil, settings, nil, nil, client,
		searchwire.ToolSearch, searchwire.ToolFetch, searchwire.ToolSearchMedia,
		searchwire.ToolSearchProducts, searchwire.ToolSearchPlaces)
	if err != nil {
		t.Fatal(err)
	}
	byName := toolsByName(t, tools)

	search := byName["web_search"]
	sch := search.Schema()
	if !strings.Contains(sch.Description(), "Named sources apply only") {
		t.Fatalf("search description lacks the metasearch-only note: %s", sch.Description())
	}
	for _, want := range []string{"serpernews", "serperscholar", "googlebooks", "developerknowledge", "factcheck", "tavily"} {
		if !strings.Contains(sch.Description(), want) {
			t.Fatalf("search description lacks %q: %s", want, sch.Description())
		}
		if !strings.Contains(string(sch.Parameters()), want) {
			t.Fatalf("search parameters lack %q: %s", want, sch.Parameters())
		}
	}
	media := byName["web_search_media"]
	if ms := media.Schema(); !strings.Contains(string(ms.Parameters()), "serper") {
		t.Fatalf("media parameters lack the serper opt-in: %s", ms.Parameters())
	}

	res, err := search.Execute(context.Background(), optInCall(t, "web_search", `{"query":"golang","limit":3}`), nil)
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
	if !rt.saw("google.serper.dev/search") || !rt.saw("api.tavily.com") {
		t.Fatalf("default sources did not run: %v", rt.paths)
	}
	for _, vertical := range []string{"google.serper.dev/news", "google.serper.dev/scholar", "google.serper.dev/images", "google.serper.dev/videos", "google.serper.dev/shopping", "google.serper.dev/places"} {
		if rt.saw(vertical) {
			t.Fatalf("default search called the opt-in vertical %s: %v", vertical, rt.paths)
		}
	}
}

// search_products and search_places run the Serper verticals they name:
// the shopping and places endpoints answer with their structured
// documents, stamped with the metasearch backend.
func TestSerperVerticalToolsExecute(t *testing.T) {
	rt := &recordingTransport{serve: func(r *http.Request) string {
		switch r.URL.Path {
		case "/shopping":
			return `{"shopping":[{"title":"Widget","source":"ShopA","link":"https://shop.example.com/widget","price":"$10.00","delivery":"Free shipping","imageUrl":"https://img.example.com/w.png","rating":4.5,"ratingCount":12}]}`
		case "/places":
			return `{"places":[{"title":"Warung Kopi","address":"Jl. Sudirman 1","type":"cafe","phoneNumber":"+62 21 555","website":"https://warung.example.com","placeId":"ChIJ1","latitude":-6.2,"longitude":106.8,"rating":4.2,"ratingCount":88}]}`
		}
		return `{}`
	}}
	client := &http.Client{Transport: rt}
	settings := &fixedSettings{st: serperSt()}
	tools, err := toolsWithHTTPClient(nil, settings, nil, nil, client,
		searchwire.ToolSearchProducts, searchwire.ToolSearchPlaces)
	if err != nil {
		t.Fatal(err)
	}
	byName := toolsByName(t, tools)

	res, err := byName["web_search_products"].Execute(context.Background(),
		optInCall(t, "web_search_products", `{"query":"widget","limit":5,"country":"id"}`), nil)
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
	results, _ := doc["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("products results = %s", res.Text)
	}
	first, _ := results[0].(map[string]any)
	if first["title"] != "Widget" || first["merchant"] != "ShopA" || first["price"] != "$10.00" {
		t.Fatalf("product = %#v", first)
	}
	if !rt.saw("POST google.serper.dev/shopping") {
		t.Fatalf("shopping endpoint not called: %v", rt.paths)
	}

	res, err = byName["web_search_places"].Execute(context.Background(),
		optInCall(t, "web_search_places", `{"query":"coffee in bandung"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	doc = map[string]any{}
	if err := json.Unmarshal([]byte(res.Text), &doc); err != nil {
		t.Fatalf("text = %q: %v", res.Text, err)
	}
	results, _ = doc["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("places results = %s", res.Text)
	}
	first, _ = results[0].(map[string]any)
	mapsURL, _ := first["mapsUrl"].(string)
	if first["name"] != "Warung Kopi" || !strings.HasPrefix(mapsURL, "https://www.google.com/maps/search/?") {
		t.Fatalf("place = %#v", first)
	}
	if !rt.saw("POST google.serper.dev/places") {
		t.Fatalf("places endpoint not called: %v", rt.paths)
	}
}

// A named opt-in source runs through the ordinary web_search sources
// argument: Serper news and Scholar, the Serper media source, and the
// Google Books source each reach only their own endpoint — nothing probes
// for entitlement first.
func TestNamedOptInSourcesExecute(t *testing.T) {
	rt := &recordingTransport{serve: func(r *http.Request) string {
		switch {
		case r.URL.Host == "google.serper.dev" && r.URL.Path == "/news":
			return `{"news":[{"title":"News One","link":"https://news.example.com/1","snippet":"snip","date":"2026-01-01","source":"ExampleNews"}]}`
		case r.URL.Host == "google.serper.dev" && r.URL.Path == "/scholar":
			return `{"organic":[{"title":"Paper One","link":"https://doi.example.org/10.1/x","publicationInfo":"Authors - Venue, 2024 - host","snippet":"abs","year":2024,"citedBy":7,"pdfUrl":"https://pdf.example.org/p.pdf"}]}`
		case r.URL.Host == "google.serper.dev" && r.URL.Path == "/images":
			return `{"images":[{"title":"Cat","imageUrl":"https://img.example.com/cat.jpg","imageWidth":800,"imageHeight":600,"thumbnailUrl":"https://img.example.com/cat_t.jpg","link":"https://example.com/cat"}]}`
		case r.URL.Host == "google.serper.dev" && r.URL.Path == "/videos":
			return `{"videos":[{"title":"Cat Video","link":"https://video.example.com/cat","imageUrl":"https://img.example.com/cv.jpg","duration":"3:25","channel":"CatChannel"}]}`
		case r.URL.Host == "www.googleapis.com" && strings.HasPrefix(r.URL.Path, "/books/v1/volumes"):
			return `{"items":[{"volumeInfo":{"title":"The Book","authors":["A. Writer"],"publisher":"Pub","publishedDate":"2020","canonicalVolumeLink":"https://books.google.com/books?id=1"},"searchInfo":{"textSnippet":"A tale"}}]}`
		}
		return `{}`
	}}
	client := &http.Client{Transport: rt}
	st := serperSt()
	st.Google = service.WebSearchSource{Enabled: true, Key: "gcp-key"}
	settings := &fixedSettings{st: st}
	tools, err := toolsWithHTTPClient(nil, settings, nil, nil, client,
		searchwire.ToolSearch, searchwire.ToolSearchMedia)
	if err != nil {
		t.Fatal(err)
	}
	byName := toolsByName(t, tools)

	for _, tc := range []struct {
		tool, input, wantPath, wantText string
	}{
		{"web_search", `{"query":"news","sources":["serpernews"]}`, "google.serper.dev/news", "News One"},
		{"web_search", `{"query":"papers","sources":["serperscholar"]}`, "google.serper.dev/scholar", "Paper One"},
		{"web_search", `{"query":"novels","sources":["googlebooks"]}`, "www.googleapis.com/books/v1/volumes", "The Book"},
	} {
		res, err := byName[tc.tool].Execute(context.Background(), optInCall(t, tc.tool, tc.input), nil)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.tool, tc.input, err)
		}
		if !strings.Contains(res.Text, tc.wantText) {
			t.Fatalf("%s %s: %q lacks %q", tc.tool, tc.input, res.Text, tc.wantText)
		}
		if !rt.saw(tc.wantPath) {
			t.Fatalf("%s: %s not called: %v", tc.input, tc.wantPath, rt.paths)
		}
	}

	res, err := byName["web_search_media"].Execute(context.Background(),
		optInCall(t, "web_search_media", `{"query":"cats","sources":["serper"]}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Cat", "Cat Video"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("media results lack %q: %s", want, res.Text)
		}
	}
	for _, path := range []string{"google.serper.dev/images", "google.serper.dev/videos"} {
		if !rt.saw(path) {
			t.Fatalf("%s not called: %v", path, rt.paths)
		}
	}
	// No entitlement probe: nothing asked YouTube or the other Google
	// services for access before the named calls ran.
	for _, banned := range []string{"youtube.googleapis.com", "developerknowledge.googleapis.com", "factchecktools.googleapis.com"} {
		if rt.saw(banned) {
			t.Fatalf("unexpected probe to %s: %v", banned, rt.paths)
		}
	}
}

// The metasearch-only tools never take the provider path: even with the
// provider backend naming a broken provider — and an admit hook that
// would refuse it — products and places run on searchwire and carry no
// fallback note.
func TestOptInToolsSkipTheProviderPath(t *testing.T) {
	rt := &recordingTransport{serve: func(r *http.Request) string {
		if r.URL.Path == "/shopping" {
			return `{"shopping":[{"title":"Widget","source":"ShopA","link":"https://shop.example.com/w","price":"$1"}]}`
		}
		return `{}`
	}}
	client := &http.Client{Transport: rt}
	st := serperSt()
	st.Backend = service.WebBackendProvider
	st.Provider = service.WebProvider{Aggregator: enum.AggregatorOmniRoute, Endpoint: "http://router.local:20128/v1", APIKey: "k"}
	st.ProviderProblem = "the provider is broken"
	settings := &fixedSettings{st: st}
	admitted := false
	tools, err := toolsWithHTTPClient(nil, settings, nil,
		func(context.Context, service.WebProvider) error {
			admitted = true
			return nil
		}, client, searchwire.ToolSearchProducts)
	if err != nil {
		t.Fatal(err)
	}
	tool := toolsByName(t, tools)["web_search_products"]
	res, err := tool.Execute(context.Background(), optInCall(t, "web_search_products", `{"query":"widget"}`), nil)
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
	if _, noted := doc["backendFallback"]; noted {
		t.Fatalf("metasearch-only tool carries a provider fallback note: %s", res.Text)
	}
	if admitted {
		t.Fatal("the admit hook ran for a metasearch-only tool")
	}
	if rt.saw("router.local") {
		t.Fatalf("the provider endpoint was called: %v", rt.paths)
	}
}
