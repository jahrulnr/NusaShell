package appbrowser

import (
	"context"
	"net/http"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// requireUnsavedEdits asserts the 409 unsaved_edits refusal verbatim.
func requireUnsavedEdits(t *testing.T, err error) {
	t.Helper()
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != http.StatusConflict || ae.Code() != "unsaved_edits" {
		t.Fatalf("err = %v, want 409 unsaved_edits", err)
	}
	if ae.Error() != "This tab has unsaved edits by the owner. Use another tab, or ask the owner to save." {
		t.Fatalf("err text = %q", ae.Error())
	}
}

// dirtyDocFixture opens a document and marks its capability dirty,
// leaving the active tab on the document host.
func dirtyDocFixture(t *testing.T) (*App, *docBrowser, string, string) {
	t.Helper()
	app, b, _, _, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	ctx := context.Background()
	res, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	label := docLabelOf(t, res.Page.URL)
	app.SetDocumentDirty(label, true)
	return app, b, label, dir
}

// A dirty document tab is never navigated in place — agent and owner
// navigates alike open a new tab.
func TestNavigateDirtyDocumentOpensNewTab(t *testing.T) {
	app, b, label, _ := dirtyDocFixture(t)
	ctx := context.Background()

	if _, err := app.Navigate(ctx, "c1", "https://example.com/"); err != nil {
		t.Fatal(err)
	}
	if b.newTabs != 1 {
		t.Fatalf("NewTab calls = %d, want 1", b.newTabs)
	}
	if n := b.tabCount(); n != 2 {
		t.Fatalf("tabs = %d, want 2", n)
	}
	if b.tabs[0].s.navigated != 1 {
		t.Fatalf("dirty tab navigations = %d, want 1 — it kept its page", b.tabs[0].s.navigated)
	}
	if got := b.newLoads[0].URL; got != "https://example.com/" {
		t.Fatalf("new tab load = %q", got)
	}

	// The owner's address bar follows the same rule.
	if err := app.Start(ctx, "c1", "https://owner.example/"); err != nil {
		t.Fatal(err)
	}
	// The new tab is clean, so this one navigates in place.
	if b.tabs[1].s.navigated != 1 {
		t.Fatalf("clean tab navigations = %d, want 1", b.tabs[1].s.navigated)
	}

	// Saved edits lift the guard: the next navigate stays in place.
	app.SetDocumentDirty(label, false)
	b.mu.Lock()
	b.tabs[0].s.page = dservice.BrowserPage{URL: docAddr(label), Title: "d", Width: 1, Height: 1}
	b.active = 0
	b.mu.Unlock()
	if _, err := app.browser.SelectTab("c1", "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Navigate(ctx, "c1", "https://back.example/"); err != nil {
		t.Fatal(err)
	}
	if b.tabs[0].s.navigated != 2 {
		t.Fatalf("clean document tab navigations = %d, want 2", b.tabs[0].s.navigated)
	}
}

// Reload, back, and forward on a dirty document tab refuse with the
// verbatim 409 — on both the waited and the plain entry points.
func TestDirtyDocumentHistoryAndReloadRefused(t *testing.T) {
	app, b, _, _ := dirtyDocFixture(t)
	ctx := context.Background()

	if _, err := app.History(ctx, "c1", -1); err == nil {
		t.Fatal("back on a dirty document tab succeeded")
	} else {
		requireUnsavedEdits(t, err)
	}
	if _, err := app.History(ctx, "c1", 1); err == nil {
		t.Fatal("forward on a dirty document tab succeeded")
	} else {
		requireUnsavedEdits(t, err)
	}
	if err := app.Reload(ctx, "c1", false); err == nil {
		t.Fatal("reload on a dirty document tab succeeded")
	} else {
		requireUnsavedEdits(t, err)
	}
	if _, err := app.ReloadPage(ctx, "c1", true); err == nil {
		t.Fatal("ReloadPage on a dirty document tab succeeded")
	} else {
		requireUnsavedEdits(t, err)
	}
	if b.tabs[0].s.historyCalls != 0 || b.tabs[0].s.reloadCalls != 0 {
		t.Fatalf("the dirty tab saw history=%d reload=%d, want 0",
			b.tabs[0].s.historyCalls, b.tabs[0].s.reloadCalls)
	}
}

// The viewer drive applies the same rules: navigate opens a new tab,
// back/forward/reload refuse.
func TestDriveDirtyDocument(t *testing.T) {
	app, b, label, _ := dirtyDocFixture(t)
	ctx := context.Background()
	s := &dirtyDriveSession{
		page:  dservice.BrowserPage{URL: docAddr(label), Title: "d", Width: 800, Height: 600},
		lease: dservice.BrowserLease{Controller: "v1"},
	}

	for _, in := range []Input{{Type: "back"}, {Type: "forward"}, {Type: "reload", Hard: true}} {
		if _, err := app.drive(ctx, "c1", s, "v1", in); err == nil {
			t.Fatalf("%s on a dirty document page succeeded", in.Type)
		} else {
			requireUnsavedEdits(t, err)
		}
	}
	if s.historyCalls != 0 || s.reloadCalls != 0 {
		t.Fatalf("the dirty page saw history=%d reload=%d, want 0", s.historyCalls, s.reloadCalls)
	}

	if _, err := app.drive(ctx, "c1", s, "v1", Input{Type: "navigate", URL: "https://drive.example/"}); err != nil {
		t.Fatal(err)
	}
	if b.newTabs != 1 || b.newLoads[0].URL != "https://drive.example/" {
		t.Fatalf("drive navigate newTabs=%d loads=%v", b.newTabs, b.newLoads)
	}
	if s.navCalls != 0 {
		t.Fatalf("the dirty page was navigated in place %d times", s.navCalls)
	}
}

// DirtyDocumentTabs names the tabs an agent-driven close must refuse.
func TestDirtyDocumentTabs(t *testing.T) {
	app, b, _, _, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	docWrite(t, dir, "b.txt", "plain")
	ctx := context.Background()

	res, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	app.SetDocumentDirty(docLabelOf(t, res.Page.URL), true)
	if _, err := app.OpenDocument(ctx, "c1", "b.txt"); err != nil {
		t.Fatal(err)
	}

	dirty, err := app.DirtyDocumentTabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(dirty) != 1 || dirty[0] != "t1" {
		t.Fatalf("dirty tabs = %v, want [t1]", dirty)
	}
	_ = b
}

// The native bridge follows the same rules: navigate opens a new tab,
// history and reload refuse.
func TestNativeDirtyDocument(t *testing.T) {
	app, conn, _, _ := nativeFixture(t)
	dir := t.TempDir()
	docWrite(t, dir, "a.html", "<html><body>hi</body></html>")
	app.UseDocuments(&docFiles{dir: dir}, &docStore{}, 8399)
	nb := conn.live(t)
	ctx := context.Background()

	res, err := app.OpenDocument(ctx, "c1", "a.html")
	if err != nil {
		t.Fatal(err)
	}
	label := docLabelOf(t, res.Page.URL)
	app.SetDocumentDirty(label, true)

	if _, err := app.Navigate(ctx, "c1", "https://example.com/"); err != nil {
		t.Fatal(err)
	}
	tabs, err := nb.List(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tabs) != 2 {
		t.Fatalf("native tabs = %d, want 2 — the dirty tab kept its page", len(tabs))
	}
	if tabs[1].Page.URL != "https://example.com/" {
		t.Fatalf("new tab url = %q", tabs[1].Page.URL)
	}

	// Select the dirty tab so it is current again.
	app.selectNativeTab("c1", dservice.NativeBrowserTab{ID: tabs[0].ID, Page: tabs[0].Page})

	if _, err := app.History(ctx, "c1", -1); err == nil {
		t.Fatal("native back on a dirty document tab succeeded")
	} else {
		requireUnsavedEdits(t, err)
	}
	if _, err := app.ReloadPage(ctx, "c1", false); err == nil {
		t.Fatal("native ReloadPage on a dirty document tab succeeded")
	} else {
		requireUnsavedEdits(t, err)
	}
	if err := app.Reload(ctx, "c1", false); err == nil {
		t.Fatal("native Reload on a dirty document tab succeeded")
	} else {
		requireUnsavedEdits(t, err)
	}
	// Stop loading is not guarded — it cannot lose edits.
	if err := app.StopLoading(ctx, "c1"); err != nil {
		t.Fatalf("native stop on a dirty document tab: %v", err)
	}
}

// dirtyDriveSession is the viewer-drive fake whose page sits on a
// document host.
type dirtyDriveSession struct {
	inputSession
	page         dservice.BrowserPage
	navCalls     int
	historyCalls int
	reloadCalls  int
}

func (s *dirtyDriveSession) Page() dservice.BrowserPage { return s.page }
func (s *dirtyDriveSession) Navigate(context.Context, dservice.BrowserLoad) error {
	s.navCalls++
	return nil
}
func (s *dirtyDriveSession) History(context.Context, int) error {
	s.historyCalls++
	return nil
}
func (s *dirtyDriveSession) Reload(context.Context, dservice.BrowserReload) error {
	s.reloadCalls++
	return nil
}
