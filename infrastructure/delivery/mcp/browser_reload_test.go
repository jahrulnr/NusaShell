package deliverymcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// reloadBrowser serves one live session that records the BrowserReload
// each call carries; Open counts calls — ReloadPage must never start a
// browser.
type reloadBrowser struct {
	dservice.Browser
	session *reloadSession
	opens   int
}

func (b *reloadBrowser) Session(string) (dservice.BrowserSession, bool) {
	return b.session, b.session != nil
}
func (b *reloadBrowser) Open(context.Context, string) (dservice.BrowserSession, error) {
	b.opens++
	return b.session, nil
}
func (b *reloadBrowser) OnLogin(func(dservice.BrowserLoginCapture)) {}
func (b *reloadBrowser) Tabs(string) []dservice.BrowserTab          { return nil }

// reloadSession records reloads and answers the page, screenshot, and
// state the waited reload's result is built from.
type reloadSession struct {
	dservice.BrowserSession
	reloads []dservice.BrowserReload
}

func (s *reloadSession) Reload(_ context.Context, r dservice.BrowserReload) error {
	s.reloads = append(s.reloads, r)
	return nil
}
func (s *reloadSession) Screenshot(context.Context) ([]byte, error) {
	return []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3}, nil
}
func (s *reloadSession) Page() dservice.BrowserPage {
	return dservice.BrowserPage{URL: "https://example.com/", Title: "Example", Width: 800, Height: 600}
}
func (s *reloadSession) State() dservice.BrowserState {
	return dservice.BrowserState{Page: s.Page()}
}

func reloadFixture(t *testing.T) (*appbrowser.App, *reloadBrowser, *reloadSession, string) {
	t.Helper()
	root := t.TempDir()
	convID := "c_reload"
	if err := os.Mkdir(filepath.Join(root, convID), 0o700); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	b := &reloadBrowser{session: &reloadSession{}}
	app := appbrowser.New(b, nil, nil, nil)
	app.UseToolOutputs(outputs)
	return app, b, b.session, convID
}

// browser_reload advertises exactly one optional property — hard — and
// no required list.
func TestBrowserReloadSchema(t *testing.T) {
	cat := Browser(nil)
	var schema json.RawMessage
	for _, tl := range cat.Tools {
		if tl.Name == "browser_reload" {
			schema = tl.InputSchema
		}
	}
	if schema == nil {
		t.Fatal("browser_reload missing from the catalog")
	}
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(schema, &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Properties) != 1 {
		t.Fatalf("properties = %v, want only hard", s.Properties)
	}
	var hard struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(s.Properties["hard"], &hard); err != nil || hard.Type != "boolean" {
		t.Fatalf("hard schema = %s, err %v", s.Properties["hard"], err)
	}
	if len(s.Required) != 0 {
		t.Fatalf("required = %v, want none", s.Required)
	}
}

// A browser_reload call waits for the load and reports the page and its
// kept screenshot; hard reaches the session with wait always on.
func TestBrowserReloadWaitsAndReports(t *testing.T) {
	app, b, s, convID := reloadFixture(t)
	cat := Browser(app)

	for _, args := range []string{`{"hard":true}`, `{}`} {
		res, err := cat.Call(context.Background(), convID, "browser_reload", json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		if res.IsError {
			t.Fatalf("%s: result = %+v", args, res)
		}
		text := res.Text()
		for _, want := range []string{"url: https://example.com/", "Saved image: "} {
			if !strings.Contains(text, want) {
				t.Fatalf("%s: result text %q lacks %q", args, text, want)
			}
		}
		if res.Meta == nil || res.Meta.KeptImage == nil {
			t.Fatalf("%s: result carries no kept image: %+v", args, res.Meta)
		}
	}
	// hard reaches the session with wait always on: {true,true} then
	// {false,true}.
	want := []dservice.BrowserReload{{Hard: true, Wait: true}, {Wait: true}}
	if len(s.reloads) != 2 || s.reloads[0] != want[0] || s.reloads[1] != want[1] {
		t.Fatalf("session reloads = %+v, want %+v", s.reloads, want)
	}
	if b.opens != 0 {
		t.Fatalf("Open called %d times; ReloadPage must not start a browser", b.opens)
	}
}

// With no browser open the call errors and never starts one.
func TestBrowserReloadWithNoBrowser(t *testing.T) {
	app := appbrowser.New(&reloadBrowser{}, nil, nil, nil)
	cat := Browser(app)
	_, err := cat.Call(context.Background(), "c_1", "browser_reload", json.RawMessage(`{"hard":true}`))
	if err == nil {
		t.Fatal("browser_reload with no browser must error")
	}
	if !strings.Contains(err.Error(), "no browser") {
		t.Fatalf("error = %q", err.Error())
	}
}

// failedSession is a browser on a page that did not load.
type failedSession struct{ reloadSession }

func (s *failedSession) History(context.Context, int) error { return nil }
func (s *failedSession) Page() dservice.BrowserPage {
	return dservice.BrowserPage{URL: "chrome-error://chromewebdata/", Error: &dservice.BrowserLoadError{URL: "https://down.test/", Code: "ERR_TIMED_OUT"}}
}
func (s *failedSession) State() dservice.BrowserState { return dservice.BrowserState{Page: s.Page()} }

type failedBrowser struct{ reloadBrowser }

func (failedBrowser) Session(string) (dservice.BrowserSession, bool) { return &failedSession{}, true }
func (failedBrowser) Open(context.Context, string) (dservice.BrowserSession, error) {
	return &failedSession{}, nil
}

// A step onto a page that does not load is the tool's error; a later call
// on that page names the failed address instead of the browser's own.
func TestBrowserToolsNameAFailedPage(t *testing.T) {
	_, _, _, convID := reloadFixture(t)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, convID), 0o700); err != nil {
		t.Fatal(err)
	}
	outputs, err := repoconversation.NewToolOutputRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	app := appbrowser.New(&failedBrowser{}, nil, nil, nil)
	app.UseToolOutputs(outputs)
	cat := Browser(app)
	_, err = cat.Call(context.Background(), convID, "browser_navigate_back", json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "navigation failed: ERR_TIMED_OUT") {
		t.Fatalf("back = %v", err)
	}
	res, err := cat.Call(context.Background(), convID, "browser_take_screenshot", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(res.Text(), "url: https://down.test/ (failed to load: ERR_TIMED_OUT)") {
		t.Fatalf("screenshot = %q, %v", res.Text(), err)
	}
}
