package appbrowser

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DocumentFiles is the file side of document browsing: Open reads the
// file under ConversationApp.OpenFile's rules and answers its absolute
// path, Anchor confines a session to the file's folder, and Machine
// names the environment target the thread's files live on.
type DocumentFiles interface {
	Open(ctx context.Context, convID, path string) (io.ReadCloser, fs.FileInfo, string, error)
	Anchor(ctx context.Context, convID, abs string) (drepo.WorkspaceSession, string, error)
	Machine(ctx context.Context, convID string) (string, error)
}

// Document is what a capability covers: the file on its machine, shown
// by which viewer, owned by which thread.
type Document struct {
	ConversationID string
	Path           string
	Machine        string
	Kind           dservice.ViewerKind
}

// ErrDocumentEnded is the cause a dead capability's 404 carries — the
// listener tells it from a file's own 404 (missing, unreadable) by it.
var ErrDocumentEnded = errors.New("the document view has ended")

// ErrUnsavedEdits is the 409 a guarded exit answers while a document
// tab carries the owner's unsaved edits: navigation, reload, history,
// and agent-driven closes all refuse with it.
var ErrUnsavedEdits = apperror.NewCoded(http.StatusConflict, "unsaved_edits",
	"This tab has unsaved edits by the owner. Use another tab, or ask the owner to save.", nil)

// documentEnded is the one answer a dead capability gives.
func documentEnded() error {
	return apperror.NewCoded(http.StatusNotFound, "document_ended",
		"This file view has ended. Open the file again.", ErrDocumentEnded)
}

// documentCap is one live capability: the label its host name carries,
// the file it covers, and the tab ids seen showing it.
type documentCap struct {
	label   string // d-<32 hex>.localhost
	key     string // sha256 hex of label — the store's key
	convID  string
	path    string
	machine string
	kind    dservice.ViewerKind
	name    string // the file's base name, for the HTML address
	port    int
	dirty   bool
	tabs    map[string]bool
	urlRe   *regexp.Regexp // http://<label>:<port>[/…] for PresentText
}

// documentCaps is the registry UseDocuments installs: the live
// capabilities by label and by (thread, machine, path), plus the store
// keys rule 9 already revived this run.
type documentCaps struct {
	files   DocumentFiles
	store   drepo.BrowserDocuments
	port    int
	byLabel map[string]*documentCap
	byFile  map[string]string
	revived map[string]string
	// stored mirrors the store's records by key so presentation can
	// name a file whose capability is not live; storedOK says the
	// mirror has loaded at least once. Both live under storeMu.
	stored   map[string]drepo.BrowserDocument
	storedOK bool
	// staleRe matches any document host on this listener's port —
	// live or not — for PresentText's ended-capability pass.
	staleRe *regexp.Regexp
	// storeMu serializes the store's load-modify-save: two writers
	// racing would otherwise lose one another's records.
	storeMu sync.Mutex
}

// UseDocuments wires file browsing: files resolves and reads the
// documents, store remembers capabilities across restarts, and port is
// the loopback port every capability host shares.
func (a *App) UseDocuments(files DocumentFiles, store drepo.BrowserDocuments, port int) {
	a.docMu.Lock()
	a.documents = &documentCaps{
		files: files, store: store, port: port,
		byLabel: map[string]*documentCap{}, byFile: map[string]string{},
		revived: map[string]string{}, stored: map[string]drepo.BrowserDocument{},
		staleRe: regexp.MustCompile(`http://d-[0-9a-f]{32}\.localhost:` +
			strconv.Itoa(port) + `(/[^\s"'<>\)\]\}` + "`" + `]*)?`),
	}
	a.docMu.Unlock()
}

// docs returns the installed registry; nil leaves document browsing
// unavailable.
func (a *App) docs() *documentCaps {
	a.docMu.Lock()
	defer a.docMu.Unlock()
	return a.documents
}

// docCapList snapshots the live capabilities for presentation.
func (a *App) docCapList() []*documentCap {
	a.docMu.Lock()
	defer a.docMu.Unlock()
	if a.documents == nil {
		return nil
	}
	out := make([]*documentCap, 0, len(a.documents.byLabel))
	for _, c := range a.documents.byLabel {
		out = append(out, c)
	}
	return out
}

// newDocumentLabel mints a capability host label: "d-" + 32 lowercase
// hex + ".localhost".
func newDocumentLabel() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "d-" + hex.EncodeToString(b[:]) + ".localhost", nil
}

