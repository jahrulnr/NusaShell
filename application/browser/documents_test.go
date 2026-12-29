package appbrowser

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// docStore is the in-memory BrowserDocuments the document tests share.
type docStore struct {
	mu   sync.Mutex
	docs []drepo.BrowserDocument
}

func (s *docStore) Load(context.Context) ([]drepo.BrowserDocument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]drepo.BrowserDocument(nil), s.docs...), nil
}

func (s *docStore) Save(_ context.Context, docs []drepo.BrowserDocument) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.docs = append([]drepo.BrowserDocument(nil), docs...)
	return nil
}

func (s *docStore) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.docs)
}

// docFiles serves files from one directory and answers a settable
// machine — the environment target the capability records.
type docFiles struct {
	dir     string
	machine string
}

func (f *docFiles) Open(_ context.Context, _, path string) (io.ReadCloser, fs.FileInfo, string, error) {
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

func (f *docFiles) Anchor(context.Context, string, string) (drepo.WorkspaceSession, string, error) {
	return nil, "", apperror.New(501, "anchor is the listener's, not the test's", nil)
}

func (f *docFiles) Machine(context.Context, string) (string, error) { return f.machine, nil }

func docWrite(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, name)
}

// docSession is the chromedp-path BrowserSession the document tests
// drive: a page the fake Navigate commits, an Eval that answers the
// ready mark, and a counted screenshot. holdCommit keeps the old
// address until commit — the headless tab's real behavior while the
// new document loads.
type docSession struct {
	dservice.BrowserSession
	page         dservice.BrowserPage
	navigated    int
	evals        int
	holdCommit   bool
	pending      string
	historyCalls int
	reloadCalls  int
}

func (s *docSession) Page() dservice.BrowserPage { return s.page }
func (s *docSession) Profile() string            { return "default" }
func (s *docSession) State() dservice.BrowserState {
	return dservice.BrowserState{Page: s.page}
}
func (s *docSession) Navigate(_ context.Context, load dservice.BrowserLoad) error {
	s.navigated++
	if s.holdCommit {
		s.pending = load.URL
		return nil
	}
	s.page = dservice.BrowserPage{URL: load.URL, Title: load.URL, Width: 1280, Height: 800}
	return nil
}

// commit lands the held navigation — the moment the real tab's URL
// changes to the document's host.
func (s *docSession) commit() {
	if s.pending == "" {
		return
	}
	s.page = dservice.BrowserPage{URL: s.pending, Title: s.pending, Width: 1280, Height: 800}
	s.pending = ""
}
func (s *docSession) Eval(context.Context, string) (json.RawMessage, error) {
	s.evals++
	return json.RawMessage("true"), nil
}
func (s *docSession) Screenshot(context.Context) ([]byte, error) { return []byte("JPEG"), nil }
func (s *docSession) History(context.Context, int) error {
	s.historyCalls++
	return nil
}
func (s *docSession) Reload(context.Context, dservice.BrowserReload) error {
	s.reloadCalls++
	return nil
}

// docTab is one of docBrowser's tabs.
type docTab struct {
	id string
	s  *docSession
}

// docBrowser is the chromedp-path Browser fake: an ordered tab list a
// test reads and rewrites, with SelectTab and NewTab counted.
type docBrowser struct {
	dservice.Browser
	mu       sync.Mutex
	tabs     []*docTab
	active   int
	seq      int
	onLoadFn func(dservice.BrowserLoaded)
	selected []string
	newTabs  int
	newLoads []dservice.BrowserLoad
}

func (b *docBrowser) addTabLocked(url string) *docSession {
	b.seq++
	s := &docSession{page: dservice.BrowserPage{URL: url, Title: url, Width: 1280, Height: 800}}
	b.tabs = append(b.tabs, &docTab{id: "t" + strconv.Itoa(b.seq), s: s})
	b.active = len(b.tabs) - 1
	return s
}

