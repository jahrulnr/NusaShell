package toolweb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// chatGPTProvider is the bound identity of a signed-in ChatGPT-plan
// provider: the Codex backend endpoint, the plan's bearer token, the
// account id, and the model /alpha/search requires.
func chatGPTProvider() service.WebProvider {
	return service.WebProvider{
		Endpoint:  "https://chatgpt.com/backend-api/codex",
		APIKey:    "plan-token-1",
		AccountID: "acct-1",
		Model:     "gpt-5-codex",
	}
}

// chatGPTClientTo routes requests for chatgpt.com to the test server —
// the production client is never reachable from tests.
func chatGPTClientTo(srv *httptest.Server) *http.Client {
	return &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme = "http"
		r.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return http.DefaultTransport.RoundTrip(r)
	})}
}

func chatGPTSettings(p service.WebProvider) *fixedSettings {
	st := defaults
	st.Backend = service.WebBackendProvider
	st.Provider = p
	return &fixedSettings{st: st}
}

func chatGPTTool(t *testing.T, client *http.Client, st *fixedSettings) *Tool {
	t.Helper()
	tool := toolWithClient(t, stubDef("search", `{"query":"fallback","results":[]}`, nil), client).(*Tool)
	tool.settings = st
	return tool
}

func chatGPTCall(t *testing.T, name, input string) entity.ToolCall {
	t.Helper()
	call, err := entity.NewToolCall("c1", name, input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	return call
}

func docOf(t *testing.T, res service.ToolResult) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(res.Text), &doc); err != nil {
		t.Fatalf("text = %q: %v", res.Text, err)
	}
	return doc
}

func TestChatGPTSearchServesProviderBackend(t *testing.T) {
	var sawPath, sawAuth, sawAccount string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPath = r.URL.Path
		sawAuth = r.Header.Get("Authorization")
		sawAccount = r.Header.Get("ChatGPT-Account-ID")
		_, _ = w.Write([]byte(`{"output":"the plan answered","results":[
			{"type":"text_result","url":"https://a.test","title":"A","snippet":"sa"},
			{"type":"text_result","url":"https://b.test","title":"B","snippet":"sb"}]}`))
	}))
	defer srv.Close()

	tool := chatGPTTool(t, chatGPTClientTo(srv), chatGPTSettings(chatGPTProvider()))
	res, err := tool.Execute(context.Background(), chatGPTCall(t, "web_search", `{"query":"go","limit":1}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if sawPath != "/backend-api/codex/alpha/search" || sawAuth != "Bearer plan-token-1" || sawAccount != "acct-1" {
		t.Fatalf("request path=%q auth=%q account=%q", sawPath, sawAuth, sawAccount)
	}
	doc := docOf(t, res)
	if doc["backend"] != "chatgpt" || doc["answer"] != "the plan answered" {
		t.Fatalf("doc = %#v", doc)
	}
	if _, has := doc["backendFallback"]; has {
		t.Fatalf("unexpected fallback: %#v", doc)
	}
	results, _ := doc["results"].([]any)
	if len(results) != 1 { // capped at the call's limit
		t.Fatalf("results = %#v", doc["results"])
	}
	first, _ := results[0].(map[string]any)
	sources, _ := first["Sources"].([]any)
	if first["URL"] != "https://a.test" || len(sources) != 1 || sources[0] != "chatgpt" {
		t.Fatalf("result = %#v", first)
	}
}

func TestChatGPTAnswerIsCutOnUTF8Boundary(t *testing.T) {
	// 3-byte runes: 2048 is not a boundary, so the cut backs off to 2046.
	long := strings.Repeat("€", 1000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out, _ := json.Marshal(map[string]any{
			"output":  long,
			"results": []any{map[string]any{"type": "text_result", "url": "https://a.test"}},
		})
		_, _ = w.Write(out)
	}))
	defer srv.Close()

	tool := chatGPTTool(t, chatGPTClientTo(srv), chatGPTSettings(chatGPTProvider()))
	res, err := tool.Execute(context.Background(), chatGPTCall(t, "web_search", `{"query":"q"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := docOf(t, res)
	answer, _ := doc["answer"].(string)
	if len(answer) > chatGPTAnswerMaxLen || !utf8.ValidString(answer) {
		t.Fatalf("answer = %d bytes", len(answer))
	}
	if doc["answerTruncated"] != true {
		t.Fatalf("doc = %#v", doc)
	}
}

func TestChatGPTFailureFallsBackWithSanitizedNote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"alpha/search is gone"}`))
	}))
	defer srv.Close()

	tool := chatGPTTool(t, chatGPTClientTo(srv), chatGPTSettings(chatGPTProvider()))
	res, err := tool.Execute(context.Background(), chatGPTCall(t, "web_search", `{"query":"q"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := docOf(t, res)
	if doc["backend"] != "searchwire" {
		t.Fatalf("doc = %#v", doc)
	}
	note, _ := doc["backendFallback"].(string)
	if !strings.HasPrefix(note, "chatgpt search failed: ") {
		t.Fatalf("backendFallback = %q", note)
	}
	for _, leak := range []string{"plan-token-1", "acct-1", "gpt-5-codex", "backend-api/codex"} {
		if strings.Contains(note, leak) {
			t.Fatalf("backendFallback leaks %q: %q", leak, note)
		}
	}
}

func TestChatGPTZeroResultsFallsBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"output":"nothing","results":[{"type":"image_result","url":"https://i.test"}]}`))
	}))
	defer srv.Close()

	tool := chatGPTTool(t, chatGPTClientTo(srv), chatGPTSettings(chatGPTProvider()))
	res, err := tool.Execute(context.Background(), chatGPTCall(t, "web_search", `{"query":"q"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := docOf(t, res)
	note, _ := doc["backendFallback"].(string)
	if doc["backend"] != "searchwire" || !strings.Contains(note, "chatgpt search failed: the plan search returned no results") {
		t.Fatalf("doc = %#v", doc)
	}
}