// docFileKey is the reuse identity of a capability: one per thread,
// machine, and absolute path.
func docFileKey(convID, machine, path string) string {
	return convID + "\x00" + machine + "\x00" + path
}

// url is the address the capability serves: the host root, with the
// escaped file name for HTML so its folder's relatives resolve.
func (d *documentCaps) url(c *documentCap) string {
	u := "http://" + c.label + ":" + strconv.Itoa(d.port) + "/"
	if c.kind == dservice.ViewerHTML {
		return u + url.PathEscape(c.name)
	}
	return u
}

// documentKind reads the file's head and answers its viewer kind, base
// name, and absolute path — OpenFile's resolution rules throughout.
func (a *App) documentKind(ctx context.Context, convID, path string) (dservice.ViewerKind, string, string, error) {
	d := a.docs()
	if d == nil || d.files == nil {
		return "", "", "", apperror.New(http.StatusServiceUnavailable, "file browsing is unavailable", nil)
	}
	rc, info, abs, err := d.files.Open(ctx, convID, path)
	if err != nil {
		return "", "", "", err
	}
	defer rc.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(rc, head)
	return dservice.ViewerFor(info.Name(), head[:n]), info.Name(), abs, nil
}

// mintDocument registers a fresh capability for the file and remembers
// it in the store; a store failure costs restart revival, not the open.
func (a *App) mintDocument(ctx context.Context, convID, abs, machine string, kind dservice.ViewerKind, name string) (*documentCap, error) {
	d := a.docs()
	if d == nil || d.files == nil {
		return nil, apperror.New(http.StatusServiceUnavailable, "file browsing is unavailable", nil)
	}
	label, err := newDocumentLabel()
	if err != nil {
		return nil, err
	}
	c := &documentCap{
		label: label, key: dservice.Revision([]byte(label)),
		convID: convID, path: abs, machine: machine, kind: kind, name: name,
		port: d.port,
		tabs: map[string]bool{},
		urlRe: regexp.MustCompile(`http://` + regexp.QuoteMeta(label) + `:` +
			strconv.Itoa(d.port) + `(/[^\s"'<>\)\]\}` + "`" + `]*)?`),
	}
	a.docMu.Lock()
	d.byLabel[label] = c
	d.byFile[docFileKey(convID, machine, abs)] = label
	a.docMu.Unlock()
	a.saveDocument(ctx, d, drepo.BrowserDocument{
		Key: c.key, ConversationID: convID, Path: abs, Machine: machine,
	})
	return c, nil
}

// saveDocument appends or updates one record and rewrites the store,
// best-effort: the capability works without it, only restart revival
// needs the record.
func (a *App) saveDocument(ctx context.Context, d *documentCaps, rec drepo.BrowserDocument) {
	if d.store == nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	d.storeMu.Lock()
	defer d.storeMu.Unlock()
	docs, err := d.store.Load(sctx)
	if err != nil {
		slog.Warn("browser document store read failed", "err", err)
		return
	}
	found := false
	for i := range docs {
		if docs[i].Key == rec.Key {
			docs[i] = rec
			found = true
			break
		}
	}
	if !found {
		docs = append(docs, rec)
	}
	if err := d.store.Save(sctx, docs); err != nil {
		slog.Warn("browser document store write failed", "err", err)
		return
	}
	if d.storedOK {
		d.stored[rec.Key] = rec
	}
}

// storedRecord answers the store's record for a capability key — the
// sha256 of its label — loading the store once and mirroring every
// later write, so presentation can name a file whose capability is not
// live. Nil means no record: the address presents as empty.
func (d *documentCaps) storedRecord(ctx context.Context, key string) *drepo.BrowserDocument {
	if d.store == nil {
		return nil
	}
	d.storeMu.Lock()
	defer d.storeMu.Unlock()
	if !d.storedOK {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		docs, err := d.store.Load(sctx)
		cancel()
		if err != nil {
			slog.Warn("browser document store read failed", "err", err)
			return nil
		}
		d.stored = map[string]drepo.BrowserDocument{}
		for _, rec := range docs {
			d.stored[rec.Key] = rec
		}
		d.storedOK = true
	}
	if rec, ok := d.stored[key]; ok {
		out := rec
		return &out
	}
	return nil
}

