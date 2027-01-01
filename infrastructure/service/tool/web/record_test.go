package toolweb

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jahrulnr/searchwire"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ledger keeps the rows a test's searches record.
type ledger struct {
	drepo.ModelCalls
	mu   sync.Mutex
	rows []valueobject.ModelCall
}

func (l *ledger) Record(_ context.Context, c valueobject.ModelCall) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows = append(l.rows, c)
	return nil
}

// byRuntime indexes the rows; a service that was asked twice fails the test.
func (l *ledger) byRuntime(t *testing.T) map[string]valueobject.ModelCall {
	t.Helper()
	out := map[string]valueobject.ModelCall{}
	for _, row := range l.rows {
		if _, dup := out[row.RuntimeID]; dup {
			t.Fatalf("%s recorded twice: %+v", row.RuntimeID, l.rows)
		}
		out[row.RuntimeID] = row
	}
	return out
}

// One metasearch asks every keyed service, and each bills its own request.
// The keyless sources beside them are not recorded, and no row holds a key.
func TestKeyedSearchesAreRecorded(t *testing.T) {
	client := &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Hostname() {
		case "api.search.brave.com":
			return omniResponse(`{"web":{"results":[{"title":"Go","url":"https://go.dev","description":"Go"}]}}`), nil
		case "google.serper.dev":
			return omniResponse(`{"organic":[{"title":"Go","link":"https://go.dev","snippet":"Go"}]}`), nil
		case "api.tavily.com":
			resp := omniResponse(`{"detail":"over the plan limit"}`)
			resp.StatusCode, resp.Status = http.StatusTooManyRequests, "429 Too Many Requests"
			return resp, nil
		}
		return omniResponse(`{}`), nil
	})}
	st := defaults
	st.Backend = service.WebBackendSearchwire
	st.Brave.Key = "brave-secret"
	st.Serper = service.WebSearchSource{Enabled: true, Key: "serper-secret"}
	st.Tavily = service.WebSearchSource{Enabled: true, Key: "tavily-secret"}
	tools, err := toolsWithHTTPClient(nil, &fixedSettings{st: st}, nil, nil, client, searchwire.ToolSearch)
	if err != nil {
		t.Fatal(err)
	}
	calls := &ledger{}
	RecordCalls(tools, calls)
	call, _ := entity.NewToolCall("c1", "web_search", `{"query":"go"}`, enum.TooltypeOrigin)
	if _, err := tools[0].Execute(service.WithConversationID(t.Context(), "room-1"), call, nil); err != nil {
		t.Fatal(err)
	}
	rows := calls.byRuntime(t)
	if len(rows) != 3 {
		t.Fatalf("rows = %+v, want the three keyed services", calls.rows)
	}
	for _, name := range []string{"brave", "serper"} {
		row := rows[name]
		if row.Model != name+"/search" || row.Purpose != enum.CallPurposeSearch || row.Units.Searches != 1 || row.Failed || !row.EstimateEligible || row.ConversationID != "room-1" {
			t.Fatalf("%s row = %+v", name, row)
		}
	}
	if row := rows["tavily"]; !row.Failed || row.StatusCode != http.StatusTooManyRequests || row.Units.Searches != 0 || strings.Contains(row.Error, "secret") {
		t.Fatalf("tavily row = %+v, want the refusal without a counted search", row)
	}
}

// A search the thread's provider runs is recorded under that provider and
// model, with the tokens it reported.
func TestProviderSearchIsRecorded(t *testing.T) {
	client := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return omniResponse(`{"output":[{"type":"web_search_call","action":{"type":"open_page","url":"https://go.dev"}}],
			"usage":{"input_tokens":1200,"output_tokens":80,"total_tokens":1280,"input_tokens_details":{"cached_tokens":200,"cache_write_tokens":300}}}`), nil
	})}
	tool := toolWithClient(t, stubDef("search", `{"query":"fallback","results":[]}`, nil), client)
	calls := &ledger{}
	RecordCalls([]service.Tool{tool}, calls)
	ctx := service.WithWebProvider(t.Context(), service.WebProvider{
		ID: "zen", Service: enum.ServiceOther, Endpoint: "https://opencode.ai/zen/go/v1", APIKey: "oc_key", Model: "deepseek-v4-flash",
	})
	call, _ := entity.NewToolCall("c1", "web_search", `{"query":"go"}`, enum.TooltypeOrigin)
	if _, err := tool.Execute(ctx, call, nil); err != nil {
		t.Fatal(err)
	}
	if len(calls.rows) != 1 {
		t.Fatalf("rows = %+v, want one", calls.rows)
	}
	row := calls.rows[0]
	if row.RuntimeID != "zen" || row.Model != "deepseek-v4-flash" || row.Input != 700 || row.CacheRead != 200 || row.CacheWrite != 300 || row.Output != 80 || row.Units.Searches != 1 {
		t.Fatalf("row = %+v", row)
	}
}