func TestProviderProblemSaysProviderUnavailable(t *testing.T) {
	tool := chatGPTTool(t, nil, &fixedSettings{st: service.WebSearchSettings{
		Enabled: true, Backend: service.WebBackendProvider,
		ProviderProblem: "sign in again to use this provider",
	}})
	res, err := tool.Execute(context.Background(), chatGPTCall(t, "web_search", `{"query":"q"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	doc := docOf(t, res)
	if doc["backend"] != "searchwire" || doc["backendFallback"] != "provider unavailable: sign in again to use this provider" {
		t.Fatalf("doc = %#v", doc)
	}
}

func TestChatGPTFetchNeverCallsAlphaSearch(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	// A fetch stub stands in for searchwire; the ChatGPT endpoint must
	// never be called for web_fetch.
	fetchTool := toolWithClient(t, stubDef("fetch", `{"text":"page"}`, nil), chatGPTClientTo(srv)).(*Tool)
	fetchTool.settings = chatGPTSettings(chatGPTProvider())
	res, err := fetchTool.Execute(context.Background(), chatGPTCall(t, "web_fetch", `{"url":"https://x.test"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("web_fetch reached /alpha/search")
	}
	if !strings.Contains(res.Text, "page") {
		t.Fatalf("text = %q", res.Text)
	}
}

func TestChatGPTAutoBackendUsesBoundProvider(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"output":"auto answer","results":[{"type":"text_result","url":"https://a.test","title":"A"}]}`))
	}))
	defer srv.Close()

	tool := chatGPTTool(t, chatGPTClientTo(srv), &fixedSettings{st: defaults})
	ctx := service.WithWebProvider(context.Background(), chatGPTProvider())
	res, err := tool.Execute(ctx, chatGPTCall(t, "web_search", `{"query":"q"}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if doc := docOf(t, res); doc["backend"] != "chatgpt" || doc["answer"] != "auto answer" {
		t.Fatalf("doc = %#v", doc)
	}
}