// remintDocument replaces a dead capability with a fresh label for the
// same file: the old label's tabs are gone, so its address is dead.
func (a *App) remintDocument(ctx context.Context, convID string, old *documentCap) (*documentCap, error) {
	d := a.docs()
	a.docMu.Lock()
	delete(d.byLabel, old.label)
	if fkey := docFileKey(convID, old.machine, old.path); d.byFile[fkey] == old.label {
		delete(d.byFile, fkey)
	}
	a.docMu.Unlock()
	return a.mintDocument(ctx, convID, old.path, old.machine, old.kind, old.name)
}

// resolveDocument opens the file, reuses the thread's capability for it
// when one lives, and mints one otherwise. reused reports which.
func (a *App) resolveDocument(ctx context.Context, convID, path string) (*documentCap, string, bool, error) {
	d := a.docs()
	if d == nil || d.files == nil || d.port <= 0 {
		return nil, "", false, apperror.New(http.StatusServiceUnavailable, "file browsing is unavailable", nil)
	}
	kind, name, abs, err := a.documentKind(ctx, convID, path)
	if err != nil {
		return nil, "", false, err
	}
	machine, err := d.files.Machine(ctx, convID)
	if err != nil {
		return nil, "", false, err
	}
	a.docMu.Lock()
	reused := false
	var c *documentCap
	if label := d.byFile[docFileKey(convID, machine, abs)]; label != "" {
		if found := d.byLabel[label]; found != nil {
			c, reused = found, true
		}
	}
	a.docMu.Unlock()
	if c == nil {
		if c, err = a.mintDocument(ctx, convID, abs, machine, kind, name); err != nil {
			return nil, "", false, err
		}
	}
	return c, d.url(c), reused, nil
}

// documentTab is one of the thread's tabs as document logic reads it:
// raw, unpresented page state.
type documentTab struct {
	id     string
	page   dservice.BrowserPage
	active bool
}

// documentTabs lists the thread's tabs on both browser paths. It is the
// internal, unpresented view — exits present, lookups never do.
func (a *App) documentTabs(ctx context.Context, convID string) ([]documentTab, error) {
	if nb, ok := a.nativeLive(); ok {
		tabs, cur, err := a.nativeTabs(ctx, convID, nb)
		if err != nil {
			return nil, err
		}
		out := make([]documentTab, 0, len(tabs))
		for _, t := range tabs {
			out = append(out, documentTab{id: t.ID, page: t.Page, active: t.ID == cur.ID})
		}
		return out, nil
	}
	raw := a.browser.Tabs(convID)
	out := make([]documentTab, 0, len(raw))
	for _, t := range raw {
		out = append(out, documentTab{
			id: t.ID, active: t.Active,
			page: dservice.BrowserPage{URL: t.URL},
		})
	}
	return out, nil
}

// documentHostLabelOf answers the capability label a URL's host names.
func documentHostLabelOf(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", false
	}
	return dservice.DocumentHostLabel(u.Host)
}

// docPageAddresses are the addresses a page can be showing: its URL,
// the address it is still loading, and the address its failed load
// names.
func docPageAddresses(p dservice.BrowserPage) []string {
	addrs := []string{p.URL, p.PendingURL}
	if p.Error != nil {
		addrs = append(addrs, p.Error.URL)
	}
	return addrs
}

// capLive reports whether any tab still holds the capability: one
// currently shows its host — recorded as it is found — or was recorded
// showing it and is still open. Profile switches and popups keep the
// capability alive through the recorded ids; a tab that navigated away
// and closed ends it. A capability no tab was recorded showing yet is
// live: on the headless path the tab keeps its old address until the
// document commits, so the first request can arrive before any tab id
// is seen.
func (a *App) capLive(c *documentCap, tabs []documentTab) bool {
	a.docMu.Lock()
	defer a.docMu.Unlock()
	d := a.documents
	if d == nil {
		return false
	}
	live := len(c.tabs) == 0
	for _, t := range tabs {
		if c.tabs[t.id] {
			live = true
			continue
		}
		for _, addr := range docPageAddresses(t.page) {
			if label, ok := documentHostLabelOf(addr); ok && label == c.label {
				c.tabs[t.id] = true
				live = true
			}
		}
	}
	return live
}

// pageDirtyDoc reports whether the page sits on a document marked
// dirty — the tab a new document must not navigate away from.
func (a *App) pageDirtyDoc(p dservice.BrowserPage) bool {
	for _, addr := range docPageAddresses(p) {
		label, ok := documentHostLabelOf(addr)
		if !ok {
			continue
		}
		a.docMu.Lock()
		dirty := false
		if a.documents != nil {
			if c := a.documents.byLabel[label]; c != nil {
				dirty = c.dirty
			}
		}
		a.docMu.Unlock()
		if dirty {
			return true
		}
	}
	return false
}

