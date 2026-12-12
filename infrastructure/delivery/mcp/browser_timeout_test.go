package deliverymcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

type timeoutBrowser struct{ dservice.Browser }

func (timeoutBrowser) Open(context.Context, string) (dservice.BrowserSession, error) {
	return nil, &dservice.ToolTimeout{What: "the browser", Wait: 15 * time.Second, Err: context.DeadlineExceeded}
}
func (timeoutBrowser) OnLogin(func(dservice.BrowserLoginCapture)) {}

// The browser catalog is the boundary whose error becomes an MCP isError
// result, so its text is the same readable failure the model runtime records.
func TestBrowserCatalogMapsToolTimeoutToReadableError(t *testing.T) {
	app := appbrowser.New(timeoutBrowser{}, nil, nil, nil, nil)
	cat := Browser(app)
	_, err := cat.Call(context.Background(), "c_1", "browser_navigate", json.RawMessage(`{"url":"example.com"}`))
	if err == nil {
		t.Fatal("a timed-out browser open must error")
	}
	want := "timed out: waited 15s for the browser to answer. The target or this host may be busy; try again, or give it more time first."
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("MCP error text = %q, want %q", err.Error(), want)
	}
}

// browser_evaluate runs inside the owner's signed-in profile, so its
// description must say the script sees and can change that session's cookies
// and storage (#140).
func TestBrowserEvaluateDescriptionDisclosesSession(t *testing.T) {
	cat := Browser(nil)
	for _, tool := range cat.Tools {
		if tool.Name != "browser_evaluate" {
			continue
		}
		for _, want := range []string{"session", "cookies", "storage", "read or change"} {
			if !strings.Contains(tool.Description, want) {
				t.Fatalf("browser_evaluate description misses %q: %q", want, tool.Description)
			}
		}
		return
	}
	t.Fatal("browser_evaluate missing from the browser catalog")
}