func (b *docBrowser) OnLogin(func(dservice.BrowserLoginCapture)) {}
func (b *docBrowser) OnLoad(fn func(dservice.BrowserLoaded)) {
	b.mu.Lock()
	b.onLoadFn = fn
	b.mu.Unlock()
}
func (b *docBrowser) Open(context.Context, string) (dservice.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.tabs) == 0 {
		b.addTabLocked("")
	}
	return b.tabs[b.active].s, nil
}
func (b *docBrowser) Session(string) (dservice.BrowserSession, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.tabs) == 0 {
		return nil, false
	}
	return b.tabs[b.active].s, true
}
func (b *docBrowser) Tabs(string) []dservice.BrowserTab {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]dservice.BrowserTab, 0, len(b.tabs))
	for i, t := range b.tabs {
		p := t.s.Page()
		out = append(out, dservice.BrowserTab{ID: t.id, URL: p.Address(), Title: p.Title, Active: i == b.active})
	}
	return out
}
func (b *docBrowser) TabHolding(_, address string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	held := ""
	for i, t := range b.tabs {
		if !t.s.Page().Holds(address) {
			continue
		}
		if i == b.active {
			return t.id, true
		}
		held = t.id
	}
	return held, held != ""
}
func (b *docBrowser) SelectTab(_ string, id string) (dservice.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, t := range b.tabs {
		if t.id == id {
			b.active = i
			b.selected = append(b.selected, id)
			return t.s, nil
		}
	}
	return nil, apperror.NewNotFoundError("browser tab "+id, nil)
}
func (b *docBrowser) NewTab(_ context.Context, _ string, load dservice.BrowserLoad) (dservice.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.newTabs++
	b.newLoads = append(b.newLoads, load)
	return b.addTabLocked(load.URL), nil
}
func (b *docBrowser) CloseTab(_ string, id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, t := range b.tabs {
		if t.id == id {
			b.tabs = append(b.tabs[:i], b.tabs[i+1:]...)
			if b.active >= len(b.tabs) {
				b.active = len(b.tabs) - 1
			}
			return nil
		}
	}
	return apperror.NewNotFoundError("browser tab "+id, nil)
}
func (b *docBrowser) Close(string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tabs, b.active = nil, 0
}
func (b *docBrowser) SwitchProfile(context.Context, string, string) (dservice.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// publishReplace: the tabs come back under new ids on the same pages.
	activePage := dservice.BrowserPage{}
	if b.active >= 0 && b.active < len(b.tabs) {
		activePage = b.tabs[b.active].s.page
	}
	var pages []dservice.BrowserPage
	for _, t := range b.tabs {
		pages = append(pages, t.s.page)
	}
	b.tabs = nil
	for _, p := range pages {
		b.seq++
		b.tabs = append(b.tabs, &docTab{id: "t" + strconv.Itoa(b.seq), s: &docSession{page: p}})
	}
	for i, t := range b.tabs {
		if t.s.page.Address() == activePage.Address() {
			b.active = i
		}
	}
	if len(b.tabs) == 0 {
		return nil, apperror.NewNotFoundError("browser session", nil)
	}
	return b.tabs[b.active].s, nil
}
func (b *docBrowser) Profiles() []dservice.BrowserProfile {
	return []dservice.BrowserProfile{{Name: "default"}}
}
func (b *docBrowser) Shutdown() {}

func (b *docBrowser) tabCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.tabs)
}

// docHistory records the visits recordVisit keeps.
type docHistory struct {
	mu      sync.Mutex
	records []string
}

func (h *docHistory) Record(_ context.Context, _, url, _ string, _ time.Time) error {
	h.mu.Lock()
	h.records = append(h.records, url)
	h.mu.Unlock()
	return nil
}
func (h *docHistory) Search(context.Context, string, string, int) ([]drepo.BrowserVisit, error) {
	return nil, nil
}
func (h *docHistory) DeleteProfile(context.Context, string) error { return nil }

func (h *docHistory) len() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.records)
}

// docFixture wires an App on the chromedp fake with documents served
// from dir on port 8399.
func docFixture(t *testing.T) (*App, *docBrowser, *docFiles, *docStore, string) {
	t.Helper()
	dir := t.TempDir()
	b := &docBrowser{}
	files := &docFiles{dir: dir}
	store := &docStore{}
	app := New(b, nil, nil, nil)
	app.UseDocuments(files, store, 8399)
	return app, b, files, store, dir
}

// docLabelOf pulls the capability label out of a document address.
func docLabelOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("document address %q: %v", raw, err)
	}
	label, ok := dservice.DocumentHostLabel(u.Host)
	if !ok {
		t.Fatalf("%q is not a document host", raw)
	}
	return label
}

func docAddr(label string) string { return "http://" + label + ":8399/" }