// OpenDocument opens the file in the thread's browser for the agent:
// the tab already holding its address is selected without a reload, a
// dirty document tab sends the open to a new tab, and otherwise the
// current tab navigates. Every kind but HTML then waits — up to ten
// seconds, a timeout is not an error — for the page's ready mark before
// the screenshot.
func (a *App) OpenDocument(ctx context.Context, convID, path string) (Result, error) {
	c, u, reused, err := a.resolveDocument(ctx, convID, path)
	if err != nil {
		return Result{}, err
	}
	if nb, ok := a.nativeLive(); ok {
		return a.nativeOpenDocument(ctx, convID, c, u, reused, nb)
	}
	return a.chromedpOpenDocument(ctx, convID, c, u, reused)
}

// documentTarget resolves an open's destination: the capability —
// reminted when a reused one lost its last tab, since its address is
// then dead — its address, and the tab already holding it, nil when the
// open must navigate or open a tab. Both engines share it.
func (a *App) documentTarget(ctx context.Context, convID string, c *documentCap, u string, reused bool, tabs []documentTab) (*documentCap, string, *documentTab, error) {
	alive := a.capLive(c, tabs)
	var held *documentTab
	for i := range tabs {
		if !tabs[i].page.Holds(u) {
			continue
		}
		held = &tabs[i]
		if tabs[i].active {
			break
		}
	}
	if held == nil && reused && !alive {
		var err error
		if c, err = a.remintDocument(ctx, convID, c); err != nil {
			return nil, "", nil, err
		}
		u = a.docs().url(c)
	}
	return c, u, held, nil
}

