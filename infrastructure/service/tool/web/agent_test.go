package toolweb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jahrulnr/searchwire"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type fakeWebAgentSearcher struct {
	answer service.WebAgentAnswer
	err    error
	calls  int
	query  string
	limit  int
}

func (f *fakeWebAgentSearcher) AgentWebSearch(_ context.Context, query string, limit int) (service.WebAgentAnswer, error) {
	f.calls++
	f.query, f.limit = query, limit
	return f.answer, f.err
}

func searchwireFixtureClient() *http.Client {
	return &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "en.wikipedia.org":
			return omniResponse(`{"query":{"pages":[{"pageid":1,"title":"Fallback Page","index":1,"extract":"fallback snippet","fullurl":"https://example.com/fallback"}]}}`), nil
		case "example.com":
			return omniResponse(`<html><head><title>Fallback</title></head><body><article><p>fallback body</p></article></body></html>`), nil
		default:
			return omniResponse(`<html></html>`), nil
		}
	})}
}

func acpTestTools(t *testing.T, agents service.WebAgentSearcher, names ...string) []service.Tool {
	t.Helper()
	st := defaults
	st.Backend = service.WebBackendACP
	st.Brave.Enabled = false
	st.GitHub.Enabled = false
	tools, err := toolsWithHTTPClient(nil, &fixedSettings{st: st}, agents, nil, searchwireFixtureClient(), names...)
	if err != nil {
		t.Fatal(err)
	}
	return tools
}

func acpSearchTool(t *testing.T, agents service.WebAgentSearcher) service.Tool {
	t.Helper()
	return acpTestTools(t, agents, searchwire.ToolSearch)[0]
}

func executeWebCall(t *testing.T, tool service.Tool, input string) (service.ToolResult, map[string]any, error) {
	t.Helper()
	call, err := entity.NewToolCall("c1", tool.Schema().Name(), input, enum.TooltypeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	res, err := tool.Execute(context.Background(), call, nil)
	if err != nil {
		return res, nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(res.Text), &doc); err != nil {
		t.Fatalf("tool document does not decode: %v\n%s", err, res.Text)
	}
	return res, doc, nil
}

func TestACPSearchAnswersGroundedDocument(t *testing.T) {
	agent := &fakeWebAgentSearcher{answer: service.WebAgentAnswer{
		AgentID: "searcher", Model: "fake-smart",
		Text: "Direct answer with [inline](https://a.dev/one).\n\n## Sources\n- [One](https://a.dev/one)\n- [Two](https://b.dev/two)\n- [Duplicate](https://b.dev/two)\n- [Three](https://c.dev/three)",
	}}
	tool := acpSearchTool(t, agent)
	_, doc, err := executeWebCall(t, tool, `{"query":"golang release","limit":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if agent.calls != 1 || agent.query != "golang release" || agent.limit != 2 {
		t.Fatalf("agent call = %d %q/%d", agent.calls, agent.query, agent.limit)
	}
	if doc["backend"] != "acp" || doc["resultType"] != "grounded_answer" || doc["query"] != "golang release" {
		t.Fatalf("doc = %#v", doc)
	}
	answer, _ := doc["answer"].(string)
	if !strings.HasPrefix(answer, "Direct answer") {
		t.Fatalf("answer = %q", answer)
	}
	results, _ := doc["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("results = %#v", doc["results"])
	}
	first := results[0].(map[string]any)
	second := results[1].(map[string]any)
	if first["title"] != "inline" || first["url"] != "https://a.dev/one" || second["title"] != "Two" || second["url"] != "https://b.dev/two" {
		t.Fatalf("citations = %#v %#v", first, second)
	}
	sources, _ := first["sources"].([]any)
	if len(sources) != 1 || sources[0] != "acp:searcher" {
		t.Fatalf("sources = %#v", first["sources"])
	}
	backendAgent, _ := doc["backendAgent"].(map[string]any)
	if backendAgent["id"] != "searcher" || backendAgent["model"] != "fake-smart" {
		t.Fatalf("backendAgent = %#v", backendAgent)
	}
}

func TestACPSearchWithoutCitationsFallsBackToSearchwire(t *testing.T) {
	agent := &fakeWebAgentSearcher{answer: service.WebAgentAnswer{AgentID: "searcher", Text: "An answer with no markdown links."}}
	tool := acpSearchTool(t, agent)
	_, doc, err := executeWebCall(t, tool, `{"query":"fallback query","limit":3}`)
	if err != nil {
		t.Fatal(err)
	}
	if agent.calls != 1 {
		t.Fatalf("agent calls = %d", agent.calls)
	}
	if doc["backend"] != "searchwire" || !strings.HasPrefix(doc["backendFallback"].(string), "acp failed: the agent cited no web page") {
		t.Fatalf("doc = %#v", doc)
	}
	results, _ := doc["results"].([]any)
	if len(results) == 0 {
		t.Fatalf("searchwire fallback produced no result: %#v", doc)
	}
}

func TestACPSearchAgentErrorFallsBackToSearchwire(t *testing.T) {
	agent := &fakeWebAgentSearcher{err: errors.New("agent exploded")}
	tool := acpSearchTool(t, agent)
	_, doc, err := executeWebCall(t, tool, `{"query":"fallback query"}`)
	if err != nil {
		t.Fatal(err)
	}
	if doc["backend"] != "searchwire" || !strings.HasPrefix(doc["backendFallback"].(string), "acp failed: agent exploded") {
		t.Fatalf("doc = %#v", doc)
	}
}

func TestACPFetchNeverCallsTheAgent(t *testing.T) {
	agent := &fakeWebAgentSearcher{err: errors.New("must not run")}
	tools := acpTestTools(t, agent, searchwire.ToolSearch, searchwire.ToolFetch)
	var fetch service.Tool
	for _, tool := range tools {
		if tool.Schema().Name() == "web_fetch" {
			fetch = tool
		}
	}
	if fetch == nil {
		t.Fatal("web_fetch was not built")
	}
	_, doc, err := executeWebCall(t, fetch, `{"url":"https://example.com/page"}`)
	if err != nil {
		t.Fatal(err)
	}
	if agent.calls != 0 {
		t.Fatalf("fetch called the agent %d times", agent.calls)
	}
	if doc["backend"] != "searchwire" {
		t.Fatalf("doc = %#v", doc)
	}
	if _, exists := doc["backendFallback"]; exists {
		t.Fatalf("fetch carries an acp fallback note: %#v", doc)
	}
}