func requireEnded(t *testing.T, err error) {
	t.Helper()
	ae := apperror.As(err)
	if ae == nil || ae.StatusCode() != 404 {
		t.Fatalf("err = %v, want a 404", err)
	}
}

// The same file opened twice mints one capability and keeps one tab:
// the second open selects the holder without a reload.
func TestOpenDocumentReusesCapabilityAndTab(t *testing.T) {
	app, b, _, store, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	ctx := context.Background()

	res, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Page.URL, ".localhost:8399") {
		t.Fatalf("page URL = %q, want the capability host", res.Page.URL)
	}
	label := docLabelOf(t, res.Page.URL)
	if store.len() != 1 {
		t.Fatalf("store records = %d, want 1", store.len())
	}
	if n := b.tabCount(); n != 1 {
		t.Fatalf("tabs = %d, want 1", n)
	}

	res2, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if got := docLabelOf(t, res2.Page.URL); got != label {
		t.Fatalf("second open minted %q, want the same capability %q", got, label)
	}
	if store.len() != 1 {
		t.Fatalf("store records = %d after reuse, want 1", store.len())
	}
	if n := b.tabCount(); n != 1 {
		t.Fatalf("tabs = %d after reuse, want 1", n)
	}
	if len(b.selected) != 1 || b.selected[0] != "t1" {
		t.Fatalf("SelectTab = %v, want the held tab t1", b.selected)
	}
	if b.tabs[0].s.navigated != 1 {
		t.Fatalf("navigations = %d, want 1 — reuse must not reload", b.tabs[0].s.navigated)
	}
}

// A current tab showing a dirty document sends the open to a new tab.
func TestOpenDocumentDirtyCurrentOpensNewTab(t *testing.T) {
	app, b, _, _, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	docWrite(t, dir, "b.txt", "plain text")
	ctx := context.Background()

	res, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	labelA := docLabelOf(t, res.Page.URL)
	app.SetDocumentDirty(labelA, true)

	resB, err := app.OpenDocument(ctx, "c1", "b.txt")
	if err != nil {
		t.Fatal(err)
	}
	labelB := docLabelOf(t, resB.Page.URL)
	if labelA == labelB {
		t.Fatal("a second file must mint its own capability")
	}
	if b.newTabs != 1 {
		t.Fatalf("NewTab calls = %d, want 1 — the dirty tab keeps its page", b.newTabs)
	}
	if n := b.tabCount(); n != 2 {
		t.Fatalf("tabs = %d, want 2", n)
	}
	if b.tabs[0].s.navigated != 1 {
		t.Fatalf("first tab navigations = %d, want 1 — it was not navigated away", b.tabs[0].s.navigated)
	}
	doc, err := app.Document(ctx, labelB)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Kind != dservice.ViewerText || doc.ConversationID != "c1" {
		t.Fatalf("Document = %+v", doc)
	}
}

// Document answers 404 for an unknown label, a moved machine, and a
// capability whose last tab closed — and stays alive while a recorded
// tab id remains, even after that tab navigated away.
func TestDocumentEnded(t *testing.T) {
	app, b, files, _, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	ctx := context.Background()

	res, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	label := docLabelOf(t, res.Page.URL)

	if _, err := app.Document(ctx, "d-0123456789abcdef0123456789abcdef.localhost"); err == nil {
		t.Fatal("unknown label answered a document")
	} else {
		requireEnded(t, err)
	}

	doc, err := app.Document(ctx, label)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Path != filepath.Join(dir, "a.pdf") || doc.Kind != dservice.ViewerPDF || doc.Machine != "" {
		t.Fatalf("Document = %+v", doc)
	}

	files.machine = "vm1"
	if _, err := app.Document(ctx, label); err == nil {
		t.Fatal("a moved machine answered a document")
	} else {
		requireEnded(t, err)
	}
	files.machine = ""

	// The tab navigates away but stays open: the recorded id keeps the
	// capability alive.
	b.mu.Lock()
	b.tabs[0].s.page = dservice.BrowserPage{URL: "https://example.com/", Title: "x"}
	b.mu.Unlock()
	if _, err := app.Document(ctx, label); err != nil {
		t.Fatalf("a recorded tab id must keep the capability alive: %v", err)
	}

	// Closing that tab ends it.
	if err := app.CloseTab(ctx, "c1", "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Document(ctx, label); err == nil {
		t.Fatal("a closed last tab answered a document")
	} else {
		requireEnded(t, err)
	}
}