// chromedpOpenDocument is OpenDocument on the headless path.
func (a *App) chromedpOpenDocument(ctx context.Context, convID string, c *documentCap, u string, reused bool) (Result, error) {
	tabs, err := a.documentTabs(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	c, u, held, err := a.documentTarget(ctx, convID, c, u, reused, tabs)
	if err != nil {
		return Result{}, err
	}
	if held != nil {
		s, err := a.browser.SelectTab(convID, held.id)
		if err != nil {
			return Result{}, err
		}
		return shotWithPrompt(ctx, s)
	}
	s, err := a.session(ctx, convID)
	if err != nil {
		return Result{}, err
	}
	if a.pageDirtyDoc(s.Page()) {
		s, err = a.browser.NewTab(ctx, convID, dservice.BrowserLoad{URL: u, Wait: true})
	} else {
		err = s.Navigate(ctx, dservice.BrowserLoad{URL: u, Wait: true})
	}
	if err != nil {
		return Result{}, err
	}
	a.recordDocumentTabs(c, convID)
	if c.kind != dservice.ViewerHTML {
		a.waitDocumentReady(ctx, func(ctx context.Context) (json.RawMessage, error) {
			return s.Eval(ctx, documentReadyExpr)
		})
	}
	return shotWithPrompt(ctx, s)
}

// nativeOpenDocument is OpenDocument on the Desktop bridge.
func (a *App) nativeOpenDocument(ctx context.Context, convID string, c *documentCap, u string, reused bool, nb dservice.NativeBrowser) (Result, error) {
	tabs, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	dts := make([]documentTab, 0, len(tabs))
	for _, t := range tabs {
		dts = append(dts, documentTab{id: t.ID, page: t.Page, active: t.ID == cur.ID})
	}
	c, u, held, err := a.documentTarget(ctx, convID, c, u, reused, dts)
	if err != nil {
		return Result{}, err
	}
	if held != nil {
		page, err := nb.Show(ctx, convID, held.id)
		if err != nil {
			return Result{}, a.nativeDo(convID, held.id, err)
		}
		a.selectNativeTab(convID, dservice.NativeBrowserTab{ID: held.id, Page: page})
		a.recordNativeDocumentTab(c, held.id)
		return a.nativePageResult(ctx, convID, held.id, page, nb)
	}
	var tab dservice.NativeBrowserTab
	if cur.ID != "" && a.pageDirtyDoc(cur.Page) {
		a.mu.Lock()
		profile := nativeRoomProfile(a.nativeRoomLocked(convID))
		a.mu.Unlock()
		tab, err = a.nativeOpen(ctx, convID, u, profile, true, nb)
	} else {
		tab, err = a.nativeGo(ctx, convID, u, true, nb)
	}
	if err != nil {
		return Result{}, err
	}
	a.recordNativeDocumentTab(c, tab.ID)
	if c.kind != dservice.ViewerHTML {
		a.waitNativeDocumentReady(ctx, convID, tab.ID, nb)
	}
	return a.nativePageResult(ctx, convID, tab.ID, tab.Page, nb)
}

// recordDocumentTabs notes every tab now showing the capability's host
// — the chromedp path has no tab id on its session, so it rescans.
func (a *App) recordDocumentTabs(c *documentCap, convID string) {
	tabs, err := a.documentTabs(context.Background(), convID)
	if err != nil {
		return
	}
	a.capLive(c, tabs)
}

// recordNativeDocumentTab notes a native tab the bridge just put on the
// document.
func (a *App) recordNativeDocumentTab(c *documentCap, tabID string) {
	a.docMu.Lock()
	defer a.docMu.Unlock()
	c.tabs[tabID] = true
}

// documentReadyExpr is the page's own ready mark the document listener
// sets once its viewer drew.
const documentReadyExpr = `document.documentElement.dataset.ready !== undefined`

// documentReadyWait bounds the ready-mark poll; a timeout is no error.
const documentReadyWait = 10 * time.Second

// waitDocumentReady polls eval until the page's ready mark appears, the
// deadline passes, or the call's context ends — silently either way.
func (a *App) waitDocumentReady(ctx context.Context, eval func(context.Context) (json.RawMessage, error)) {
	deadline := time.Now().Add(documentReadyWait)
	for {
		if raw, err := eval(ctx); err == nil {
			var ready bool
			if json.Unmarshal(raw, &ready) == nil && ready {
				return
			}
		}
		if !time.Now().Before(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// waitNativeDocumentReady is waitDocumentReady through the bridge's
// evaluate — live, so it answers while the page still settles.
func (a *App) waitNativeDocumentReady(ctx context.Context, convID, tabID string, nb dservice.NativeBrowser) {
	deadline := time.Now().Add(documentReadyWait)
	for {
		if raw, err := nb.Evaluate(ctx, convID, tabID, documentReadyExpr, false, true); err == nil {
			var ready bool
			if json.Unmarshal(raw, &ready) == nil && ready {
				return
			}
		}
		if !time.Now().Before(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// OpenDocumentTab opens the file for the owner: the tab already holding
// its address is selected, and otherwise a new tab opens — the current
// one is never navigated away from under them. opened reports whether a
// new tab opened; nothing waits on the load.
func (a *App) OpenDocumentTab(ctx context.Context, convID, path string) (bool, error) {
	c, u, reused, err := a.resolveDocument(ctx, convID, path)
	if err != nil {
		return false, err
	}
	if nb, ok := a.nativeLive(); ok {
		return a.nativeOpenDocumentTab(ctx, convID, c, u, reused, nb)
	}
	return a.chromedpOpenDocumentTab(ctx, convID, c, u, reused)
}

// chromedpOpenDocumentTab is OpenDocumentTab on the headless path.
func (a *App) chromedpOpenDocumentTab(ctx context.Context, convID string, c *documentCap, u string, reused bool) (bool, error) {
	tabs, err := a.documentTabs(ctx, convID)
	if err != nil {
		return false, err
	}
	c, u, held, err := a.documentTarget(ctx, convID, c, u, reused, tabs)
	if err != nil {
		return false, err
	}
	if held != nil {
		if _, err := a.browser.SelectTab(convID, held.id); err != nil {
			return false, err
		}
		a.recordDocumentTabs(c, convID)
		return false, nil
	}
	if _, err := a.browser.NewTab(ctx, convID, dservice.BrowserLoad{URL: u}); err != nil {
		return false, err
	}
	a.recordDocumentTabs(c, convID)
	return true, nil
}

// nativeOpenDocumentTab is OpenDocumentTab on the Desktop bridge.
func (a *App) nativeOpenDocumentTab(ctx context.Context, convID string, c *documentCap, u string, reused bool, nb dservice.NativeBrowser) (bool, error) {
	tabs, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return false, err
	}
	dts := make([]documentTab, 0, len(tabs))
	for _, t := range tabs {
		dts = append(dts, documentTab{id: t.ID, page: t.Page, active: t.ID == cur.ID})
	}
	c, u, held, err := a.documentTarget(ctx, convID, c, u, reused, dts)
	if err != nil {
		return false, err
	}
	if held != nil {
		page, err := nb.Show(ctx, convID, held.id)
		if err != nil {
			return false, a.nativeDo(convID, held.id, err)
		}
		a.selectNativeTab(convID, dservice.NativeBrowserTab{ID: held.id, Page: page})
		a.recordNativeDocumentTab(c, held.id)
		return false, nil
	}
	a.mu.Lock()
	profile := nativeRoomProfile(a.nativeRoomLocked(convID))
	a.mu.Unlock()
	tab, err := a.nativeOpen(ctx, convID, u, profile, false, nb)
	if err != nil {
		return false, err
	}
	a.recordNativeDocumentTab(c, tab.ID)
	return true, nil
}

// Document answers what a capability label covers — the listener's
// lookup. It is a 404 once the capability ended: an unknown label, a
// thread rebound to another machine, or no tab left that shows the host
// or was recorded showing it.
func (a *App) Document(ctx context.Context, label string) (Document, error) {
	canon, ok := dservice.DocumentHostLabel(label)
	if !ok {
		return Document{}, documentEnded()
	}
	d := a.docs()
	a.docMu.Lock()
	var c *documentCap
	if d != nil {
		c = d.byLabel[canon]
	}
	a.docMu.Unlock()
	if c == nil {
		return Document{}, documentEnded()
	}
	machine, err := d.files.Machine(ctx, c.convID)
	if err != nil {
		return Document{}, err
	}
	if machine != c.machine {
		return Document{}, documentEnded()
	}
	tabs, err := a.documentTabs(ctx, c.convID)
	if err != nil {
		return Document{}, err
	}
	if !a.capLive(c, tabs) {
		return Document{}, documentEnded()
	}
	return Document{
		ConversationID: c.convID, Path: c.path,
		Machine: c.machine, Kind: c.kind,
	}, nil
}

// SetDocumentDirty marks a capability's document as carrying unsaved
// edits — or clear once they are saved. Unknown labels are ignored.
func (a *App) SetDocumentDirty(label string, dirty bool) {
	canon, ok := dservice.DocumentHostLabel(label)
	if !ok {
		return
	}
	d := a.docs()
	a.docMu.Lock()
	var c *documentCap
	unchanged := false
	if d != nil {
		c = d.byLabel[canon]
	}
	if c != nil {
		unchanged = c.dirty == dirty
		c.dirty = dirty
	}
	a.docMu.Unlock()
	if c == nil || unchanged || d.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d.storeMu.Lock()
	defer d.storeMu.Unlock()
	docs, err := d.store.Load(ctx)
	if err != nil {
		slog.Warn("browser document store read failed", "err", err)
		return
	}
	for i := range docs {
		if docs[i].Key == c.key {
			docs[i].Dirty = dirty
			break
		}
	}
	if err := d.store.Save(ctx, docs); err != nil {
		slog.Warn("browser document store write failed", "err", err)
		return
	}
	if d.storedOK {
		if rec, ok := d.stored[c.key]; ok {
			rec.Dirty = dirty
			d.stored[c.key] = rec
		}
	}
}

// revokeDocuments ends every capability the thread holds: memory first,
// then the store's records for it.
func (a *App) revokeDocuments(convID string) {
	a.docMu.Lock()
	d := a.documents
	if d == nil {
		a.docMu.Unlock()
		return
	}
	dead := map[string]bool{}
	for label, c := range d.byLabel {
		if c.convID == convID {
			dead[label] = true
		}
	}
	for fkey, label := range d.byFile {
		if dead[label] {
			delete(d.byFile, fkey)
		}
	}
	for label := range dead {
		delete(d.byLabel, label)
	}
	for key, label := range d.revived {
		if dead[label] {
			delete(d.revived, key)
		}
	}
	a.docMu.Unlock()
	if d.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d.storeMu.Lock()
	defer d.storeMu.Unlock()
	docs, err := d.store.Load(ctx)
	if err != nil {
		return
	}
	kept := docs[:0]
	for _, rec := range docs {
		if rec.ConversationID != convID {
			kept = append(kept, rec)
		}
	}
	if err := d.store.Save(ctx, kept); err != nil {
		return
	}
	if d.storedOK {
		for key, rec := range d.stored {
			if rec.ConversationID == convID {
				delete(d.stored, key)
			}
		}
	}
}

// reviveNativeDocuments is rule 9: a Desktop tab still sitting on a
// document host whose capability died with the last process gets a
// fresh one — unless its record says the document is dirty. The store
// key is the sha256 of the label the tab shows; the label itself is
// never stored, so a fresh one is minted.
func (a *App) reviveNativeDocuments(ctx context.Context, convID string, tabs []dservice.NativeBrowserTab, nb dservice.NativeBrowser) {
	d := a.docs()
	if d == nil || d.files == nil || d.store == nil {
		return
	}
	for _, t := range tabs {
		for _, addr := range docPageAddresses(t.Page) {
			label, ok := documentHostLabelOf(addr)
			if !ok {
				continue
			}
			key := dservice.Revision([]byte(label))
			a.docMu.Lock()
			live := d.byLabel[label] != nil
			_, minted := d.revived[key]
			a.docMu.Unlock()
			if live || minted {
				continue
			}
			rec := a.documentRecord(ctx, convID, key)
			if rec == nil {
				continue
			}
			a.remintNativeDocument(ctx, convID, t, label, key, *rec, nb)
		}
	}
}

// documentRecord finds the store record a stale host label hashes to,
// belonging to this thread; nil when absent or dirty.
func (a *App) documentRecord(ctx context.Context, convID, key string) *drepo.BrowserDocument {
	d := a.docs()
	if d == nil {
		return nil
	}
	rec := d.storedRecord(ctx, key)
	if rec == nil || rec.ConversationID != convID || rec.Dirty {
		return nil
	}
	return rec
}

// remintNativeDocument mints the revived capability — reusing a live
// one for the same file when present — navigates the stale tab to it,
// and marks the store key revived so a still-committing list does not
// mint twice.
func (a *App) remintNativeDocument(ctx context.Context, convID string, tab dservice.NativeBrowserTab, staleLabel, key string, rec drepo.BrowserDocument, nb dservice.NativeBrowser) {
	d := a.docs()
	var c *documentCap
	a.docMu.Lock()
	if label := d.byFile[docFileKey(convID, rec.Machine, rec.Path)]; label != "" {
		c = d.byLabel[label]
	}
	a.docMu.Unlock()
	if c == nil {
		kind, name, abs, err := a.documentKind(ctx, convID, rec.Path)
		if err != nil {
			slog.Warn("browser document revive: file unreadable", "path", rec.Path, "err", err)
			return
		}
		if abs != rec.Path {
			rec.Path = abs
		}
		if c, err = a.mintDocument(ctx, convID, rec.Path, rec.Machine, kind, name); err != nil {
			slog.Warn("browser document revive: mint failed", "err", err)
			return
		}
	}
	u := d.url(c)
	a.docMu.Lock()
	d.revived[key] = c.label
	c.tabs[tab.ID] = true
	a.docMu.Unlock()
	page, err := nb.Navigate(ctx, convID, tab.ID, dservice.BrowserLoad{URL: u})
	if err != nil {
		slog.Warn("browser document revive: navigate failed", "tab", tab.ID, "err", nativeErr(err))
		return
	}
	a.noteNativeTab(convID, dservice.NativeBrowserTab{ID: tab.ID, Page: page})
}

// DirtyDocumentTabs lists the ids of the thread's tabs sitting on a
// document marked dirty — the set an agent-driven close must refuse;
// the owner's own closes stay allowed.
func (a *App) DirtyDocumentTabs(ctx context.Context, convID string) ([]string, error) {
	tabs, err := a.documentTabs(ctx, convID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, t := range tabs {
		if a.pageDirtyDoc(t.page) {
			out = append(out, t.id)
		}
	}
	return out, nil
}

// documentBaseName is a file path's display name on either separator.
func documentBaseName(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// documentDir is a file path's folder on either separator.
func documentDir(p string) string {
	if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
		return p[:i]
	}
	return ""
}

// PresentPage rewrites a page for owner-facing exits: an address on a
// live document host becomes the file's path, File carries it, and a
// title naming the capability label becomes the file's base name.
// Ordinary pages pass through untouched.
func (a *App) PresentPage(p dservice.BrowserPage) dservice.BrowserPage {
	caps := a.docCapList()
	var file, fileLabel, fileName string
	present := func(raw string) string {
		label, ok := documentHostLabelOf(raw)
		if !ok {
			return raw
		}
		for _, c := range caps {
			if c.label != label {
				continue
			}
			if file == "" {
				file, fileLabel, fileName = c.path, c.label, documentBaseName(c.path)
			}
			return c.path
		}
		// A host no live capability covers — ended at restart, or one
		// whose document stayed dirty — still names its file through
		// the store's record; with no record the address presents as
		// empty, never as a dead capability URL.
		if d := a.docs(); d != nil {
			if rec := d.storedRecord(context.Background(), dservice.Revision([]byte(label))); rec != nil {
				if file == "" {
					file, fileLabel, fileName = rec.Path, label, documentBaseName(rec.Path)
				}
				return rec.Path
			}
		}
		return ""
	}
	p.URL = present(p.URL)
	p.PendingURL = present(p.PendingURL)
	if p.Error != nil {
		e := *p.Error
		e.URL = present(e.URL)
		p.Error = &e
	}
	p.File = file
	if fileLabel != "" && strings.Contains(p.Title, fileLabel) {
		p.Title = fileName
	}
	return p
}

// presentTabs applies PresentPage to a tab list — the URL and title a
// document tab carries read as the file it shows.
func (a *App) presentTabs(tabs []dservice.BrowserTab) []dservice.BrowserTab {
	if len(tabs) == 0 {
		return tabs
	}
	out := make([]dservice.BrowserTab, len(tabs))
	for i, t := range tabs {
		p := a.PresentPage(dservice.BrowserPage{URL: t.URL, Title: t.Title})
		t.URL, t.Title, t.File = p.URL, p.Title, p.File
		out[i] = t
	}
	return out
}

// presentState applies presentation to a whole browser state, marks the
// foreground page NusaShell opened for the thread's agent, and flags the
// pages whose server stopped listening.
func (a *App) presentState(convID string, st dservice.BrowserState) dservice.BrowserState {
	st.Page = a.PresentPage(st.Page)
	st.Tabs = a.presentTabs(st.Tabs)
	st.AgentOpened = a.agentOpenedForeground(convID, st)
	a.agentPageStopped(convID, &st)
	return st
}

// presentDocTitle is the title half of presentation for text that is
// not a page — an annotation descriptor's title.
func (a *App) presentDocTitle(title string) string {
	for _, c := range a.docCapList() {
		if strings.Contains(title, c.label) {
			return documentBaseName(c.path)
		}
	}
	return title
}

// PresentText rewrites document addresses in free text: every
// http://<label>.localhost:<port>[/…] of a live capability becomes the
// file's path, and a sibling asset keeps its path relative to the
// file's folder.
func (a *App) PresentText(text string) string {
	d := a.docs()
	if text == "" || d == nil {
		return text
	}
	for _, c := range a.docCapList() {
		if c.urlRe == nil {
			continue
		}
		text = c.urlRe.ReplaceAllStringFunc(text, c.presentURL)
	}
	// Hosts no live capability covers still rewrite through the store —
	// a capability that ended at restart keeps naming its file — and a
	// host with no record at all presents as nothing.
	return d.staleRe.ReplaceAllStringFunc(text, func(match string) string {
		label, ok := documentHostLabelOf(match)
		if !ok {
			return match
		}
		a.docMu.Lock()
		live := d.byLabel[label] != nil
		a.docMu.Unlock()
		if live {
			return match
		}
		rec := d.storedRecord(context.Background(), dservice.Revision([]byte(label)))
		if rec == nil {
			return ""
		}
		rest := strings.TrimPrefix(match, "http://"+label+":"+strconv.Itoa(d.port))
		p := rest
		if i := strings.IndexAny(p, "?#"); i >= 0 {
			p = p[:i]
		}
		p = strings.TrimRight(p, ".,;:!?")
		if p == "" || p == "/" || p == "/"+documentBaseName(rec.Path) {
			return rec.Path
		}
		return documentDir(rec.Path) + p
	})
}

// presentURL is PresentText's replacement for one match: the
// capability's own address — root or escaped file name — becomes the
// file path; any other path on the host is a folder sibling.
func (c *documentCap) presentURL(match string) string {
	rest := strings.TrimPrefix(match, "http://"+c.label+":"+strconv.Itoa(c.port))
	p := rest
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.TrimRight(p, ".,;:!?")
	own := "/"
	if c.kind == dservice.ViewerHTML {
		own = "/" + url.PathEscape(c.name)
	}
	if p == "" || p == "/" || p == own {
		return c.path
	}
	return documentDir(c.path) + p
}
