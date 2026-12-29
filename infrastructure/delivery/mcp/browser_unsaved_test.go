package deliverymcp

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// unsavedFiles is the DocumentFiles fake: real files under dir, no
// machine, no anchor — the dirty guard never writes.
type unsavedFiles struct{ dir string }

func (f *unsavedFiles) Open(_ context.Context, _, path string) (io.ReadCloser, fs.FileInfo, string, error) {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(f.dir, abs)
	}
	abs = filepath.Clean(abs)
	file, err := os.Open(abs)
	if err != nil {
		return nil, nil, "", apperror.New(404, "no such file", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, "", err
	}
	return file, info, abs, nil
}

func (f *unsavedFiles) Anchor(context.Context, string, string) (drepo.WorkspaceSession, string, error) {
	return nil, "", apperror.New(501, "anchor is not exercised here", nil)
}

func (f *unsavedFiles) Machine(context.Context, string) (string, error) { return "", nil }

// unsavedSession is the chromedp-path session fake: Navigate commits
// the load's URL like a real tab.
type unsavedSession struct {
	dservice.BrowserSession
	page dservice.BrowserPage
}

func (s *unsavedSession) Page() dservice.BrowserPage { return s.page }
func (s *unsavedSession) State() dservice.BrowserState {
	return dservice.BrowserState{Page: s.page}
}
func (s *unsavedSession) Navigate(_ context.Context, load dservice.BrowserLoad) error {
	s.page = dservice.BrowserPage{URL: load.URL, Title: load.URL, Width: 800, Height: 600}
	return nil
}
func (s *unsavedSession) Eval(context.Context, string) (json.RawMessage, error) {
	return json.RawMessage("true"), nil
}
func (s *unsavedSession) Screenshot(context.Context) ([]byte, error) { return []byte("JPEG"), nil }

// unsavedBrowser is the tab-list fake the document paths drive.
type unsavedBrowser struct {
	dservice.Browser
	mu     sync.Mutex
	tabs   []*unsavedSession
	active int
	seq    int
}

func (b *unsavedBrowser) addTab(url string) *unsavedSession {
	b.seq++
	s := &unsavedSession{page: dservice.BrowserPage{URL: url, Title: url, Width: 800, Height: 600}}
	b.tabs = append(b.tabs, s)
	b.active = len(b.tabs) - 1
	return s
}

func (b *unsavedBrowser) Open(context.Context, string) (dservice.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.tabs) == 0 {
		b.addTab("")
	}
	return b.tabs[b.active], nil
}

func (b *unsavedBrowser) Session(string) (dservice.BrowserSession, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.tabs) == 0 {
		return nil, false
	}
	return b.tabs[b.active], true
}

func (b *unsavedBrowser) Tabs(string) []dservice.BrowserTab {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]dservice.BrowserTab, 0, len(b.tabs))
	for i, s := range b.tabs {
		out = append(out, dservice.BrowserTab{
			ID: "t" + string(rune('0'+i+1)), URL: s.page.Address(),
			Title: s.page.Title, Active: i == b.active,
		})
	}
	return out
}

func (b *unsavedBrowser) NewTab(_ context.Context, _ string, load dservice.BrowserLoad) (dservice.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.addTab(load.URL), nil
}

func (b *unsavedBrowser) SelectTab(_ string, id string) (dservice.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.tabs {
		if "t"+string(rune('0'+i+1)) == id {
			b.active = i
			return b.tabs[i], nil
		}
	}
	return nil, apperror.NewNotFoundError("browser tab "+id, nil)
}

func (b *unsavedBrowser) CloseTab(_ string, id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.tabs {
		if "t"+string(rune('0'+i+1)) == id {
			b.tabs = append(b.tabs[:i], b.tabs[i+1:]...)
			if b.active >= len(b.tabs) {
				b.active = len(b.tabs) - 1
			}
			return nil
		}
	}
	return apperror.NewNotFoundError("browser tab "+id, nil)
}

func (b *unsavedBrowser) Close(string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tabs, b.active = nil, 0
}

func (b *unsavedBrowser) OnLogin(func(dservice.BrowserLoginCapture)) {}

// unsavedFixture wires an App with document browsing over a temp dir.
func unsavedFixture(t *testing.T) (*appbrowser.App, *unsavedBrowser) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.html"), []byte("<html><body>hi</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &unsavedBrowser{}
	app := appbrowser.New(b, nil, nil, nil)
	app.UseDocuments(&unsavedFiles{dir: dir}, nil, 8399)
	return app, b
}

// docLabel pulls the capability label out of a document address.
func docLabel(t *testing.T, raw string) string {
	t.Helper()
	if i := strings.Index(raw, "://"); i >= 0 {
		raw = raw[i+3:]
	}
	if i := strings.Index(raw, ":"); i >= 0 {
		raw = raw[:i]
	}
	return raw
}

// The agent's browser_tabs close and browser_close refuse a dirty
// document tab with the verbatim 409 text; once saved, both work.
func TestBrowserCloseRefusesDirtyDocument(t *testing.T) {
	app, _ := unsavedFixture(t)
	ctx := context.Background()
	convID := "c_unsaved"
	cat := Browser(app)

	res, err := app.OpenDocument(ctx, convID, "a.html")
	if err != nil {
		t.Fatal(err)
	}
	app.SetDocumentDirty(docLabel(t, res.Page.URL), true)

	if _, err := cat.Call(ctx, convID, "browser_tabs",
		[]byte(`{"action":"close","id":"t1"}`)); err == nil ||
		!strings.Contains(err.Error(), "unsaved edits") {
		t.Fatalf("browser_tabs close on a dirty tab = %v", err)
	}
	if _, err := cat.Call(ctx, convID, "browser_close", nil); err == nil ||
		!strings.Contains(err.Error(), "unsaved edits") {
		t.Fatalf("browser_close with a dirty tab = %v", err)
	}

	// A clean tab still closes, and saving lifts the whole-browser guard.
	if _, err := app.OpenDocument(ctx, convID, "b.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.Call(ctx, convID, "browser_tabs",
		[]byte(`{"action":"close","id":"t2"}`)); err != nil {
		t.Fatalf("browser_tabs close on a clean tab = %v", err)
	}
	app.SetDocumentDirty(docLabel(t, res.Page.URL), false)
	if _, err := cat.Call(ctx, convID, "browser_close", nil); err != nil {
		t.Fatalf("browser_close after save = %v", err)
	}
}