// R1: the headless tab keeps its old address until the document
// commits, so the first listener request can arrive before any tab
// shows the host — a capability no tab was recorded showing yet is
// still live, and once a tab is seen the recorded id carries it.
func TestDocumentLiveBeforeCommit(t *testing.T) {
	app, b, _, _, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	ctx := context.Background()

	// The one tab sits on another page and holds its address through
	// the navigation until commit.
	sess, err := b.Open(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	ds := sess.(*docSession)
	ds.page = dservice.BrowserPage{URL: "https://example.com/", Title: "x", Width: 1280, Height: 800}
	ds.holdCommit = true

	if _, err := app.OpenDocument(ctx, "c1", "a.pdf"); err != nil {
		t.Fatal(err)
	}
	label := docLabelOf(t, ds.pending)

	// The tab still shows example.com; the capability answers anyway.
	doc, err := app.Document(ctx, label)
	if err != nil {
		t.Fatalf("Document before commit = %v, want the capability live", err)
	}
	if doc.Path != filepath.Join(dir, "a.pdf") || doc.Kind != dservice.ViewerPDF {
		t.Fatalf("Document = %+v", doc)
	}

	// Once the tab commits, the recorded id keeps it live — and closing
	// that tab ends it as before.
	ds.commit()
	if _, err := app.Document(ctx, label); err != nil {
		t.Fatalf("Document after commit = %v", err)
	}
	if err := app.CloseTab(ctx, "c1", "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Document(ctx, label); err == nil {
		t.Fatal("a closed last tab answered a document")
	} else {
		requireEnded(t, err)
	}
}

// A profile switch reopens the document tab under a new id on the same
// address; the capability lives because a tab shows the host again.
func TestDocumentSurvivesProfileSwitch(t *testing.T) {
	app, _, _, _, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	ctx := context.Background()

	res, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	label := docLabelOf(t, res.Page.URL)

	if _, err := app.Profile(ctx, "c1", "work"); err != nil {
		t.Fatal(err)
	}
	doc, err := app.Document(ctx, label)
	if err != nil {
		t.Fatalf("profile switch ended the capability: %v", err)
	}
	if doc.Path != filepath.Join(dir, "a.pdf") {
		t.Fatalf("Document path = %q", doc.Path)
	}
}

// PresentPage and PresentText never leak the capability host: addresses
// become the file's path and a title naming the label becomes the base
// name; sibling assets keep their folder-relative part.
func TestDocumentPresentation(t *testing.T) {
	app, _, _, _, dir := docFixture(t)
	absPDF := docWrite(t, dir, "deck.pdf", "%PDF-1.4 fake")
	absHTML := docWrite(t, dir, "site.html", "<html>hi</html>")
	ctx := context.Background()

	resPDF, err := app.OpenDocument(ctx, "c1", "deck.pdf")
	if err != nil {
		t.Fatal(err)
	}
	resHTML, err := app.OpenDocument(ctx, "c1", "site.html")
	if err != nil {
		t.Fatal(err)
	}
	urlPDF, urlHTML := resPDF.Page.URL, resHTML.Page.URL
	if !strings.Contains(urlHTML, "/site.html") {
		t.Fatalf("html document URL = %q, want the escaped file name", urlHTML)
	}

	// Status presents the page; Tabs presents the tab list.
	st, ok, err := app.Status(ctx, "c1")
	if err != nil || !ok {
		t.Fatalf("Status = %v, %v", ok, err)
	}
	if st.Page.URL != absHTML || st.Page.File != absHTML {
		t.Fatalf("presented page = %+v, want the html file's path", st.Page)
	}
	tabs, err := app.Tabs(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	var docTab *dservice.BrowserTab
	for i := range tabs {
		if tabs[i].File != "" {
			docTab = &tabs[i]
		}
	}
	if docTab == nil || docTab.URL != absHTML {
		t.Fatalf("tabs = %+v, want the document tab presented as %q", tabs, absHTML)
	}

	// Title carrying the label reads as the file's base name.
	p := dservice.BrowserPage{URL: urlPDF, Title: "see " + docLabelOf(t, urlPDF) + " now"}
	got := app.PresentPage(p)
	if got.Title != "deck.pdf" || got.URL != absPDF || got.File != absPDF {
		t.Fatalf("presented page = %+v, want path, file, and base-name title", got)
	}
	if strings.Contains(got.Title, ".localhost") {
		t.Fatal("title leaked the capability host")
	}

	// Pending and error addresses present too.
	p = dservice.BrowserPage{
		URL:        "https://example.com/",
		PendingURL: urlPDF,
		Error:      &dservice.BrowserLoadError{URL: urlHTML, Code: "ERR_FAILED"},
	}
	got = app.PresentPage(p)
	if got.PendingURL != absPDF || got.Error == nil || got.Error.URL != absHTML || got.File != absPDF {
		t.Fatalf("presented page = %+v", got)
	}

	// Free text: the capability's own address is the file; a sibling
	// asset keeps its path relative to the file's folder.
	assetPDF := urlPDF + "img/deck.png"
	assetHTML := strings.TrimSuffix(urlHTML, "/site.html") + "/css/site.css"
	text := "open " + urlPDF + " then " + assetPDF + " and " + urlHTML + " + " + assetHTML
	want := "open " + absPDF + " then " + filepath.Join(dir, "img", "deck.png") + " and " + absHTML + " + " + filepath.Join(dir, "css", "site.css")
	if got := app.PresentText(text); got != want {
		t.Fatalf("PresentText =\n%s\nwant\n%s", got, want)
	}
	if strings.Contains(app.PresentText(text), ".localhost") {
		t.Fatal("text leaked the capability host")
	}
}

// A document host never lands in the visit history.
func TestDocumentHostSkipsHistory(t *testing.T) {
	app, b, _, _, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	h := &docHistory{}
	app.UseHistory(h)
	ctx := context.Background()

	res, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	fn := b.onLoadFn
	b.mu.Unlock()
	if fn == nil {
		t.Fatal("OnLoad was never registered")
	}
	fn(dservice.BrowserLoaded{ConversationID: "c1", Profile: "default", URL: res.Page.URL, Title: "doc"})
	if h.len() != 0 {
		t.Fatalf("history records = %d, want 0 for a document host", h.len())
	}
	fn(dservice.BrowserLoaded{ConversationID: "c1", Profile: "default", URL: "https://example.com/", Title: "x"})
	if h.len() != 1 {
		t.Fatalf("history records = %d, want 1 for a web page", h.len())
	}
}

// OpenDocumentTab reuses the holding tab or opens a new one — the
// current tab is never navigated for the owner.
func TestOpenDocumentTab(t *testing.T) {
	app, b, _, _, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	ctx := context.Background()

	opened, err := app.OpenDocumentTab(ctx, "c1", "a.pdf")
	if err != nil || !opened {
		t.Fatalf("first OpenDocumentTab = %v, %v; want a new tab", opened, err)
	}
	if b.newTabs != 1 || len(b.newLoads) != 1 || b.newLoads[0].Wait {
		t.Fatalf("new tab load = %+v (tabs %d), want one unawaited load", b.newLoads, b.newTabs)
	}

	opened, err = app.OpenDocumentTab(ctx, "c1", "a.pdf")
	if err != nil || opened {
		t.Fatalf("second OpenDocumentTab = %v, %v; want the held tab", opened, err)
	}
	if b.newTabs != 1 {
		t.Fatalf("NewTab calls = %d, want still 1", b.newTabs)
	}
	if len(b.selected) == 0 {
		t.Fatal("the held tab was not selected")
	}
}

// The address bar refuses an absolute local path: files open through the
// file view, not as addresses.
func TestAddressTargetRefusesLocalPath(t *testing.T) {
	for _, raw := range []string{"/etc/passwd", "/tmp/a b.pdf", "~/notes.md", "~\\notes.md", "C:\\dir\\f.txt", "c:/dir/f.txt", "D:\\x", "\\\\server\\share"} {
		if got, err := addressTarget(raw); err == nil {
			t.Fatalf("%s = %s, want the file-view refusal", raw, got)
		} else if ae := apperror.As(err); ae == nil || ae.StatusCode() != 400 {
			t.Fatalf("%s: err = %v, want a 400", raw, err)
		}
	}
	// A protocol-relative URL and ordinary text keep their answers.
	if got, err := addressTarget("//example.com"); err != nil || !strings.HasPrefix(got, "https://www.google.com/search") {
		t.Fatalf("//example.com = %s, %v; want the search it always was", got, err)
	}
}

// nativeDocFixture wires the Desktop bridge fake with documents.
func nativeDocFixture(t *testing.T) (*App, *nativeFake, *docFiles, *docStore, string) {
	t.Helper()
	app, conn, _, _ := nativeFixture(t)
	dir := t.TempDir()
	files := &docFiles{dir: dir}
	store := &docStore{}
	app.UseDocuments(files, store, 8399)
	return app, conn.live(t), files, store, dir
}

// nativeReady makes every Evaluate answer the ready mark true.
func nativeReady(nb *nativeFake) {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	nb.evalFunc = func(string, bool, bool) (json.RawMessage, error) {
		return json.RawMessage("true"), nil
	}
}

// On the Desktop bridge the same rules hold: reuse selects without a
// reload, a dirty current tab opens a new one, and OpenDocumentTab never
// navigates the current tab.
func TestNativeOpenDocument(t *testing.T) {
	app, nb, _, _, dir := nativeDocFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	docWrite(t, dir, "b.txt", "plain text")
	ctx := context.Background()
	nativeReady(nb)

	res, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	labelA := docLabelOf(t, res.Page.URL)
	if nb.count("Open") != 1 {
		t.Fatalf("Open calls = %d, want the first tab", nb.count("Open"))
	}

	// Reuse: the held tab is shown, nothing navigates or opens.
	nb.reset()
	if _, err := app.OpenDocument(ctx, "c1", "a.pdf"); err != nil {
		t.Fatal(err)
	}
	if nb.count("Navigate") != 0 || nb.count("Open") != 0 || !nb.called("Show") {
		t.Fatalf("reuse calls = nav:%d open:%d show:%v", nb.count("Navigate"), nb.count("Open"), nb.called("Show"))
	}

	// Dirty current tab: the next file opens a new tab.
	app.SetDocumentDirty(labelA, true)
	nb.reset()
	resB, err := app.OpenDocument(ctx, "c1", "b.txt")
	if err != nil {
		t.Fatal(err)
	}
	labelB := docLabelOf(t, resB.Page.URL)
	if labelA == labelB {
		t.Fatal("a second file must mint its own capability")
	}
	if nb.count("Open") != 1 {
		t.Fatalf("Open calls = %d, want a new tab for the dirty current", nb.count("Open"))
	}
	if load, ok := lastLoad(nb, "Navigate"); !ok || !strings.Contains(load.URL, labelB) {
		t.Fatalf("new tab load = %+v, want the second capability", load)
	}

	// OpenDocumentTab on the held file selects; on a fresh file opens
	// without waiting.
	nb.reset()
	opened, err := app.OpenDocumentTab(ctx, "c1", "b.txt")
	if err != nil || opened {
		t.Fatalf("OpenDocumentTab held = %v, %v", opened, err)
	}
	if nb.count("Open") != 0 || !nb.called("Show") {
		t.Fatalf("held OpenDocumentTab = open:%d show:%v", nb.count("Open"), nb.called("Show"))
	}
}

// Rule 9: a Desktop tab still parked on a document host whose capability
// died with the last process gets a fresh one — unless the record says
// the document is dirty.
func TestNativeDocumentRevive(t *testing.T) {
	app, nb, _, store, dir := nativeDocFixture(t)
	docWrite(t, dir, "old.pdf", "%PDF-1.4 fake")
	staleLabel := "d-" + strings.Repeat("ab", 16) + ".localhost"
	store.docs = []drepo.BrowserDocument{{
		Key:            dservice.Revision([]byte(staleLabel)),
		ConversationID: "c1",
		Path:           "old.pdf",
	}}
	nb.mu.Lock()
	nb.tabs["c1"] = []dservice.NativeBrowserTab{{
		ID:   "tab-1",
		Page: dservice.BrowserPage{URL: docAddr(staleLabel), Title: "old"},
	}}
	nb.mu.Unlock()
	ctx := context.Background()
	nativeReady(nb)

	if _, err := app.Tabs(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	load, ok := lastLoad(nb, "Navigate")
	if !ok {
		t.Fatal("the stale tab was never navigated to a fresh capability")
	}
	newLabel := docLabelOf(t, load.URL)
	if newLabel == staleLabel {
		t.Fatal("revive must mint a fresh label, not reuse the dead one")
	}
	if _, err := app.Document(ctx, newLabel); err != nil {
		t.Fatalf("the revived capability does not resolve: %v", err)
	}
	if _, err := app.Document(ctx, staleLabel); err == nil {
		t.Fatal("the dead label still resolves")
	} else {
		requireEnded(t, err)
	}
	if store.len() != 2 {
		t.Fatalf("store records = %d, want the stale plus the revived", store.len())
	}
}

// A dirty record is never revived: the tab keeps its dead address.
func TestNativeDocumentReviveSkipsDirty(t *testing.T) {
	app, nb, _, store, dir := nativeDocFixture(t)
	docWrite(t, dir, "old.pdf", "%PDF-1.4 fake")
	staleLabel := "d-" + strings.Repeat("cd", 16) + ".localhost"
	store.docs = []drepo.BrowserDocument{{
		Key:            dservice.Revision([]byte(staleLabel)),
		ConversationID: "c1",
		Path:           "old.pdf",
		Dirty:          true,
	}}
	nb.mu.Lock()
	nb.tabs["c1"] = []dservice.NativeBrowserTab{{
		ID:   "tab-1",
		Page: dservice.BrowserPage{URL: docAddr(staleLabel), Title: "old"},
	}}
	nb.mu.Unlock()
	ctx := context.Background()

	nb.reset()
	if _, err := app.Tabs(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	if nb.count("Navigate") != 0 {
		t.Fatalf("Navigate calls = %d, want none for a dirty record", nb.count("Navigate"))
	}
	if store.len() != 1 {
		t.Fatalf("store records = %d, want no revived record", store.len())
	}
}

// App.Close revokes the thread's capabilities: memory and store.
func TestCloseRevokesDocuments(t *testing.T) {
	app, _, _, store, dir := docFixture(t)
	docWrite(t, dir, "a.pdf", "%PDF-1.4 fake")
	ctx := context.Background()

	res, err := app.OpenDocument(ctx, "c1", "a.pdf")
	if err != nil {
		t.Fatal(err)
	}
	label := docLabelOf(t, res.Page.URL)
	if store.len() != 1 {
		t.Fatalf("store records = %d", store.len())
	}

	app.Close("c1")
	if _, err := app.Document(ctx, label); err == nil {
		t.Fatal("a revoked capability still resolves")
	} else {
		requireEnded(t, err)
	}
	if store.len() != 0 {
		t.Fatalf("store records = %d after Close, want 0", store.len())
	}
}

// A document host no live capability covers — ended at restart, or one
// whose document stayed dirty — still names its file through the
// store's record; a host with no record presents as empty, never as a
// dead capability URL.
func TestStaleDocumentHostPresentsFileFromStore(t *testing.T) {
	app, _, files, store, dir := docFixture(t)
	abs := docWrite(t, dir, "deck.pdf", "%PDF-1.4 fake")
	ctx := context.Background()

	res, err := app.OpenDocument(ctx, "c1", "deck.pdf")
	if err != nil {
		t.Fatal(err)
	}
	label := docLabelOf(t, res.Page.URL)

	// Restart: a fresh app over the same store knows no capability.
	restarted := New(&docBrowser{}, nil, nil, nil)
	restarted.UseDocuments(files, store, 8399)

	p := restarted.PresentPage(dservice.BrowserPage{
		URL:   docAddr(label),
		Title: "deck on " + label,
	})
	if p.URL != abs || p.File != abs || p.Title != "deck.pdf" {
		t.Fatalf("stale host presented as %+v, want the file's path", p)
	}

	// A sibling asset keeps its folder-relative part.
	text := "see " + docAddr(label) + "img/deck.png and " + docAddr(label)
	want := "see " + filepath.Join(dir, "img", "deck.png") + " and " + abs
	if got := restarted.PresentText(text); got != want {
		t.Fatalf("PresentText = %q, want %q", got, want)
	}

	// A host with no store record presents as nothing.
	ghost := "d-" + strings.Repeat("0", 32) + ".localhost"
	p = restarted.PresentPage(dservice.BrowserPage{URL: docAddr(ghost)})
	if p.URL != "" || p.File != "" {
		t.Fatalf("unrecorded host presented as %+v, want empty", p)
	}
	if got := restarted.PresentText("open " + docAddr(ghost)); strings.Contains(got, ".localhost") {
		t.Fatalf("unrecorded host leaked in text: %q", got)
	}
}
