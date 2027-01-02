package appbrowser

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// agentPagePortsFake is a controllable PortListeners: the test sets the
// listener table and the holder answers directly. listenErr fails that
// many Listen calls first — the baseline read's failure injection — and
// calls counts every Listen so a test can bound the watch's scans.
// Listeners handed out without a SocketID get a synthetic one, and the
// legacy port-keyed holder answers are served under that ID; setSockets
// is the precise path for tests that care which socket a holder owns.
type agentPagePortsFake struct {
	mu            sync.Mutex
	listeners     []dservice.ListeningPort
	holders       map[int]dservice.PortHolder
	socketHolders map[uint64][]dservice.PortHolder
	nextSocket    uint64
	listenErr     int
	calls         int
	asks          [][]dservice.ListeningPort
}

func (f *agentPagePortsFake) Listen(context.Context) ([]dservice.ListeningPort, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.listenErr > 0 {
		f.listenErr--
		return nil, fmt.Errorf("port table unavailable")
	}
	return append([]dservice.ListeningPort(nil), f.listeners...), nil
}

func (f *agentPagePortsFake) Holders(_ context.Context, listeners []dservice.ListeningPort) (map[uint64][]dservice.PortHolder, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, append([]dservice.ListeningPort(nil), listeners...))
	out := map[uint64][]dservice.PortHolder{}
	for _, l := range listeners {
		if l.SocketID == 0 {
			continue
		}
		if hs, ok := f.socketHolders[l.SocketID]; ok {
			out[l.SocketID] = hs
			continue
		}
		if h, ok := f.holders[l.Port]; ok {
			out[l.SocketID] = []dservice.PortHolder{h}
		}
	}
	return out, nil
}

func (f *agentPagePortsFake) set(listeners []dservice.ListeningPort, holders map[int]dservice.PortHolder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listeners = f.withSocketIDs(listeners)
	f.holders = holders
}

// setSockets installs listeners that already carry SocketIDs and answers
// holders keyed by those IDs — the same-port/different-address case.
func (f *agentPagePortsFake) setSockets(listeners []dservice.ListeningPort, holders map[uint64][]dservice.PortHolder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listeners = append([]dservice.ListeningPort(nil), listeners...)
	f.socketHolders = holders
	f.holders = nil
}

func (f *agentPagePortsFake) withSocketIDs(in []dservice.ListeningPort) []dservice.ListeningPort {
	out := append([]dservice.ListeningPort(nil), in...)
	for i := range out {
		if out[i].SocketID == 0 {
			f.nextSocket++
			out[i].SocketID = f.nextSocket
		}
	}
	return out
}

func (f *agentPagePortsFake) add(port int, addr string, holder dservice.PortHolder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextSocket++
	f.listeners = append(f.listeners, dservice.ListeningPort{Port: port, Addr: addr, SocketID: f.nextSocket})
	if f.holders == nil {
		f.holders = map[int]dservice.PortHolder{}
	}
	f.holders[port] = holder
}

func (f *agentPagePortsFake) listenCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// holderAsks returns every listener set a scan asked Holders about, in
// order — a dead tuple must never appear in one.
func (f *agentPagePortsFake) holderAsks() [][]dservice.ListeningPort {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]dservice.ListeningPort(nil), f.asks...)
}

// agentPageSessionFake is the BrowserSession the chromedp-path tests
// need: State and Page are read while a watch runs, so state sits
// under mu — setLease is the mid-test mutation path.
type agentPageSessionFake struct {
	dservice.BrowserSession
	mu    sync.Mutex
	state dservice.BrowserState
}

func (s *agentPageSessionFake) State() dservice.BrowserState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *agentPageSessionFake) Page() dservice.BrowserPage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Page
}

func (s *agentPageSessionFake) NotifyState() {}

func (s *agentPageSessionFake) setLease(controller string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Lease.Controller = controller
}

// agentPageBrowserFake is a chromedp-path Browser: tabs, adds, and
// navigates are recorded; everything else is the embedded nil port.
type agentPageBrowserFake struct {
	dservice.Browser
	mu        sync.Mutex
	tabs      []dservice.BrowserTab
	sess      *agentPageSessionFake
	added     []agentPageAdd
	navigated []agentPageNav
	selected  []string
	addCallsN int
	addErr    error
}

type agentPageAdd struct {
	load     dservice.BrowserLoad
	activate bool
}

type agentPageNav struct {
	tabID string
	load  dservice.BrowserLoad
}

func (b *agentPageBrowserFake) OnLogin(func(dservice.BrowserLoginCapture)) {}
func (b *agentPageBrowserFake) OnLoad(func(dservice.BrowserLoaded))        {}

// Close ends the thread's browser the way the UI's close does: the tab
// list empties; the recorded opens stay for the assertions.
func (b *agentPageBrowserFake) Close(string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tabs = nil
}

func (b *agentPageBrowserFake) Session(string) (dservice.BrowserSession, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sess, b.sess != nil
}

func (b *agentPageBrowserFake) Tabs(string) []dservice.BrowserTab {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]dservice.BrowserTab(nil), b.tabs...)
}

func (b *agentPageBrowserFake) AddTab(_ context.Context, _ string, load dservice.BrowserLoad, activate bool) (dservice.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.addCallsN++
	if b.addErr != nil {
		return nil, b.addErr
	}
	b.added = append(b.added, agentPageAdd{load: load, activate: activate})
	id := fmt.Sprintf("t%d", len(b.tabs)+1)
	b.tabs = append(b.tabs, dservice.BrowserTab{ID: id, URL: load.URL, Active: activate})
	if activate {
		for i := range b.tabs {
			b.tabs[i].Active = b.tabs[i].ID == id
		}
	}
	return b.sess, nil
}

func (b *agentPageBrowserFake) NavigateTab(_ context.Context, _ string, tabID string, load dservice.BrowserLoad) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.navigated = append(b.navigated, agentPageNav{tabID: tabID, load: load})
	for i := range b.tabs {
		if b.tabs[i].ID == tabID {
			b.tabs[i].URL = load.URL
		}
	}
	return nil
}

func (b *agentPageBrowserFake) SelectTab(_ string, id string) (dservice.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.selected = append(b.selected, id)
	for i := range b.tabs {
		b.tabs[i].Active = b.tabs[i].ID == id
	}
	return b.sess, nil
}

func (b *agentPageBrowserFake) addedLen() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.added)
}

func (b *agentPageBrowserFake) addCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.addCallsN
}

func (b *agentPageBrowserFake) lastAdd() agentPageAdd {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.added[len(b.added)-1]
}

// agentPageGateBrowser parks AddTab after the call arrives but before
// the tab is published — the seam a prepare/commit design would need to
// make the open itself atomic against retirement.
type agentPageGateBrowser struct {
	*agentPageBrowserFake
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	relOnce sync.Once
}

func (g *agentPageGateBrowser) AddTab(ctx context.Context, convID string, load dservice.BrowserLoad, activate bool) (dservice.BrowserSession, error) {
	g.once.Do(func() { close(g.entered) })
	select {
	case <-g.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.agentPageBrowserFake.AddTab(ctx, convID, load, activate)
}

func (g *agentPageGateBrowser) releaseIt() {
	g.relOnce.Do(func() { close(g.release) })
}

// agentPageFixture wires an App with the fake port table and browser.
func agentPageFixture(t *testing.T) (*App, *agentPagePortsFake, *agentPageBrowserFake) {
	t.Helper()
	ports := &agentPagePortsFake{}
	br := &agentPageBrowserFake{sess: &agentPageSessionFake{}}
	app := New(br, nil, nil, nil)
	app.UseAgentPages(AgentPageDeps{Ports: ports, Enabled: func() bool { return true }})
	return app, ports, br
}

// agentPageServer starts an HTTP page on loopback and returns its port.
func agentPageServer(t *testing.T, handler http.HandlerFunc) (port int, url string, close func()) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	var p int
	if _, err := fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &p); err != nil {
		t.Fatalf("server addr: %v", err)
	}
	return p, srv.URL, srv.Close
}

func agentPageHTML(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte("<html><body>hi</body></html>"))
}

// agentPageConvHolder is the marker a conv terminal's server carries.
func agentPageConvHolder(conv string) dservice.PortHolder {
	return dservice.PortHolder{PID: 424242, Marker: dservice.AgentPageMarkerConv + conv, Readable: true}
}

func agentPageShrinkClocks(t *testing.T) {
	t.Helper()
	oldEvery, oldTail := agentPageScanEvery, agentPageTail
	agentPageScanEvery, agentPageTail = 5*time.Millisecond, 40*time.Millisecond
	t.Cleanup(func() { agentPageScanEvery, agentPageTail = oldEvery, oldTail })
}

// agentPageStop finishes the watch and waits for its goroutine to exit,
// so the clock vars' cleanup never races a live scan.
func agentPageStop(t *testing.T, w dservice.AgentPageWatch, onLate func(string)) {
	t.Helper()
	w.Finish(onLate)
	<-w.(*agentPageWatch).done
}

func agentPageWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestAgentPageWatchPrintedURLOpensOnce(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	ctx := context.Background()
	w := app.WatchAgentPages(ctx, "c1", "")
	if w == nil {
		t.Fatal("watch is nil with the feature wired")
	}
	w.Started()
	w.Report("server at " + rawurl + "/ now")
	// The port is not listening yet — the scan must wait for it.
	time.Sleep(30 * time.Millisecond)
	if br.addedLen() != 0 {
		t.Fatal("opened before the port listened")
	}
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the page to open", func() bool { return br.addedLen() == 1 })
	add := br.lastAdd()
	if !add.activate {
		t.Fatal("first open must activate")
	}
	if !strings.HasPrefix(add.load.URL, "http://127.0.0.1:") || !strings.Contains(add.load.URL, fmt.Sprint(port)) {
		t.Fatalf("opened url = %q, want the printed page", add.load.URL)
	}
	// Once per (thread, port): further scans open nothing more.
	time.Sleep(30 * time.Millisecond)
	if br.addedLen() != 1 {
		t.Fatalf("added %d tabs, want 1 — once per port", br.addedLen())
	}
	notes := w.TakeNotes()
	if len(notes) != 1 {
		t.Fatalf("notes = %v, want exactly one", notes)
	}
	want := fmt.Sprintf(agentPageNote, add.load.URL)
	if notes[0] != want {
		t.Fatalf("note = %q, want %q", notes[0], want)
	}
	agentPageStop(t, w, func(string) { t.Error("late note after a drained watch") })
}

func TestAgentPageWatchExistingTabRecordsOnly(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	br.mu.Lock()
	br.tabs = []dservice.BrowserTab{{ID: "t1", URL: "http://localhost:" + fmt.Sprint(port) + "/other", Active: true}}
	br.mu.Unlock()
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started() // a call is in flight; also waits out the baseline read
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the port to be recorded", func() bool { return app.agentPageDone("c1", port) })
	time.Sleep(20 * time.Millisecond)
	if br.addedLen() != 0 {
		t.Fatalf("added %d tabs on a port a tab already shows", br.addedLen())
	}
	if n := len(w.TakeNotes()); n != 0 {
		t.Fatalf("notes = %d, want none — nothing opened", n)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchOwnerDrivingOpensInBackground(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	br.sess.setLease("owner-view")
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started() // a call is in flight; also waits out the baseline read
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the page to open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().activate {
		t.Fatal("owner driving must open in the background")
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchSecondOpenOfTurnIsBackground(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port1, url1, _ := agentPageServer(t, agentPageHTML)
	port2, url2, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started() // a call is in flight; also waits out the baseline read
	w.Report("at " + url1 + " and " + url2)
	ports.add(port1, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "first open", func() bool { return br.addedLen() == 1 })
	ports.add(port2, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "second open", func() bool { return br.addedLen() == 2 })
	if br.lastAdd().activate {
		t.Fatal("the turn's second open must be background — one foreground page per turn")
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchDirtyDocumentOpensBackground(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	dir := t.TempDir()
	app.UseDocuments(&docFiles{dir: dir, machine: "local"}, &docStore{}, 8399)
	label, err := newDocumentLabel()
	if err != nil {
		t.Fatal(err)
	}
	app.docMu.Lock()
	app.documents.byLabel[label] = &documentCap{label: label, dirty: true}
	app.docMu.Unlock()
	// The owner's current page sits on the dirty document with no
	// controller lease: the automatic page must still open behind it.
	br.sess.state.Page = dservice.BrowserPage{URL: "http://" + label + ":8399/"}
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the page to open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().activate {
		t.Fatal("a page opened over a dirty document must stay in the background")
	}
	if br.sess.state.Lease.Controller != "" {
		t.Fatal("fixture drifted: this case holds no controller lease")
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchFirstBackgroundOpenStaysBackground(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	br.sess.setLease("owner-view")
	port1, url1, _ := agentPageServer(t, agentPageHTML)
	port2, url2, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("at " + url1 + " and " + url2)
	ports.add(port1, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "first open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().activate {
		t.Fatal("the owner driving must open the first page in the background")
	}
	// The owner hands the browser back; the second page still must not
	// come forward — this watch already opened one.
	br.sess.setLease("")
	ports.add(port2, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "second open", func() bool { return br.addedLen() == 2 })
	if br.lastAdd().activate {
		t.Fatal("a page after a background first open must stay background")
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchCleanPageForegroundsFirst(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	br.sess.state.Page = dservice.BrowserPage{URL: "https://example.com/docs"}
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the page to open", func() bool { return br.addedLen() == 1 })
	if !br.lastAdd().activate {
		t.Fatal("a clean page without a controller must foreground the first open")
	}
	agentPageStop(t, w, func(string) {})
}

// Closing the browser — the UI's last-tab close — is not the room's end:
// the once-per-(thread, port/file) marks must survive it, or the tail's
// remaining scans and the next turn's watch reopen what was dismissed.
func TestAgentPageCloseKeepsDedup(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	dir := t.TempDir()
	app.UseDocuments(&docFiles{dir: dir, machine: "local"}, &docStore{}, 8399)
	abs := docWrite(t, dir, "report.html", "<html><body>x</body></html>")
	agentPageFileMtime(t, abs, time.Now().Add(time.Hour))

	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	port2, url2, _ := agentPageServer(t, agentPageHTML)
	// Already handled before the close: a second port and the file, plus
	// another room's port that Close must not touch.
	app.markAgentPageDone("c1", port2)
	app.markAgentFileDone("c1", abs)
	app.markAgentPageDone("c2", 59999)

	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the first open", func() bool { return br.addedLen() == 1 })

	// The turn ends; the owner closes the browser while the tail still
	// scans — every remaining scan must keep the port closed.
	w.Finish(func(string) {})
	app.Close("c1")
	<-w.(*agentPageWatch).done
	time.Sleep(30 * time.Millisecond)
	if br.addedLen() != 1 {
		t.Fatalf("the tail reopened a dismissed page: %d tabs", br.addedLen())
	}
	if !app.agentPageDone("c2", 59999) {
		t.Fatal("Close(c1) cleared another room's dedup")
	}

	// The next turn's watch can reopen neither the marked port nor the
	// marked file.
	w2 := app.WatchAgentPages(context.Background(), "c1", "")
	w2.Started()
	w2.Report("at " + url2)
	w2.ReportFile("report.html")
	ports.add(port2, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageStop(t, w2, func(string) {})
	time.Sleep(40 * time.Millisecond)
	if br.addedLen() != 1 {
		t.Fatalf("the next turn reopened dismissed work: %d tabs", br.addedLen())
	}
}

// ForgetAgentPages is the room-deletion path: it clears the thread's
// dedup records — and only that thread's.
func TestAgentPageForgetAgentPages(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	dir := t.TempDir()
	app.UseDocuments(&docFiles{dir: dir, machine: "local"}, &docStore{}, 8399)
	abs := docWrite(t, dir, "report.html", "<html><body>x</body></html>")
	port, rawurl, _ := agentPageServer(t, agentPageHTML)

	app.markAgentPageDone("c1", port)
	app.markAgentFileDone("c1", abs)
	app.markAgentPageDone("c2", 41002)
	app.markAgentFileDone("c2", abs)

	app.ForgetAgentPages("c1")
	if app.agentPageDone("c1", port) || app.agentFileDone("c1", abs) {
		t.Fatal("ForgetAgentPages left c1's dedup records")
	}
	if !app.agentPageDone("c2", 41002) || !app.agentFileDone("c2", abs) {
		t.Fatal("ForgetAgentPages cleared another room's records")
	}

	// Cleared means cleared: the same port opens for c1's next watch.
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the port to reopen", func() bool { return br.addedLen() == 1 })
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchProbeRules(t *testing.T) {
	agentPageShrinkClocks(t)
	t.Run("non-html never opens", func(t *testing.T) {
		app, ports, br := agentPageFixture(t)
		port, rawurl, _ := agentPageServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		})
		w := app.WatchAgentPages(context.Background(), "c1", "")
		w.Started()
		w.Report("api at " + rawurl)
		ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
		time.Sleep(60 * time.Millisecond)
		if br.addedLen() != 0 {
			t.Fatal("a JSON answer is not a page")
		}
		agentPageStop(t, w, func(string) {})
	})
	t.Run("same-port redirect opens the probed target", func(t *testing.T) {
		app, ports, br := agentPageFixture(t)
		var port int
		mux := http.NewServeMux()
		mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/final", http.StatusFound)
		})
		mux.HandleFunc("/final", agentPageHTML)
		srv := httptest.NewServer(mux)
		defer srv.Close()
		fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
		printed := srv.URL + "/start"
		w := app.WatchAgentPages(context.Background(), "c1", "")
		w.Started()
		w.Report("at " + printed)
		ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
		agentPageWaitFor(t, "redirected open", func() bool { return br.addedLen() == 1 })
		// The probe followed the same-port hop to prove HTML, but the tab
		// opens the printed target — the browser re-walks the redirect so
		// a key-for-cookie hop still happens where cookies live.
		if br.lastAdd().load.URL != printed {
			t.Fatalf("opened %q, want the probed target %q", br.lastAdd().load.URL, printed)
		}
		agentPageStop(t, w, func(string) {})
	})
	t.Run("redirect to another host never opens", func(t *testing.T) {
		app, ports, br := agentPageFixture(t)
		var port int
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			// A real http.Redirect off the loopback port: the probe must
			// refuse the hop — and the 302 it leaves is no 2xx page.
			http.Redirect(w, r, "http://example.com/landing", http.StatusFound)
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()
		fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
		printed := srv.URL + "/"
		w := app.WatchAgentPages(context.Background(), "c1", "")
		w.Started()
		w.Report("at " + printed)
		ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
		time.Sleep(60 * time.Millisecond)
		if br.addedLen() != 0 {
			t.Fatal("a redirect leaving the port must never open")
		}
		agentPageStop(t, w, func(string) {})
	})
	t.Run("chrome debugger never opens", func(t *testing.T) {
		app, ports, br := agentPageFixture(t)
		port, rawurl, _ := agentPageServer(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/json/") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"webSocketDebuggerUrl":"ws://127.0.0.1:9222/devtools/browser/x"}`))
				return
			}
			agentPageHTML(w, r)
		})
		w := app.WatchAgentPages(context.Background(), "c1", "")
		w.Started()
		w.Report("debug at " + rawurl)
		ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
		time.Sleep(60 * time.Millisecond)
		if br.addedLen() != 0 {
			t.Fatal("a Chrome debugger port must never open")
		}
		agentPageStop(t, w, func(string) {})
	})
}

func TestAgentPageWatchKeyedURLGetsOwnBudget(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	var mu sync.Mutex
	rootHits, keyedHits := 0, 0
	mux := http.NewServeMux()
	mux.HandleFunc("/json/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		keyed := r.URL.Query().Get("key") == "demo"
		mu.Lock()
		if keyed {
			keyedHits++
		} else {
			rootHits++
		}
		mu.Unlock()
		if keyed {
			agentPageHTML(w, r)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	var port int
	fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
	hits := func() (root, keyed int) {
		mu.Lock()
		defer mu.Unlock()
		return rootHits, keyedHits
	}
	root := srv.URL + "/"
	keyed := srv.URL + "/?key=demo#project"
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("server at " + root)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	// The root URL fails its probe budget: a 401 is no page.
	agentPageWaitFor(t, "the root URL's retries to exhaust", func() bool {
		root, _ := hits()
		return root >= agentPageProbeTries
	})
	rootExhausted, _ := hits()
	// Reprinting the same exhausted URL must not renew its budget.
	w.Report("still at " + root)
	time.Sleep(30 * time.Millisecond)
	if root, _ := hits(); root != rootExhausted {
		t.Fatalf("root probed %d → %d after an identical re-report — the budget must not reset", rootExhausted, root)
	}
	// A new distinct URL gets its own attempts: the keyed page opens.
	w.Report("keyed at " + keyed)
	agentPageWaitFor(t, "the keyed page to open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().load.URL != keyed {
		t.Fatalf("opened %q, want the full keyed URL %q", br.lastAdd().load.URL, keyed)
	}
	if _, keyed := hits(); keyed == 0 {
		t.Fatal("the keyed URL was never probed")
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchOrdinaryPrintKeepsMCPURL(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	// A baseline port held by the docs MCP server: only the URL that
	// server's own result printed may open it.
	ports.set([]dservice.ListeningPort{{Port: port, Addr: "127.0.0.1"}},
		map[int]dservice.PortHolder{port: mcpHolder("docs")})
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	mcpURL := rawurl + "/ui"
	w.ReportMCP("docs", "ui at "+mcpURL)
	// An ordinary print of another URL on the same port must not
	// displace the MCP server's own report.
	w.Report("also at " + rawurl + "/other")
	agentPageWaitFor(t, "the MCP page to open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().load.URL != mcpURL {
		t.Fatalf("opened %q — an ordinary print must not displace the MCP server's URL", br.lastAdd().load.URL)
	}
	agentPageStop(t, w, func(string) {})
}

// agentPageRootKeyedServer answers 401 on everything but the keyed
// query, which serves HTML — the shape the candidate-order tests need.
func agentPageRootKeyedServer(t *testing.T) (port int, root, keyed string, hits func() (rootHits, keyedHits int)) {
	t.Helper()
	var mu sync.Mutex
	rootHits, keyedHits := 0, 0
	mux := http.NewServeMux()
	mux.HandleFunc("/json/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		keyed := r.URL.Query().Get("key") == "demo"
		mu.Lock()
		if keyed {
			keyedHits++
		} else {
			rootHits++
		}
		mu.Unlock()
		if keyed {
			agentPageHTML(w, r)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	var p int
	fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &p)
	return p, srv.URL + "/", srv.URL + "/?key=demo#project",
		func() (int, int) { mu.Lock(); defer mu.Unlock(); return rootHits, keyedHits }
}

func TestAgentPageWatchReorderedReportsStillReachKeyed(t *testing.T) {
	agentPageShrinkClocks(t)
	t.Run("root keyed root", func(t *testing.T) {
		app, ports, br := agentPageFixture(t)
		port, root, keyed, hits := agentPageRootKeyedServer(t)
		w := app.WatchAgentPages(context.Background(), "c1", "")
		w.Started()
		// The critic's order: root, keyed, root again — a latest-only
		// slot would keep just the second root and lose the keyed URL.
		w.Report("at " + root)
		w.Report("at " + keyed)
		w.Report("at " + root)
		ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
		agentPageWaitFor(t, "the keyed page to open", func() bool { return br.addedLen() == 1 })
		if br.lastAdd().load.URL != keyed {
			t.Fatalf("opened %q, want the full keyed URL %q", br.lastAdd().load.URL, keyed)
		}
		// The keyed URL outranks the bare root, so the root is never
		// even probed — a latest-only slot would have lost it entirely.
		if r, _ := hits(); r != 0 {
			t.Fatalf("root probed %d times — the keyed candidate must outrank it", r)
		}
		agentPageStop(t, w, func(string) {})
	})
	t.Run("keyed root", func(t *testing.T) {
		app, ports, br := agentPageFixture(t)
		port, root, keyed, hits := agentPageRootKeyedServer(t)
		w := app.WatchAgentPages(context.Background(), "c1", "")
		w.Started()
		w.Report("at " + keyed)
		w.Report("at " + root)
		ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
		agentPageWaitFor(t, "the keyed page to open", func() bool { return br.addedLen() == 1 })
		if br.lastAdd().load.URL != keyed {
			t.Fatalf("opened %q, want the full keyed URL %q", br.lastAdd().load.URL, keyed)
		}
		if r, _ := hits(); r != 0 {
			t.Fatalf("root probed %d times — the first candidate opens before later ones are tried", r)
		}
		agentPageStop(t, w, func(string) {})
	})
}

func TestAgentPageWatchOrdinaryFirstKeepsMCPURL(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	ports.set([]dservice.ListeningPort{{Port: port, Addr: "127.0.0.1"}},
		map[int]dservice.PortHolder{port: mcpHolder("docs")})
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	mcpURL := rawurl + "/ui"
	// The ordinary URL is a candidate too, but the mcp: holder's rule
	// refuses it — no provenance was ever granted to that pair — so the
	// walk reaches the server's own print behind it.
	w.Report("also at " + rawurl + "/other")
	w.ReportMCP("docs", "ui at "+mcpURL)
	agentPageWaitFor(t, "the MCP page to open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().load.URL != mcpURL {
		t.Fatalf("opened %q — the ordinary print must not open the MCP server's port", br.lastAdd().load.URL)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchCandidateCap(t *testing.T) {
	agentPageShrinkClocks(t)
	app, _, _ := agentPageFixture(t)
	_, rawurl, _ := agentPageServer(t, agentPageHTML)
	port := 0
	fmt.Sscanf(rawurl[strings.LastIndex(rawurl, ":")+1:], "%d", &port)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	for i := 1; i <= agentPageCandidates+3; i++ {
		w.Report(fmt.Sprintf("v%d at %s/v%d", i, rawurl, i))
	}
	aw := w.(*agentPageWatch)
	aw.mu.Lock()
	list := append([]agentPagePrint(nil), aw.printed[port]...)
	aw.mu.Unlock()
	// The cap rejects, never evicts: the first agentPageCandidates
	// distinct pairs stay for the watch's whole life.
	if len(list) != agentPageCandidates {
		t.Fatalf("candidates = %d, want the cap %d", len(list), agentPageCandidates)
	}
	if list[0].url != rawurl+"/v1" || list[agentPageCandidates-1].url != rawurl+"/v32" {
		t.Fatalf("cap keeps the earliest %d pairs, got first=%q last=%q",
			agentPageCandidates, list[0].url, list[agentPageCandidates-1].url)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchRetryEntriesBounded(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, _ := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	for i := 1; i <= agentPageCandidates+8; i++ {
		w.Report(fmt.Sprintf("v%d at %s/v%d", i, rawurl, i))
	}
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	aw := w.(*agentPageWatch)
	agentPageWaitFor(t, "every accepted candidate to earn a try", func() bool {
		aw.mu.Lock()
		defer aw.mu.Unlock()
		return len(aw.tries[port]) == agentPageCandidates
	})
	aw.mu.Lock()
	badPrinted := len(aw.printed[port]) != agentPageCandidates
	tooManyTries := len(aw.tries[port]) > agentPageCandidates
	_, rejectedTried := aw.tries[port][agentPagePrint{url: rawurl + "/v40"}]
	aw.mu.Unlock()
	// Both maps must stay within the cap, and a rejected pair earns no
	// retry state: it is never probed.
	if badPrinted || tooManyTries {
		t.Fatalf("printed=%d tries=%d — both must stay within the %d cap",
			len(aw.printed[port]), len(aw.tries[port]), agentPageCandidates)
	}
	if rejectedTried {
		t.Fatal("a rejected candidate has retry state")
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchCandidateCapUnderReportStorm(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, _ := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	// Repeated MCP reports past the cap, from several goroutines, while
	// scans run — the race detector guards the shared candidate set.
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := range 12 {
				w.ReportMCP("docs", fmt.Sprintf("ui%d at %s/ui%d", g, rawurl, g*100+i))
			}
		}(g)
	}
	wg.Wait()
	aw := w.(*agentPageWatch)
	aw.mu.Lock()
	n := len(aw.printed[port])
	aw.mu.Unlock()
	if n > agentPageCandidates {
		t.Fatalf("candidates = %d, want at most %d", n, agentPageCandidates)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchOrdinaryFloodKeepsMCPAdmission(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	ports.set([]dservice.ListeningPort{{Port: port, Addr: "127.0.0.1"}},
		map[int]dservice.PortHolder{port: mcpHolder("docs")})
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	// A full ordinary budget on a baseline port: those prints could
	// never open it anyway — but they must not crowd out the MCP
	// server's own URL, which keeps an independent budget.
	for i := range agentPageCandidates {
		w.Report(fmt.Sprintf("o%d at %s/o%d", i, rawurl, i))
	}
	mcpURL := rawurl + "/?key=demo#project"
	w.ReportMCP("docs", "ui at "+mcpURL)
	agentPageWaitFor(t, "the MCP page to open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().load.URL != mcpURL {
		t.Fatalf("opened %q — ordinary prints must not crowd out the MCP server's URL", br.lastAdd().load.URL)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchHeldRootProbeWritesNoExtraRetry(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, _ := agentPageFixture(t)
	rootHit := make(chan struct{}, 1)
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/json/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			select {
			case rootHit <- struct{}{}:
			default:
			}
			<-release
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	var port int
	fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
	rawurl := srv.URL
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	// The unprinted root's probe is in flight, parked on the server,
	// while the turn prints a full candidate set — 32 ordinary and 32
	// MCP pairs, the most the caps admit.
	select {
	case <-rootHit:
	case <-time.After(3 * time.Second):
		t.Fatal("the unprinted root probe never reached the server")
	}
	for i := range agentPageCandidates {
		w.Report(fmt.Sprintf("o%d at %s/o%d", i, rawurl, i))
		w.ReportMCP("docs", fmt.Sprintf("m%d at %s/m%d", i, rawurl, i))
	}
	close(release)
	aw := w.(*agentPageWatch)
	// Once the held probe fails and the candidates spend their tries,
	// the retry map holds the 64 admitted pairs — and no 65th entry
	// from the unprinted root that was already superseded.
	agentPageWaitFor(t, "all admitted candidates to earn tries", func() bool {
		aw.mu.Lock()
		defer aw.mu.Unlock()
		return len(aw.tries[port]) >= 2*agentPageCandidates
	})
	aw.mu.Lock()
	n := len(aw.tries[port])
	_, rootEntry := aw.tries[port][agentPagePrint{}]
	aw.mu.Unlock()
	if n > 2*agentPageCandidates {
		t.Fatalf("retry entries = %d, want at most %d", n, 2*agentPageCandidates)
	}
	if rootEntry {
		t.Fatal("the superseded unprinted root wrote a retry entry")
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchKeyedWinsEitherOrder(t *testing.T) {
	agentPageShrinkClocks(t)
	for _, order := range []string{"keyed first", "root first"} {
		t.Run(order, func(t *testing.T) {
			app, ports, br := agentPageFixture(t)
			port, rawurl, _ := agentPageServer(t, agentPageHTML)
			root := rawurl + "/"
			keyed := rawurl + "/?key=demo#project"
			w := app.WatchAgentPages(context.Background(), "c1", "")
			w.Started()
			if order == "keyed first" {
				w.Report("at " + keyed)
				w.Report("at " + root)
			} else {
				w.Report("at " + root)
				w.Report("at " + keyed)
			}
			ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
			agentPageWaitFor(t, "the keyed page to open", func() bool { return br.addedLen() == 1 })
			if br.lastAdd().load.URL != keyed {
				t.Fatalf("opened %q, want the full keyed URL %q", br.lastAdd().load.URL, keyed)
			}
			agentPageStop(t, w, func(string) {})
		})
	}
}

func TestAgentPageWatchAttemptsOutrankURLRank(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	var mu sync.Mutex
	rootHits, keyedHits := 0, 0
	mux := http.NewServeMux()
	mux.HandleFunc("/json/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		keyed := r.URL.Query().Get("key") == "demo"
		mu.Lock()
		if keyed {
			keyedHits++
		} else {
			rootHits++
		}
		kh := keyedHits
		mu.Unlock()
		// The keyed URL fails its first attempt, answers on the second.
		if keyed && kh > 1 {
			agentPageHTML(w, r)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	var port int
	fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
	root := srv.URL + "/"
	keyed := srv.URL + "/?key=demo#project"
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("at " + root)
	w.Report("at " + keyed)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the keyed page to open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().load.URL != keyed {
		t.Fatalf("opened %q, want the full keyed URL %q", br.lastAdd().load.URL, keyed)
	}
	// Scan 1: both candidates fresh — the keyed URL wins the rank
	// tiebreak and fails. Scan 2: the root still has zero attempts and
	// must be tried before the keyed URL's second — attempts outrank
	// URL rank. Scan 3: tied at one attempt each, rank decides again.
	mu.Lock()
	rh, kh := rootHits, keyedHits
	mu.Unlock()
	if rh != 1 || kh != 2 {
		t.Fatalf("hits root=%d keyed=%d, want root=1 keyed=2 — a zero-attempt root precedes the keyed retry", rh, kh)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchFairAttemptsAcrossCandidates(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	var mu sync.Mutex
	fails := map[string]int{}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			agentPageHTML(w, r)
			return
		}
		mu.Lock()
		fails[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	var port int
	fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
	urlA, urlB, urlOK := srv.URL+"/a", srv.URL+"/b", srv.URL+"/ok"
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("at " + urlA)
	w.Report("at " + urlB)
	w.Report("at " + urlOK)
	// The port appears only after all three prints landed, so the first
	// scan already sees the full candidate set — the attempt order is
	// deterministic.
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the valid candidate to open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().load.URL != urlOK {
		t.Fatalf("opened %q, want %q", br.lastAdd().load.URL, urlOK)
	}
	// Each failing candidate earned exactly one attempt before the
	// valid one was tried — least-attempts-first, not first-with-budget.
	aw := w.(*agentPageWatch)
	aw.mu.Lock()
	attA := aw.tries[port][agentPagePrint{url: urlA}]
	attB := aw.tries[port][agentPagePrint{url: urlB}]
	nTries := len(aw.tries[port])
	aw.mu.Unlock()
	if attA != 1 {
		t.Fatalf("/a tries = %d, want 1", attA)
	}
	if attB != 1 {
		t.Fatalf("/b tries = %d, want 1", attB)
	}
	if nTries != 2 {
		t.Fatalf("tries = %d entries, want the two failures only — the winner spends none", nTries)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchUnprintedPortWaitsForScans(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, _, _ := agentPageServer(t, agentPageHTML)
	// The detached server: conv-marked, listening late, URL never printed.
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()                       // a call is in flight; also waits out the baseline read
	w.Report("done, server detached") // a tool call happened — scans run
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	// 5 ms scans, agentPageUnprintedScans sightings needed: well under
	// the deadline but not on the first scans — give it a moment shorter
	// than six scans.
	time.Sleep(20 * time.Millisecond)
	if br.addedLen() != 0 {
		t.Fatal("an unprinted port opens only after surviving scans")
	}
	agentPageWaitFor(t, "unprinted port open", func() bool { return br.addedLen() == 1 })
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchUnprintedSamePortDistinctSockets(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, _, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()                       // a call is in flight; also waits out the baseline read
	w.Report("done, server detached") // a tool call happened — scans run
	// The sockets listen only after the baseline read: the .1 listener
	// is backed by the real server and carries this conv's marker, the
	// .2 listener another room's — holder answers are per socket, so
	// only the conv's own address may open.
	ports.setSockets(
		[]dservice.ListeningPort{
			{Port: port, Addr: "127.0.0.1", SocketID: 100},
			{Port: port, Addr: "127.0.0.2", SocketID: 200},
		},
		map[uint64][]dservice.PortHolder{
			100: {agentPageConvHolder("c1")},
			200: {agentPageConvHolder("c2")},
		},
	)
	agentPageWaitFor(t, "the conv's own socket page to open", func() bool { return br.addedLen() == 1 })
	add := br.lastAdd()
	if !strings.Contains(add.load.URL, fmt.Sprintf("127.0.0.1:%d", port)) || strings.Contains(add.load.URL, "127.0.0.2") {
		t.Fatalf("opened url = %q, want only the 127.0.0.1 socket", add.load.URL)
	}
	time.Sleep(30 * time.Millisecond)
	if br.addedLen() != 1 {
		t.Fatalf("adds = %d, want the foreign socket never opened", br.addedLen())
	}
	agentPageStop(t, w, func(string) {})
}

// agentPageSightings reads the watch's unprinted-sighting counts.
func agentPageSightings(t *testing.T, w dservice.AgentPageWatch) map[dservice.ListeningPort]int {
	t.Helper()
	aw := w.(*agentPageWatch)
	aw.mu.Lock()
	defer aw.mu.Unlock()
	out := make(map[dservice.ListeningPort]int, len(aw.seen))
	maps.Copy(out, aw.seen)
	return out
}

func TestAgentPageWatchUnprintedSightingsPerSocket(t *testing.T) {
	// Only the tail shrinks: the 2 s scan ticker must not fire during the
	// synchronous aw.scan() calls this test drives by hand.
	oldTail := agentPageTail
	agentPageTail = 40 * time.Millisecond
	t.Cleanup(func() { agentPageTail = oldTail })
	app, ports, br := agentPageFixture(t)
	port, _, _ := agentPageServer(t, agentPageHTML)
	// Two addresses share the port: under the old port-keyed count each
	// scan added two sightings and the pair reached the threshold in
	// half the scans. Per-tuple, each needs the full count itself.
	l1 := dservice.ListeningPort{Port: port, Addr: "127.0.0.1", SocketID: 100}
	l2 := dservice.ListeningPort{Port: port, Addr: "127.0.0.2", SocketID: 200}
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	ports.setSockets([]dservice.ListeningPort{l1, l2}, map[uint64][]dservice.PortHolder{
		100: {agentPageConvHolder("c1")},
		200: {agentPageConvHolder("c1")},
	})
	aw := w.(*agentPageWatch)
	for range agentPageUnprintedScans - 1 {
		aw.scan()
	}
	seen := agentPageSightings(t, w)
	if seen[l1] != agentPageUnprintedScans-1 || seen[l2] != agentPageUnprintedScans-1 {
		t.Fatalf("sightings = %+v, want each listener at %d", seen, agentPageUnprintedScans-1)
	}
	if br.addedLen() != 0 {
		t.Fatal("two listeners on one port must not reach the scan threshold together")
	}
	// The threshold scan lets the first candidate open; the port-settled
	// second listener stays closed.
	aw.scan()
	agentPageWaitFor(t, "the surviving listener to open", func() bool { return br.addedLen() == 1 })
	add := br.lastAdd()
	if !strings.Contains(add.load.URL, fmt.Sprintf("127.0.0.1:%d", port)) {
		t.Fatalf("opened url = %q, want the first listener's address", add.load.URL)
	}
	time.Sleep(30 * time.Millisecond)
	if br.addedLen() != 1 {
		t.Fatalf("adds = %d, want one open for the shared port", br.addedLen())
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchUnprintedSightingResetsPerTuple(t *testing.T) {
	oldTail := agentPageTail
	agentPageTail = 40 * time.Millisecond
	t.Cleanup(func() { agentPageTail = oldTail })
	app, ports, _ := agentPageFixture(t)
	port, _, _ := agentPageServer(t, agentPageHTML)
	l := dservice.ListeningPort{Port: port, Addr: "127.0.0.1", SocketID: 100}
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	aw := w.(*agentPageWatch)
	// The same tuple twice in one snapshot counts once, not twice.
	ports.setSockets([]dservice.ListeningPort{l, l}, nil)
	aw.scan()
	if got := agentPageSightings(t, w)[l]; got != 1 {
		t.Fatalf("duplicate tuple sightings = %d, want 1", got)
	}
	aw.scan()
	aw.scan()
	if got := agentPageSightings(t, w)[l]; got != 3 {
		t.Fatalf("sightings = %d, want 3", got)
	}
	// A different socket on the same address and port replaces the
	// listener outright: the old tuple is gone and the new one starts
	// at one — no carry-over through the shared port.
	replacement := dservice.ListeningPort{Port: port, Addr: "127.0.0.1", SocketID: 200}
	ports.setSockets([]dservice.ListeningPort{replacement}, nil)
	aw.scan()
	seen := agentPageSightings(t, w)
	if len(seen) != 1 || seen[replacement] != 1 {
		t.Fatalf("replacement sightings = %+v, want only the new tuple at 1", seen)
	}
	// An empty snapshot clears the count entirely.
	ports.setSockets(nil, nil)
	aw.scan()
	if got := agentPageSightings(t, w); len(got) != 0 {
		t.Fatalf("sightings after drop = %+v, want empty", got)
	}
	// Reintroducing a tuple after it was absent starts at one again.
	ports.setSockets([]dservice.ListeningPort{l}, nil)
	aw.scan()
	seen = agentPageSightings(t, w)
	if len(seen) != 1 || seen[l] != 1 {
		t.Fatalf("reintroduced sightings = %+v, want the tuple at 1", seen)
	}
	agentPageStop(t, w, func(string) {})
}

// agentPageTryCount reports how many retry-budget entries the watch
// holds for one port — a skipped candidate must spend none.
func agentPageTryCount(t *testing.T, w dservice.AgentPageWatch, port int) int {
	t.Helper()
	aw := w.(*agentPageWatch)
	aw.mu.Lock()
	defer aw.mu.Unlock()
	n := 0
	for _, v := range aw.tries[port] {
		n += v
	}
	return n
}

func TestAgentPageAddrMatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		addr string
		want bool
	}{
		{"same ipv4", "http://127.0.0.1:8080/", "127.0.0.1", true},
		{"different ipv4", "http://127.0.0.2:8080/", "127.0.0.1", false},
		{"ipv6 equal", "http://[::1]:8080/", "::1", true},
		{"ipv6 bracketed listener", "http://[::1]:8080/", "[::1]", true},
		{"ipv6 mismatch", "http://[::2]:8080/", "::1", false},
		{"ipv4-mapped url equals ipv4 listener", "http://[::ffff:127.0.0.1]:8080/", "127.0.0.1", true},
		{"ipv4-mapped listener equals ipv4 url", "http://127.0.0.1:8080/", "::ffff:127.0.0.1", true},
		{"localhost keeps port rule", "http://localhost:8080/", "127.0.0.1", true},
		{"hostname keeps port rule", "http://example.com:8080/", "127.0.0.1", true},
		{"wildcard listener keeps port rule", "http://127.0.0.2:8080/", "0.0.0.0", true},
		{"unspecified url keeps port rule", "http://0.0.0.0:8080/", "127.0.0.1", true},
		{"unparseable url keeps port rule", "://bad", "127.0.0.1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentPageAddrMatch(tc.url, tc.addr); got != tc.want {
				t.Fatalf("agentPageAddrMatch(%q, %q) = %v, want %v", tc.url, tc.addr, got, tc.want)
			}
		})
	}
}

func TestAgentPageWatchPrintedForeignAddrSkipped(t *testing.T) {
	oldTail := agentPageTail
	agentPageTail = 40 * time.Millisecond
	t.Cleanup(func() { agentPageTail = oldTail })
	app, ports, br := agentPageFixture(t)
	// One real server on 127.0.0.1, counting every request: a
	// wrongly-paired probe would show up here.
	var hits atomic.Int32
	counting := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		agentPageHTML(w, r)
	})
	port, _, _ := agentPageServer(t, counting)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	// The turn printed a URL for another room's listener on the same
	// port: the URL names the real 127.0.0.1 server while this conv's
	// socket is the mocked 127.0.0.2 listener.
	w.Report("peer at http://127.0.0.1:" + fmt.Sprint(port) + "/keyed?x=1#frag")
	ports.setSockets(
		[]dservice.ListeningPort{
			{Port: port, Addr: "127.0.0.1", SocketID: 200},
			{Port: port, Addr: "127.0.0.2", SocketID: 100},
		},
		map[uint64][]dservice.PortHolder{
			200: {dservice.PortHolder{PID: 434343, Marker: dservice.AgentPageMarkerConv + "c2", Readable: true}},
			100: {agentPageConvHolder("c1")},
		},
	)
	aw := w.(*agentPageWatch)
	aw.scan()
	aw.scan()
	if br.addedLen() != 0 {
		t.Fatal("a printed URL for a foreign address must not open through this listener")
	}
	if n := agentPageTryCount(t, w, port); n != 0 {
		t.Fatalf("addr-mismatched candidate spent %d retry entries, want 0", n)
	}
	if hits.Load() != 0 {
		t.Fatalf("server got %d requests, want none — the mismatched URL must not be probed", hits.Load())
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchPrintedMatchingAddrOpensKeyed(t *testing.T) {
	oldTail := agentPageTail
	agentPageTail = 40 * time.Millisecond
	t.Cleanup(func() { agentPageTail = oldTail })
	app, ports, br := agentPageFixture(t)
	port, _, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	printed := fmt.Sprintf("http://127.0.0.1:%d/deep/path?x=1#frag", port)
	w.Report("page at " + printed)
	// Same port, two addresses: the foreign-address listener comes first
	// with another room's holder, the matching listener second with this
	// conv's — order and holder must not let the wrong socket win.
	ports.setSockets(
		[]dservice.ListeningPort{
			{Port: port, Addr: "127.0.0.2", SocketID: 200},
			{Port: port, Addr: "127.0.0.1", SocketID: 100},
		},
		map[uint64][]dservice.PortHolder{
			200: {dservice.PortHolder{PID: 434343, Marker: dservice.AgentPageMarkerConv + "c2", Readable: true}},
			100: {agentPageConvHolder("c1")},
		},
	)
	aw := w.(*agentPageWatch)
	aw.scan()
	agentPageWaitFor(t, "the matching listener's page to open", func() bool { return br.addedLen() == 1 })
	add := br.lastAdd()
	if add.load.URL != printed {
		t.Fatalf("opened url = %q, want the printed URL verbatim %q", add.load.URL, printed)
	}
	time.Sleep(30 * time.Millisecond)
	if br.addedLen() != 1 {
		t.Fatalf("adds = %d, want the keyed URL to open exactly once", br.addedLen())
	}
	agentPageStop(t, w, func(string) {})
}

// The debugger mark is per listener tuple: a dead tuple is excluded
// from the holder lookup while a distinct same-port tuple is still
// asked about — and neither reaches an HTTP request or an open. The
// dead tuple's suppression is proven by the ask filter and a zero
// debugger hit count, not by a page opening through the wrong address.
func TestAgentPageWatchDebuggerDeadIsPerSocket(t *testing.T) {
	oldTail := agentPageTail
	agentPageTail = 40 * time.Millisecond
	t.Cleanup(func() { agentPageTail = oldTail })
	app, ports, br := agentPageFixture(t)
	var dbgHits atomic.Int32
	port, _, _ := agentPageServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/json/") {
			dbgHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"webSocketDebuggerUrl":"ws://127.0.0.1:9222/devtools/browser/x"}`))
			return
		}
		agentPageHTML(w, r)
	})
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	// A tool call happened but printed no URL: candidates stay on the
	// unprinted path, which cannot reach a probe in a single scan.
	w.Report("done, server detached")
	l1 := dservice.ListeningPort{Port: port, Addr: "127.0.0.1", SocketID: 100}
	l2 := dservice.ListeningPort{Port: port, Addr: "127.0.0.2", SocketID: 200}
	ports.setSockets(
		[]dservice.ListeningPort{l1, l2},
		map[uint64][]dservice.PortHolder{
			100: {agentPageConvHolder("c1")},
			200: {agentPageConvHolder("c1")},
		},
	)
	aw := w.(*agentPageWatch)
	// Pre-mark the .1 tuple dead — the state probe() would have left —
	// then scan: .2 is still a live candidate for the holder lookup.
	aw.mu.Lock()
	aw.dead[l1] = true
	aw.mu.Unlock()
	aw.scan()
	aw.scan()
	asks := ports.holderAsks()
	if len(asks) == 0 {
		t.Fatal("no holder lookup ran")
	}
	for _, ask := range asks {
		for _, l := range ask {
			if l == l1 {
				t.Fatalf("dead tuple %v was sent to Holders: %+v", l1, ask)
			}
		}
	}
	last := asks[len(asks)-1]
	if len(last) != 1 || last[0] != l2 {
		t.Fatalf("last holder ask = %+v, want only the live tuple %v", last, l2)
	}
	if n := dbgHits.Load(); n != 0 {
		t.Fatalf("dead tuple reached the server: %d debugger hits", n)
	}
	if br.addedLen() != 0 {
		t.Fatalf("adds = %d, want no open from either tuple", br.addedLen())
	}
	agentPageStop(t, w, func(string) {})
}

// A debugger mark dies with its listener tuple: once the socket drops
// from a successful snapshot the mark clears, so a reappearing tuple —
// or a replacement socket on the same address and port — is probed
// anew. Only debugger listeners are present, so the port never settles
// and the re-probes stay observable.
func TestAgentPageWatchDebuggerDeadResetsWithTuple(t *testing.T) {
	oldTail := agentPageTail
	agentPageTail = 40 * time.Millisecond
	t.Cleanup(func() { agentPageTail = oldTail })
	app, ports, br := agentPageFixture(t)
	var dbgHits atomic.Int32
	port, _, _ := agentPageServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/json/") {
			dbgHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"webSocketDebuggerUrl":"ws://127.0.0.1:9222/devtools/browser/x"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	printed := fmt.Sprintf("http://localhost:%d/", port)
	w.Report("at " + printed)
	l1 := dservice.ListeningPort{Port: port, Addr: "127.0.0.1", SocketID: 100}
	holders := map[uint64][]dservice.PortHolder{
		100: {agentPageConvHolder("c1")},
		300: {agentPageConvHolder("c1")},
	}
	deadMarks := func() map[dservice.ListeningPort]bool {
		aw := w.(*agentPageWatch)
		aw.mu.Lock()
		defer aw.mu.Unlock()
		out := map[dservice.ListeningPort]bool{}
		for l, v := range aw.dead {
			if v {
				out[l] = true
			}
		}
		return out
	}
	ports.setSockets([]dservice.ListeningPort{l1}, holders)
	aw := w.(*agentPageWatch)
	aw.scan()
	agentPageWaitFor(t, "the debugger tuple to be marked", func() bool { return len(deadMarks()) == 1 })
	hits := dbgHits.Load()
	aw.scan()
	if n := dbgHits.Load(); n != hits {
		t.Fatalf("dead tuple re-probed while present: hits %d → %d", hits, n)
	}
	// The tuple disappears from a successful snapshot: the mark clears.
	ports.setSockets(nil, nil)
	aw.scan()
	if dead := deadMarks(); len(dead) != 0 {
		t.Fatalf("dead marks after listener drop = %+v, want empty", dead)
	}
	// Reappearance is probed anew — the debugger answers again.
	ports.setSockets([]dservice.ListeningPort{l1}, holders)
	aw.scan()
	if n := dbgHits.Load(); n <= hits {
		t.Fatalf("reappeared debugger tuple was not re-probed (hits %d → %d)", hits, n)
	}
	if dead := deadMarks(); !dead[l1] {
		t.Fatalf("dead marks = %+v, want the debugger tuple re-marked", dead)
	}
	// A replacement socket on the same address and port is a new tuple:
	// the old mark does not carry over, so it is probed anew too.
	l1new := dservice.ListeningPort{Port: port, Addr: "127.0.0.1", SocketID: 300}
	before := dbgHits.Load()
	ports.setSockets([]dservice.ListeningPort{l1new}, holders)
	aw.scan()
	if n := dbgHits.Load(); n <= before {
		t.Fatalf("replacement socket was suppressed by the old tuple's mark (hits %d → %d)", before, n)
	}
	if dead := deadMarks(); !dead[l1new] || dead[l1] {
		t.Fatalf("dead marks = %+v, want only the replacement tuple %v", dead, l1new)
	}
	if br.addedLen() != 0 {
		t.Fatalf("a debugger must never open, got %d adds", br.addedLen())
	}
	agentPageStop(t, w, func(string) {})
}

// Two distinct URLs on one port printed by a single tool report must
// survive extraction into two candidates — attribution decides later,
// extraction must not collapse them first.
func TestAgentPageWatchKeepsSamePortURLCandidates(t *testing.T) {
	app, _, _ := agentPageFixture(t)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("alpha at http://127.0.0.1:18080/a and beta at http://127.0.0.2:18080/b-longer")
	aw := w.(*agentPageWatch)
	aw.mu.Lock()
	cands := append([]agentPagePrint(nil), aw.printed[18080]...)
	aw.mu.Unlock()
	want := []string{"http://127.0.0.1:18080/a", "http://127.0.0.2:18080/b-longer"}
	if len(cands) != len(want) {
		t.Fatalf("candidates = %+v, want %d distinct URLs", cands, len(want))
	}
	for i, c := range cands {
		if c.url != want[i] {
			t.Fatalf("candidate %d = %q, want %q", i, c.url, want[i])
		}
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchInnerPortNeverProbed(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, _, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started() // a call is in flight; also waits out the baseline read
	w.Report("sign in at https://app.example.com/?redirect_uri=http://127.0.0.1:" + fmt.Sprint(port) + "/cb")
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	// The port is conv-marked and "printed" inside a URL — inner, so the
	// watch must never spend a probe on it.
	time.Sleep(60 * time.Millisecond)
	if br.addedLen() != 0 {
		t.Fatal("a callback port named inside another URL must never open")
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchLateNoteReachesOnLate(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started() // a call is in flight; also waits out the baseline read
	w.Report("at " + rawurl)
	late := make(chan string, 4)
	// The turn ends before the server is up: the tail still catches it,
	// and the undrained note goes to onLate for the room's next prompt.
	w.Finish(func(body string) { late <- body })
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	select {
	case body := <-late:
		if !strings.HasPrefix(body, "NusaShell opened http://127.0.0.1:") ||
			!strings.HasSuffix(body, "continue in that tab.") {
			t.Fatalf("late note = %q", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no late note — the tail must still catch a late listener")
	}
	<-w.(*agentPageWatch).done
	if br.addedLen() != 1 {
		t.Fatalf("added %d tabs, want the tail's one open", br.addedLen())
	}
}

func TestAgentPageWatchStartedScansWithoutReport(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, _, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	// A tool call began and printed nothing — the ">/dev/null &" case:
	// Started alone must start the scans.
	w.Started()
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "unprinted port open", func() bool { return br.addedLen() == 1 })
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchNoteDroppedWhenPortDies(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started() // a call is in flight; also waits out the baseline read
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "open", func() bool { return br.addedLen() == 1 })
	// The server dies with its call before the note drains: no announce.
	ports.set(nil, nil)
	if notes := w.TakeNotes(); len(notes) != 0 {
		t.Fatalf("notes = %v, want none — the port is gone", notes)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchLateNoteDroppedWhenPortDies(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started() // a call is in flight; also waits out the baseline read
	w.Report("at " + rawurl)
	late := make(chan string, 4)
	w.Finish(func(body string) { late <- body })
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "tail open", func() bool { return br.addedLen() == 1 })
	// The page opened during the tail, then the port died before the
	// watch closed: onLate must not announce it.
	ports.set(nil, nil)
	select {
	case body := <-late:
		t.Fatalf("late note = %q for a dead port", body)
	case <-time.After(200 * time.Millisecond):
	}
	<-w.(*agentPageWatch).done
}

// A finished watch keeps scanning through its tail. When a second watch
// for the same thread starts inside that tail, the older watch is stale:
// a listener appearing after the new watch's baseline must not be opened
// or announced by the stale tail — the new generation judges it. The new
// watch here has not begun a tool, so nothing may open at all; a
// different thread's watch stays independent.
func TestAgentPageOverlappingTailYieldsToNewWatch(t *testing.T) {
	oldEvery, oldTail := agentPageScanEvery, agentPageTail
	agentPageScanEvery, agentPageTail = 5*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { agentPageScanEvery, agentPageTail = oldEvery, oldTail })

	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	port2, url2, _ := agentPageServer(t, agentPageHTML)

	// stopWatch is the failure-safe teardown: a watch that was never
	// finished keeps its goroutine scanning forever, so every watch
	// registers its stop before any assertion can fire. Finish is
	// idempotent — the explicit stops below make the cleanup a no-op.
	stopWatch := func(w dservice.AgentPageWatch) {
		t.Cleanup(func() { agentPageStop(t, w, func(string) {}) })
	}

	// Watch A runs its turn: the tool result's URL is reported while the
	// turn runs — a result cannot arrive after the turn has ended — then
	// Finish enters the tail.
	wA := app.WatchAgentPages(context.Background(), "c1", "")
	if wA == nil {
		t.Fatal("watch A is nil with the feature wired")
	}
	awA := wA.(*agentPageWatch)
	wA.Started()
	wA.Report("at " + rawurl)
	lateA := make(chan string, 4)
	wA.Finish(func(body string) { lateA <- body })
	t.Cleanup(func() { <-awA.done })

	// Watch B for the same thread starts while A's tail still runs; its
	// baseline completes before the listener exists. B never begins a
	// tool call, so its own scans stay off.
	wB := app.WatchAgentPages(context.Background(), "c1", "")
	if wB == nil {
		t.Fatal("watch B is nil with the feature wired")
	}
	awB := wB.(*agentPageWatch)
	stopWatch(wB)
	select {
	case <-awB.baselineReady:
	case <-time.After(3 * time.Second):
		t.Fatal("watch B's baseline read never landed")
	}

	// Only now does the listener appear — fresh to both watches' tables.
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))

	// Let scans run: B contributes no Listen calls until it begins, so
	// every read past this mark is A's tail. A fix that ends the stale
	// tail instead shows up as the reads simply stopping — either way
	// the assertion below is the same.
	calls := ports.listenCalls()
	deadline := time.Now().Add(500 * time.Millisecond)
	for ports.listenCalls() < calls+4 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(15 * time.Millisecond) // a few more ticks, then settle
	if n := br.addedLen(); n != 0 {
		t.Fatalf("a stale tail opened %d tabs after a newer watch began", n)
	}
	if tabs := br.Tabs("c1"); len(tabs) != 0 {
		t.Fatalf("a stale tail left %d tabs on c1", len(tabs))
	}

	// A's tail ends; its undrained notes must not reach onLate either.
	<-awA.done
	select {
	case body := <-lateA:
		t.Fatalf("stale tail emitted a late reminder: %q", body)
	case <-time.After(200 * time.Millisecond):
	}

	// Another thread's watch is unaffected: c2's own turn still opens
	// its page.
	wC := app.WatchAgentPages(context.Background(), "c2", "")
	stopWatch(wC)
	wC.Started()
	wC.Report("at " + url2)
	ports.add(port2, "127.0.0.1", agentPageConvHolder("c2"))
	agentPageWaitFor(t, "c2's page to open", func() bool { return br.addedLen() == 1 })
	if !strings.HasPrefix(br.lastAdd().load.URL, "http://127.0.0.1:") {
		t.Fatalf("c2 opened %q, want its printed page", br.lastAdd().load.URL)
	}
}

// A retired watch does no turn-end work: the file judgment never runs
// and notes already earned never reach onLate — the newer generation
// owns whatever the room hears next.
func TestAgentPageRetiredWatchSkipsTailWork(t *testing.T) {
	agentPageShrinkClocks(t)

	t.Run("late file stays closed", func(t *testing.T) {
		app, br, dir := agentPageFileFixture(t)
		p := docWrite(t, dir, "report.html", "<html><body>x</body></html>")
		agentPageFileMtime(t, p, time.Now().Add(time.Hour))
		w := app.WatchAgentPages(context.Background(), "c1", "")
		w.Started()
		w.ReportFile("report.html")
		late := make(chan string, 4)
		w.Finish(func(body string) { late <- body })
		// The next turn begins inside the tail: the file judgment and
		// the late notes belong to it now, not to this watch.
		app.BeginAgentPageTurn("c1")
		<-w.(*agentPageWatch).done
		select {
		case body := <-late:
			t.Fatalf("retired watch emitted a late reminder: %q", body)
		case <-time.After(200 * time.Millisecond):
		}
		time.Sleep(30 * time.Millisecond)
		if n := br.addedLen(); n != 0 {
			t.Fatalf("retired watch opened %d tabs — the file judgment must not run", n)
		}
	})

	t.Run("earned note is not delivered late", func(t *testing.T) {
		app, ports, br := agentPageFixture(t)
		port, rawurl, _ := agentPageServer(t, agentPageHTML)
		w := app.WatchAgentPages(context.Background(), "c1", "")
		w.Started()
		w.Report("at " + rawurl)
		ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
		agentPageWaitFor(t, "the page to open", func() bool { return br.addedLen() == 1 })
		// The note is earned but never drained; Finish's tail would
		// normally hand it to onLate — retirement must not.
		late := make(chan string, 4)
		w.Finish(func(body string) { late <- body })
		app.BeginAgentPageTurn("c1")
		<-w.(*agentPageWatch).done
		select {
		case body := <-late:
			t.Fatalf("retired watch emitted a late reminder: %q", body)
		case <-time.After(200 * time.Millisecond):
		}
	})
}

// BeginAgentPageTurn retires only its own conversation's watch: c2's
// watch keeps scanning and opening while c1's tail is retired.
func TestAgentPageBeginLeavesOtherRoomsScanning(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port1, url1, _ := agentPageServer(t, agentPageHTML)
	port2, url2, _ := agentPageServer(t, agentPageHTML)

	wA := app.WatchAgentPages(context.Background(), "c1", "")
	awA := wA.(*agentPageWatch)
	wA.Started()
	wA.Report("at " + url1)
	lateA := make(chan string, 4)
	wA.Finish(func(body string) { lateA <- body })
	t.Cleanup(func() { <-awA.done })

	wC := app.WatchAgentPages(context.Background(), "c2", "")
	t.Cleanup(func() { agentPageStop(t, wC, func(string) {}) })
	wC.Started()
	wC.Report("at " + url2)

	// c1's next turn begins: only c1's watch retires.
	app.BeginAgentPageTurn("c1")
	ports.add(port1, "127.0.0.1", agentPageConvHolder("c1"))
	ports.add(port2, "127.0.0.1", agentPageConvHolder("c2"))
	agentPageWaitFor(t, "c2's page to open", func() bool { return br.addedLen() == 1 })
	if got := br.lastAdd().load.URL; got != url2 {
		t.Fatalf("opened %q, want c2's %q — c1's retired tail must stay silent", got, url2)
	}
	time.Sleep(30 * time.Millisecond)
	if n := br.addedLen(); n != 1 {
		t.Fatalf("added %d tabs, want only c2's one", n)
	}
	<-awA.done
	select {
	case body := <-lateA:
		t.Fatalf("retired c1 watch emitted a late reminder: %q", body)
	case <-time.After(200 * time.Millisecond):
	}
}

// Begin, watch registration, and report calls race freely: the map and
// the retirement channels must stay consistent — the race detector is
// the assertion.
func TestAgentPageBeginRacesWatchLifecycle(t *testing.T) {
	agentPageShrinkClocks(t)
	app, _, _ := agentPageFixture(t)
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			app.BeginAgentPageTurn("c1")
		}()
		go func() {
			defer wg.Done()
			w := app.WatchAgentPages(context.Background(), "c1", "")
			if w == nil {
				return
			}
			w.Started()
			w.Report("at http://127.0.0.1:1/")
			w.Finish(func(string) {})
			<-w.(*agentPageWatch).done
		}()
	}
	wg.Wait()
}

// gateDocumentFiles parks the first Open call until released — the
// deterministic barrier that holds a watch's post-done file judgment
// mid-flight while the test begins the next turn.
type gateDocumentFiles struct {
	*docFiles
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (f *gateDocumentFiles) Open(ctx context.Context, convID, path string) (io.ReadCloser, fs.FileInfo, string, error) {
	f.once.Do(func() { close(f.entered) })
	select {
	case <-f.release:
	case <-ctx.Done():
		return nil, nil, "", ctx.Err()
	}
	return f.docFiles.Open(ctx, convID, path)
}

// A turn beginning while the old watch's post-done work is parked inside
// the file judgment still retires it: the registration outlives the run
// loop precisely so Begin can reach it, and the resumed judgment opens
// nothing and sends no late reminder.
func TestAgentPageRetireDuringPostDoneSkipsFileAndNotes(t *testing.T) {
	agentPageShrinkClocks(t)
	app, _, br := agentPageFixture(t)
	dir := t.TempDir()
	gate := &gateDocumentFiles{
		docFiles: &docFiles{dir: dir, machine: "local"},
		entered:  make(chan struct{}), release: make(chan struct{}),
	}
	app.UseDocuments(gate, &docStore{}, 8399)
	p := docWrite(t, dir, "report.html", "<html><body>x</body></html>")
	agentPageFileMtime(t, p, time.Now().Add(time.Hour))

	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.ReportFile("report.html")
	late := make(chan string, 4)
	w.Finish(func(body string) { late <- body })
	t.Cleanup(func() { agentPageStop(t, w, func(string) {}) })

	// The tail ends and the post-done goroutine parks inside Open —
	// the judgment is in flight, not finished.
	select {
	case <-gate.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the file judgment never reached Open")
	}
	app.BeginAgentPageTurn("c1")
	close(gate.release)

	// With the file read released, the resumed judgment is pure
	// in-memory work: the retired check turns it away before any tab or
	// note can exist. The bounded waits below are the file's usual
	// negative-assertion settle, not a race.
	select {
	case body := <-late:
		t.Fatalf("retired watch emitted a late reminder: %q", body)
	case <-time.After(100 * time.Millisecond):
	}
	time.Sleep(30 * time.Millisecond)
	if n := br.addedLen(); n != 0 {
		t.Fatalf("retired watch opened %d tabs — the file judgment must not complete", n)
	}
}

// A watch retired while its page probe is in flight opens nothing when
// the answer lands: the post-probe check drops the candidate before any
// tab, marker, retry spend, or late note. /json/version answers at once
// so the block sits on the page GET itself.
func TestAgentPageRetireDuringProbeSkipsOpen(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var gateOnce, relOnce sync.Once
	releaseIt := func() { relOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseIt)
	port, rawurl, _ := agentPageServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gateOnce.Do(func() { close(entered) })
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		agentPageHTML(w, r)
	})
	ctx := context.Background()
	w := app.WatchAgentPages(ctx, "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the page probe never reached the server")
	}
	// The probe is parked inside the handler: retire the watch, then let
	// the answer land.
	app.BeginAgentPageTurn("c1")
	releaseIt()
	late := make(chan string, 4)
	w.Finish(func(body string) { late <- body })
	agentPageWaitFor(t, "the watch to end", func() bool {
		select {
		case <-w.(*agentPageWatch).done:
			return true
		default:
			return false
		}
	})
	time.Sleep(30 * time.Millisecond)
	if n := br.addedLen(); n != 0 {
		t.Fatalf("retired watch opened %d tabs after its probe returned", n)
	}
	app.pageMu.Lock()
	_, marked := app.agentOpened["c1"]
	app.pageMu.Unlock()
	if marked {
		t.Fatal("retired watch set the agent-opened marker")
	}
	select {
	case body := <-late:
		t.Fatalf("retired watch emitted a late reminder: %q", body)
	default:
	}
}

// A watch retired while its tab open is in flight — parked inside the
// browser fake's AddTab before the tab publishes — must not publish the
// tab, set the agent-opened marker, earn a note, or deliver one late.
// The post-probe check cannot see this: the retirement lands after it.
func TestAgentPageRetireDuringOpenSkipsPublish(t *testing.T) {
	agentPageShrinkClocks(t)
	ports := &agentPagePortsFake{}
	br := &agentPageBrowserFake{sess: &agentPageSessionFake{}}
	gate := &agentPageGateBrowser{
		agentPageBrowserFake: br,
		entered:              make(chan struct{}), release: make(chan struct{}),
	}
	t.Cleanup(gate.releaseIt)
	app := New(gate, nil, nil, nil)
	app.UseAgentPages(AgentPageDeps{Ports: ports, Enabled: func() bool { return true }})
	port, rawurl, _ := agentPageServer(t, agentPageHTML)

	ctx := context.Background()
	w := app.WatchAgentPages(ctx, "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	select {
	case <-gate.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the tab open never reached AddTab")
	}
	// AddTab is parked before publishing: retire the watch, then let the
	// open finish.
	app.BeginAgentPageTurn("c1")
	gate.releaseIt()
	late := make(chan string, 4)
	w.Finish(func(body string) { late <- body })
	agentPageWaitFor(t, "the watch to end", func() bool {
		select {
		case <-w.(*agentPageWatch).done:
			return true
		default:
			return false
		}
	})
	time.Sleep(30 * time.Millisecond)
	if n := br.addedLen(); n != 0 {
		t.Fatalf("retired watch published %d tabs — the open must not commit", n)
	}
	app.pageMu.Lock()
	_, marked := app.agentOpened["c1"]
	app.pageMu.Unlock()
	if marked {
		t.Fatal("retired watch set the agent-opened marker")
	}
	if notes := w.TakeNotes(); len(notes) != 0 {
		t.Fatalf("retired watch earned notes: %v", notes)
	}
	select {
	case body := <-late:
		t.Fatalf("retired watch emitted a late reminder: %q", body)
	default:
	}
}

// agentPageLateCancelBrowser parks AddTab until released — an RPC still
// in flight when the watch is retired — then reports the cancelled
// context instead of publishing, the way a ctx-aware browser call does.
type agentPageLateCancelBrowser struct {
	*agentPageBrowserFake
	entered  chan struct{}
	release  chan struct{}
	gateOnce sync.Once
	relOnce  sync.Once
}

func (g *agentPageLateCancelBrowser) AddTab(ctx context.Context, convID string, load dservice.BrowserLoad, activate bool) (dservice.BrowserSession, error) {
	g.gateOnce.Do(func() { close(g.entered) })
	<-g.release
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return g.agentPageBrowserFake.AddTab(ctx, convID, load, activate)
}

func (g *agentPageLateCancelBrowser) releaseIt() {
	g.relOnce.Do(func() { close(g.release) })
}

// agentPageDeadlineBrowser parks AddTab until the call's own context
// deadline expires, then reports the error without publishing — an RPC
// that outlived its budget. It never adds a tab of its own.
type agentPageDeadlineBrowser struct {
	*agentPageBrowserFake
	entered  chan struct{}
	returned chan struct{}
	once     sync.Once
	retOnce  sync.Once
}

func (g *agentPageDeadlineBrowser) AddTab(ctx context.Context, convID string, load dservice.BrowserLoad, activate bool) (dservice.BrowserSession, error) {
	g.once.Do(func() { close(g.entered) })
	<-ctx.Done()
	g.retOnce.Do(func() { close(g.returned) })
	return nil, ctx.Err()
}

// Finish without a retirement must leave the tail fully working: a
// server that only starts listening inside the tail window still opens.
// The work context is the watch's own, never the caller's turn context.
func TestAgentPageFinishTailStillOpensLateServer(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	ctx := context.Background()
	w := app.WatchAgentPages(ctx, "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	before := ports.listenCalls()
	w.Finish(func(string) {})
	// Wait until the tail is demonstrably scanning, then add the
	// listener — it exists only inside the tail window.
	agentPageWaitFor(t, "the tail to start scanning", func() bool {
		return ports.listenCalls() > before
	})
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the tail to open the late server", func() bool { return br.addedLen() == 1 })
	agentPageWaitFor(t, "the watch to end", func() bool {
		select {
		case <-w.(*agentPageWatch).done:
			return true
		default:
			return false
		}
	})
}

// A watcher AddTab still in flight when the watch is retired returns
// cancelled — and must not let the before/after tab diff claim a tab
// another actor published meanwhile: the owner's tab stays untouched,
// unmarked, and unannounced.
func TestAgentPageRetireDuringOpenDoesNotClaimOwnerTab(t *testing.T) {
	agentPageShrinkClocks(t)
	ports := &agentPagePortsFake{}
	br := &agentPageBrowserFake{sess: &agentPageSessionFake{}}
	gate := &agentPageLateCancelBrowser{
		agentPageBrowserFake: br,
		entered:              make(chan struct{}), release: make(chan struct{}),
	}
	t.Cleanup(gate.releaseIt)
	app := New(gate, nil, nil, nil)
	app.UseAgentPages(AgentPageDeps{Ports: ports, Enabled: func() bool { return true }})
	port, rawurl, _ := agentPageServer(t, agentPageHTML)

	ctx := context.Background()
	w := app.WatchAgentPages(ctx, "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	select {
	case <-gate.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the tab open never reached AddTab")
	}
	app.BeginAgentPageTurn("c1")
	// The owner's own tab lands while the watcher's AddTab is still in
	// flight — exactly what the before/after diff could misattribute.
	if _, err := br.AddTab(context.Background(), "c1", dservice.BrowserLoad{URL: "https://owner.example/"}, true); err != nil {
		t.Fatalf("owner tab: %v", err)
	}
	gate.releaseIt()
	late := make(chan string, 4)
	w.Finish(func(body string) { late <- body })
	agentPageWaitFor(t, "the watch to end", func() bool {
		select {
		case <-w.(*agentPageWatch).done:
			return true
		default:
			return false
		}
	})
	time.Sleep(30 * time.Millisecond)
	// Exactly one tab exists — the owner's — and it still shows the
	// owner's page.
	if n := br.addedLen(); n != 1 {
		t.Fatalf("added %d tabs, want only the owner's", n)
	}
	if got := br.lastAdd().load.URL; got != "https://owner.example/" {
		t.Fatalf("last add url = %q, want the owner's tab", got)
	}
	for _, tab := range br.Tabs("c1") {
		if tab.URL != "https://owner.example/" {
			t.Fatalf("owner tab was touched: %q", tab.URL)
		}
	}
	if app.agentPageDone("c1", port) {
		t.Fatal("retired watch marked the port done")
	}
	app.pageMu.Lock()
	_, marked := app.agentOpened["c1"]
	app.pageMu.Unlock()
	if marked {
		t.Fatal("retired watch set the agent-opened marker")
	}
	if notes := w.TakeNotes(); len(notes) != 0 {
		t.Fatalf("retired watch earned notes: %v", notes)
	}
	select {
	case body := <-late:
		t.Fatalf("retired watch emitted a late reminder: %q", body)
	default:
	}
}

// The same misattribution hole without retirement: the watch stays
// current, but its AddTab returns only after the call's deadline expires
// — ctx.Err() set, retired() false. A tab the owner added meanwhile must
// not be claimed, marked, tracked, or announced.
func TestAgentPageOpenDeadlineDoesNotClaimOwnerTab(t *testing.T) {
	agentPageShrinkClocks(t)
	ports := &agentPagePortsFake{}
	br := &agentPageBrowserFake{sess: &agentPageSessionFake{}}
	gate := &agentPageDeadlineBrowser{
		agentPageBrowserFake: br,
		entered:              make(chan struct{}), returned: make(chan struct{}),
	}
	app := New(gate, nil, nil, nil)
	app.UseAgentPages(AgentPageDeps{Ports: ports, Enabled: func() bool { return true }})
	// Only the first page GET answers HTML: after the timed-out open the
	// retry budget burns on failed probes instead of parking in AddTab
	// again, so the watch ends promptly.
	var pageCalls atomic.Int32
	port, rawurl, _ := agentPageServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if pageCalls.Add(1) > 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		agentPageHTML(w, r)
	})

	ctx := context.Background()
	w := app.WatchAgentPages(ctx, "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	select {
	case <-gate.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the tab open never reached AddTab")
	}
	// The owner's tab lands while the watcher's AddTab is still in
	// flight — inside the call's deadline window.
	if _, err := br.AddTab(context.Background(), "c1", dservice.BrowserLoad{URL: "https://owner.example/"}, true); err != nil {
		t.Fatalf("owner tab: %v", err)
	}
	// The call's deadline expires; the fake reports it without
	// publishing. The watch itself was never retired.
	select {
	case <-gate.returned:
	case <-time.After(3 * agentPageScanTimeout):
		t.Fatal("AddTab never observed the deadline")
	}
	late := make(chan string, 4)
	w.Finish(func(body string) { late <- body })
	agentPageWaitFor(t, "the watch to end", func() bool {
		select {
		case <-w.(*agentPageWatch).done:
			return true
		default:
			return false
		}
	})
	time.Sleep(30 * time.Millisecond)
	if n := br.addedLen(); n != 1 {
		t.Fatalf("added %d tabs, want only the owner's", n)
	}
	if got := br.lastAdd().load.URL; got != "https://owner.example/" {
		t.Fatalf("last add url = %q, want the owner's tab", got)
	}
	for _, tab := range br.Tabs("c1") {
		if tab.URL != "https://owner.example/" {
			t.Fatalf("owner tab was touched: %q", tab.URL)
		}
	}
	if app.agentPageDone("c1", port) {
		t.Fatal("timed-out watch marked the port done")
	}
	app.pageMu.Lock()
	_, marked := app.agentOpened["c1"]
	app.pageMu.Unlock()
	if marked {
		t.Fatal("timed-out watch set the agent-opened marker")
	}
	if notes := w.TakeNotes(); len(notes) != 0 {
		t.Fatalf("timed-out watch earned notes: %v", notes)
	}
	select {
	case body := <-late:
		t.Fatalf("timed-out watch emitted a late reminder: %q", body)
	default:
	}
}

// Begin closes the old watch's retirement signal before it returns:
// the ordering is the contract a caller relies on, not a timing hope.
func TestAgentPageBeginSignalsRetirementBeforeReturning(t *testing.T) {
	agentPageShrinkClocks(t)
	app, _, _ := agentPageFixture(t)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	t.Cleanup(func() { agentPageStop(t, w, func(string) {}) })
	app.BeginAgentPageTurn("c1")
	if !w.(*agentPageWatch).retired() {
		t.Fatal("Begin returned before the retirement signal closed")
	}
}

func TestAgentPageWatchFinishTailScansThenEnds(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, _ := agentPageFixture(t)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	wc := w.(*agentPageWatch)
	w.Started()
	time.Sleep(20 * time.Millisecond)
	before := ports.listenCalls()
	w.Finish(func(string) {})
	<-wc.done
	// The tail keeps scanning for agentPageTail — port reads continue
	// after Finish, bounded by the tick — then the watch ends and the
	// table is never read again.
	calls := ports.listenCalls() - before
	if calls < 2 || calls > 20 {
		t.Fatalf("tail made %d port reads, want the tick-bounded handful", calls)
	}
	after := ports.listenCalls()
	time.Sleep(10 * time.Millisecond)
	if got := ports.listenCalls(); got != after {
		t.Fatalf("port table read after the watch ended: %d → %d", after, got)
	}
}

func TestAgentPageWatchFailedOpenCountsAgainstTries(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	br.addErr = fmt.Errorf("no browser")
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started() // a call is in flight; also waits out the baseline read
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "probe tries exhausted", func() bool { return br.addCalls() >= agentPageProbeTries })
	calls := br.addCalls()
	time.Sleep(40 * time.Millisecond)
	if got := br.addCalls(); got != calls {
		t.Fatalf("open retried after giving up: %d → %d calls", calls, got)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchEnabledReadLive(t *testing.T) {
	agentPageShrinkClocks(t)
	on := true
	ports := &agentPagePortsFake{}
	br := &agentPageBrowserFake{sess: &agentPageSessionFake{}}
	app := New(br, nil, nil, nil)
	app.UseAgentPages(AgentPageDeps{Ports: ports, Enabled: func() bool { return on }})
	w := app.WatchAgentPages(context.Background(), "c1", "")
	if w == nil {
		t.Fatal("enabled watch must start")
	}
	agentPageStop(t, w, func(string) {})
	on = false
	if w := app.WatchAgentPages(context.Background(), "c2", ""); w != nil {
		t.Fatal("a switched-off feature must not watch")
	}
}

func TestAgentPageWatchWiresWhileSettingOff(t *testing.T) {
	agentPageShrinkClocks(t)
	on := false
	ports := &agentPagePortsFake{}
	br := &agentPageBrowserFake{sess: &agentPageSessionFake{}}
	app := New(br, nil, nil, nil)
	// The setting is off at wiring time: the deps must still store —
	// the switch is read per watch, not once at startup.
	app.UseAgentPages(AgentPageDeps{Ports: ports, Enabled: func() bool { return on }})
	if w := app.WatchAgentPages(context.Background(), "c1", ""); w != nil {
		t.Fatal("off at wiring and at watch time must not watch")
	}
	on = true
	w := app.WatchAgentPages(context.Background(), "c2", "")
	if w == nil {
		t.Fatal("a watch after the switch flipped on must run without rewiring")
	}
	agentPageStop(t, w, func(string) {})
	on = false
	if w := app.WatchAgentPages(context.Background(), "c3", ""); w != nil {
		t.Fatal("switched off again must not watch")
	}
}

func TestAgentPageWatchBaselineErrorScansNoPorts(t *testing.T) {
	agentPageShrinkClocks(t)
	ports := &agentPagePortsFake{listenErr: 1}
	br := &agentPageBrowserFake{sess: &agentPageSessionFake{}}
	app := New(br, nil, nil, nil)
	app.UseAgentPages(AgentPageDeps{Ports: ports, Enabled: func() bool { return true }})
	dir := t.TempDir()
	app.UseDocuments(&docFiles{dir: dir, machine: "local"}, &docStore{}, 8399)
	// Already listening before the watch: with no baseline it would
	// pass for the turn's own server — the failed read must keep every
	// port closed instead of reading as an empty baseline.
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	ports.set([]dservice.ListeningPort{{Port: port, Addr: "127.0.0.1"}},
		map[int]dservice.PortHolder{port: agentPageConvHolder("c1")})
	p := docWrite(t, dir, "report.html", "<html><body>x</body></html>")
	agentPageFileMtime(t, p, time.Now().Add(time.Hour))
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("old server at " + rawurl)
	w.ReportFile("report.html")
	agentPageStop(t, w, func(string) {})
	// File handling still runs: the one qualifying file opens…
	agentPageWaitFor(t, "the file tab", func() bool { return br.addedLen() == 1 })
	if !strings.Contains(br.lastAdd().load.URL, ".localhost:") {
		t.Fatalf("opened url = %q, want the file's document page", br.lastAdd().load.URL)
	}
	// …and the preexisting port never opened despite its printed URL.
	time.Sleep(30 * time.Millisecond)
	if br.addedLen() != 1 {
		t.Fatalf("added %d tabs — port scanning must stay off after a baseline error", br.addedLen())
	}
}

// agentPageWaitMark waits until the thread's foreground page is recorded: the
// watch writes the mark after the tab was added, so a test that saw the tab
// may still be ahead of it.
func agentPageWaitMark(t *testing.T, app *App, convID string) {
	t.Helper()
	agentPageWaitFor(t, "the opened-page mark", func() bool {
		app.pageMu.Lock()
		defer app.pageMu.Unlock()
		_, marked := app.agentOpened[convID]
		return marked
	})
}

func TestAgentPageWatchAgentOpenedMark(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "ag1")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", dservice.PortHolder{PID: 424242, Marker: "agent:ag1", Readable: true})
	agentPageWaitFor(t, "open", func() bool { return br.addedLen() == 1 })
	agentPageWaitMark(t, app, "c1")
	// The state's active tab is the opened one → AgentOpened marks.
	st := dservice.BrowserState{Tabs: br.Tabs("c1")}
	if !app.agentOpenedForeground("c1", st) {
		t.Fatal("foreground agent-opened page must mark AgentOpened")
	}
	// The owner navigates the tab elsewhere → the mark clears itself.
	br.mu.Lock()
	br.tabs[0].URL = "https://example.com/"
	br.mu.Unlock()
	st = dservice.BrowserState{Tabs: br.Tabs("c1")}
	if app.agentOpenedForeground("c1", st) {
		t.Fatal("AgentOpened must clear when the tab shows another page")
	}
	agentPageStop(t, w, func(string) {})
}

// agentPageRedirectServer serves /redirect → 302 /landing (HTML) and
// /direct (HTML) on one loopback port.
func agentPageRedirectServer(t *testing.T) (port int, base string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/landing", http.StatusFound)
	})
	mux.HandleFunc("/landing", agentPageHTML)
	mux.HandleFunc("/direct", agentPageHTML)
	port, url, _ := agentPageServer(t, mux.ServeHTTP)
	return port, url
}

// A printed URL that redirects: the browser navigates the printed
// target, but the foreground mark follows the probe's landed URL — the
// address the tab actually shows.
func TestAgentPageWatchRedirectMarksLandedURL(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, base := agentPageRedirectServer(t)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	printed := base + "/redirect"
	w.Report("at " + printed)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "open", func() bool { return br.addedLen() == 1 })
	agentPageWaitMark(t, app, "c1")
	add := br.lastAdd()
	if add.load.URL != printed {
		t.Fatalf("navigated url = %q, want the printed target %q — redirects are the browser's own walk", add.load.URL, printed)
	}
	// The fake browser does not resolve redirects: land the tab on the
	// probe's final URL the way the real navigation would have.
	landed := base + "/landing"
	br.mu.Lock()
	br.tabs[0].URL = landed
	br.mu.Unlock()
	app.pageMu.Lock()
	op, marked := app.agentOpened["c1"]
	app.pageMu.Unlock()
	if !marked || op.url != landed {
		t.Fatalf("agentOpened mark = %+v present=%v, want the landed URL %q", op, marked, landed)
	}
	st := dservice.BrowserState{Tabs: br.Tabs("c1")}
	if !app.agentOpenedForeground("c1", st) {
		t.Fatal("the active tab on the landed URL must mark AgentOpened")
	}
	// Owner navigation elsewhere clears the mark.
	br.mu.Lock()
	br.tabs[0].URL = base + "/other"
	br.mu.Unlock()
	st = dservice.BrowserState{Tabs: br.Tabs("c1")}
	if app.agentOpenedForeground("c1", st) {
		t.Fatal("AgentOpened must clear when the tab navigates away")
	}
	// The mark also requires the marked tab itself to be active.
	br.mu.Lock()
	br.tabs[0].URL = landed
	br.tabs[0].Active = false
	br.tabs = append(br.tabs, dservice.BrowserTab{ID: "t2", URL: landed, Active: true})
	br.mu.Unlock()
	st = dservice.BrowserState{Tabs: br.Tabs("c1")}
	if app.agentOpenedForeground("c1", st) {
		t.Fatal("AgentOpened must not mark a different active tab")
	}
	agentPageStop(t, w, func(string) {})
}

// A direct 200 keeps marking the URL it was given — the landed URL is
// the printed one.
func TestAgentPageWatchDirectMarksPrintedURL(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, base := agentPageRedirectServer(t)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	printed := base + "/direct"
	w.Report("at " + printed)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "open", func() bool { return br.addedLen() == 1 })
	agentPageWaitMark(t, app, "c1")
	st := dservice.BrowserState{Tabs: br.Tabs("c1")}
	if !app.agentOpenedForeground("c1", st) {
		t.Fatal("a direct page must mark AgentOpened on its printed URL")
	}
	agentPageStop(t, w, func(string) {})
}

// A background open — the owner is driving the tab — earns no mark even
// when the probe's redirect lands somewhere else.
func TestAgentPageWatchRedirectBackgroundStaysUnmarked(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, base := agentPageRedirectServer(t)
	br.sess.setLease("owner-view")
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	printed := base + "/redirect"
	w.Report("at " + printed)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "open", func() bool { return br.addedLen() == 1 })
	if br.lastAdd().activate {
		t.Fatal("owner driving must open in the background")
	}
	br.mu.Lock()
	br.tabs[0].URL = base + "/landing"
	br.tabs[0].Active = true
	br.mu.Unlock()
	app.pageMu.Lock()
	_, marked := app.agentOpened["c1"]
	app.pageMu.Unlock()
	if marked {
		t.Fatal("a background open must not set the agent-opened mark")
	}
	agentPageStop(t, w, func(string) {})
}

// agentPageNativeFixture wires the agent-page fixture to a live native
// connector, so the watch's opens go through the Desktop bridge instead
// of chromedp. It returns the connector fake; conn.live(t) is the bridge
// the registration handed out.
func agentPageNativeFixture(t *testing.T) (*App, *agentPagePortsFake, *connectorFake) {
	t.Helper()
	app, ports, _ := agentPageFixture(t)
	app.now = newTestClock().Now
	conn := &connectorFake{}
	app.UseNativeConnector(conn.connect)
	if err := app.RegisterNative(context.Background(), nativeTestEndpoint, nativeTestToken); err != nil {
		t.Fatal(err)
	}
	return app, ports, conn
}

// The native bridge follows the same landed-URL mark: it is asked for
// the printed /redirect, the page it reports landing on /landing is what
// AgentOpened matches, and an owner navigation or tab switch clears it.
func TestAgentPageWatchNativeRedirectMarksLandedURL(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, conn := agentPageNativeFixture(t)
	port, base := agentPageRedirectServer(t)
	nf := conn.live(t)
	landed := base + "/landing"
	nf.mu.Lock()
	nf.navigateFunc = func(_ context.Context, _, _ string, load dservice.BrowserLoad) (dservice.BrowserPage, error) {
		return dservice.BrowserPage{URL: landed, Title: "Native " + landed, Width: 1280, Height: 800}, nil
	}
	nf.mu.Unlock()
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	printed := base + "/redirect"
	w.Report("at " + printed)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	aw := w.(*agentPageWatch)
	agentPageWaitFor(t, "open and mark", func() bool {
		aw.mu.Lock()
		opened := aw.opened
		aw.mu.Unlock()
		app.pageMu.Lock()
		_, marked := app.agentOpened["c1"]
		app.pageMu.Unlock()
		return opened && marked
	})
	args, _ := nf.argsOf("Navigate")
	load, ok := args.(dservice.BrowserLoad)
	if !ok || load.URL != printed {
		t.Fatalf("native navigate load = %#v, want the printed target %q — redirects are the browser's own walk", args, printed)
	}
	tabID := nf.lastTabID("c1")
	app.pageMu.Lock()
	op, marked := app.agentOpened["c1"]
	app.pageMu.Unlock()
	if !marked || op.tabID != tabID || op.url != landed {
		t.Fatalf("agentOpened mark = %+v present=%v, want tab %q on the landed URL %q", op, marked, tabID, landed)
	}
	st := dservice.BrowserState{Tabs: []dservice.BrowserTab{{ID: tabID, URL: landed, Active: true}}}
	if !app.agentOpenedForeground("c1", st) {
		t.Fatal("the active native tab on the landed URL must mark AgentOpened")
	}
	// Owner navigation elsewhere clears the mark.
	st.Tabs[0].URL = base + "/other"
	if app.agentOpenedForeground("c1", st) {
		t.Fatal("AgentOpened must clear when the native tab navigates away")
	}
	// The mark also requires the marked tab itself to be active.
	st.Tabs[0].URL = landed
	st.Tabs[0].Active = false
	st.Tabs = append(st.Tabs, dservice.BrowserTab{ID: "tab-x", URL: landed, Active: true})
	if app.agentOpenedForeground("c1", st) {
		t.Fatal("AgentOpened must not mark a different active native tab")
	}
	agentPageStop(t, w, func(string) {})
}

// A native browser already holding a real page opens the watch's page in
// the background: the bridge navigates a fresh tab but nothing is marked.
func TestAgentPageWatchNativeRedirectBackgroundStaysUnmarked(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, conn := agentPageNativeFixture(t)
	port, base := agentPageRedirectServer(t)
	nf := conn.live(t)
	landed := base + "/landing"
	nf.mu.Lock()
	nf.tabs["c1"] = []dservice.NativeBrowserTab{{
		ID:   "tab-held",
		Page: dservice.BrowserPage{URL: "https://example.com/", Title: "held", Width: 1280, Height: 800},
	}}
	nf.navigateFunc = func(_ context.Context, _, _ string, load dservice.BrowserLoad) (dservice.BrowserPage, error) {
		return dservice.BrowserPage{URL: landed, Title: "Native " + landed, Width: 1280, Height: 800}, nil
	}
	nf.mu.Unlock()
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	printed := base + "/redirect"
	w.Report("at " + printed)
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	aw := w.(*agentPageWatch)
	agentPageWaitFor(t, "open", func() bool {
		aw.mu.Lock()
		defer aw.mu.Unlock()
		return aw.opened
	})
	args, _ := nf.argsOf("Navigate")
	load, ok := args.(dservice.BrowserLoad)
	if !ok || load.URL != printed {
		t.Fatalf("native navigate load = %#v, want the printed target %q", args, printed)
	}
	// opened is set before a possible markAgentOpened, so finish the
	// watch first — only then is mark absence guaranteed, not racy.
	agentPageStop(t, w, func(string) {})
	app.pageMu.Lock()
	_, marked := app.agentOpened["c1"]
	app.pageMu.Unlock()
	if marked {
		t.Fatal("a background native open must not set the agent-opened mark")
	}
}

// mcpHolder is the marker an owner-configured stdio MCP server carries.
func mcpHolder(server string) dservice.PortHolder {
	return dservice.PortHolder{PID: 424242, Marker: dservice.AgentPageMarkerMCP + server, Readable: true}
}

func TestAgentPageWatchMCPBaselinePortOpens(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	// The server's own web UI listens before the turn's baseline.
	ports.set([]dservice.ListeningPort{{Port: port, Addr: "127.0.0.1"}},
		map[int]dservice.PortHolder{port: mcpHolder("docs")})
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.ReportMCP("docs", "ui at "+rawurl)
	agentPageWaitFor(t, "the MCP server's page to open", func() bool { return br.addedLen() == 1 })
	if !strings.HasPrefix(br.lastAdd().load.URL, "http://127.0.0.1:") {
		t.Fatalf("opened url = %q, want the printed page", br.lastAdd().load.URL)
	}
	agentPageStop(t, w, func(string) {})
}

func TestAgentPageWatchMCPBaselinePortStaysClosed(t *testing.T) {
	cases := []struct {
		name string
		rep  func(w dservice.AgentPageWatch, rawurl string)
	}{
		{"an ordinary print never opens an mcp-held port",
			func(w dservice.AgentPageWatch, u string) { w.Report("ui at " + u) }},
		{"another server's print never opens it",
			func(w dservice.AgentPageWatch, u string) { w.ReportMCP("other", "ui at "+u) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agentPageShrinkClocks(t)
			app, ports, br := agentPageFixture(t)
			port, rawurl, _ := agentPageServer(t, agentPageHTML)
			ports.set([]dservice.ListeningPort{{Port: port, Addr: "127.0.0.1"}},
				map[int]dservice.PortHolder{port: mcpHolder("docs")})
			w := app.WatchAgentPages(context.Background(), "c1", "")
			w.Started()
			tc.rep(w, rawurl)
			time.Sleep(40 * time.Millisecond)
			if br.addedLen() != 0 {
				t.Fatalf("added %d tabs — the mcp-held baseline port must stay closed", br.addedLen())
			}
			agentPageStop(t, w, func(string) {})
		})
	}
}

func TestAgentPageWatchMCPFreshPortOpens(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.ReportMCP("docs", "ui at "+rawurl)
	ports.add(port, "127.0.0.1", mcpHolder("docs"))
	agentPageWaitFor(t, "the MCP server's page to open", func() bool { return br.addedLen() == 1 })
	agentPageStop(t, w, func(string) {})
}

// agentPageFileFixture wires documents over a temp dir for the file
// judgment tests.
func agentPageFileFixture(t *testing.T) (*App, *agentPageBrowserFake, string) {
	t.Helper()
	app, _, br := agentPageFixture(t)
	dir := t.TempDir()
	app.UseDocuments(&docFiles{dir: dir, machine: "local"}, &docStore{}, 8399)
	return app, br, dir
}

func agentPageFileMtime(t *testing.T, path string, mtime time.Time) {
	t.Helper()
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestAgentPageWatchFileCandidates(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, dir string) []string
		wantAdd int
	}{
		{"one qualifying file opens",
			func(t *testing.T, dir string) []string {
				p := docWrite(t, dir, "report.html", "<html><body>x</body></html>")
				agentPageFileMtime(t, p, time.Now().Add(time.Hour))
				return []string{"report.html"}
			}, 1},
		{"two qualifying files open none",
			func(t *testing.T, dir string) []string {
				for _, n := range []string{"a.html", "b.html"} {
					p := docWrite(t, dir, n, "<html><body>x</body></html>")
					agentPageFileMtime(t, p, time.Now().Add(time.Hour))
				}
				return []string{"a.html", "b.html"}
			}, 0},
		{"a file not modified this turn stays closed",
			func(t *testing.T, dir string) []string {
				p := docWrite(t, dir, "old.html", "<html><body>x</body></html>")
				agentPageFileMtime(t, p, time.Now().Add(-time.Hour))
				return []string{"old.html"}
			}, 0},
		{"a text file has no visual viewer",
			func(t *testing.T, dir string) []string {
				p := docWrite(t, dir, "notes.txt", "plain text")
				agentPageFileMtime(t, p, time.Now().Add(time.Hour))
				return []string{"notes.txt"}
			}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agentPageShrinkClocks(t)
			app, br, dir := agentPageFileFixture(t)
			w := app.WatchAgentPages(context.Background(), "c1", "")
			w.Started()
			for _, c := range tc.prepare(t, dir) {
				w.ReportFile(c)
			}
			agentPageStop(t, w, func(string) {})
			agentPageWaitFor(t, "the file judgment", func() bool { return br.addedLen() == tc.wantAdd })
			if tc.wantAdd == 0 {
				time.Sleep(30 * time.Millisecond)
				if br.addedLen() != 0 {
					t.Fatalf("added %d tabs, want none", br.addedLen())
				}
			}
		})
	}
}

func TestAgentPageWatchFileOpensOncePerThread(t *testing.T) {
	agentPageShrinkClocks(t)
	app, br, dir := agentPageFileFixture(t)
	p := docWrite(t, dir, "report.html", "<html><body>x</body></html>")
	agentPageFileMtime(t, p, time.Now().Add(time.Hour))
	for range 2 {
		w := app.WatchAgentPages(context.Background(), "c1", "")
		w.Started()
		w.ReportFile("report.html")
		agentPageStop(t, w, func(string) {})
	}
	agentPageWaitFor(t, "the file tab", func() bool { return br.addedLen() == 1 })
	time.Sleep(30 * time.Millisecond)
	if br.addedLen() != 1 {
		t.Fatalf("added %d tabs — the same file must open once per thread", br.addedLen())
	}
	if !strings.Contains(br.lastAdd().load.URL, ".localhost:") {
		t.Fatalf("opened url = %q, want the document capability", br.lastAdd().load.URL)
	}
}

func TestAgentPageWatchServerPageWinsOverFile(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	dir := t.TempDir()
	app.UseDocuments(&docFiles{dir: dir, machine: "local"}, &docStore{}, 8399)
	p := docWrite(t, dir, "report.html", "<html><body>x</body></html>")
	agentPageFileMtime(t, p, time.Now().Add(time.Hour))
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "")
	w.Started()
	w.Report("at " + rawurl)
	w.ReportFile("report.html")
	ports.add(port, "127.0.0.1", agentPageConvHolder("c1"))
	agentPageWaitFor(t, "the server page", func() bool { return br.addedLen() == 1 })
	agentPageStop(t, w, func(string) {})
	time.Sleep(40 * time.Millisecond)
	if br.addedLen() != 1 {
		t.Fatalf("added %d tabs — a turn that opened a server page opens no file", br.addedLen())
	}
	if !strings.HasPrefix(br.lastAdd().load.URL, "http://127.0.0.1:") {
		t.Fatalf("opened url = %q, want the server page", br.lastAdd().load.URL)
	}
}

func TestAgentPageStoppedMarksAndClears(t *testing.T) {
	old := agentPagePollEvery
	agentPagePollEvery = 5 * time.Millisecond
	t.Cleanup(func() { agentPagePollEvery = old })
	app, ports, br := agentPageFixture(t)
	const port = 45678
	raw := "http://127.0.0.1:45678/"
	br.mu.Lock()
	br.tabs = []dservice.BrowserTab{{ID: "t1", URL: raw, Active: true}}
	br.sess.state = dservice.BrowserState{
		Page: dservice.BrowserPage{URL: raw},
		Tabs: []dservice.BrowserTab{{ID: "t1", URL: raw, Active: true}},
	}
	br.mu.Unlock()
	ports.set([]dservice.ListeningPort{{Port: port, Addr: "127.0.0.1"}}, nil)
	app.trackAgentPage("c1", "t1", port)
	stopped := func() bool {
		st, ok, err := app.Status(context.Background(), "c1")
		if err != nil || !ok {
			t.Fatalf("status: ok=%v err=%v", ok, err)
		}
		return st.Page.Stopped
	}
	if stopped() {
		t.Fatal("a listening port must not mark the page stopped")
	}
	ports.set(nil, nil)
	agentPageWaitFor(t, "the stopped mark", func() bool { return stopped() })
	st, _, _ := app.Status(context.Background(), "c1")
	if !st.Tabs[0].Stopped {
		t.Fatal("the tab itself must carry the stopped flag")
	}
	ports.set([]dservice.ListeningPort{{Port: port, Addr: "127.0.0.1"}}, nil)
	agentPageWaitFor(t, "the cleared mark", func() bool { return !stopped() })
	// A tab that navigated away drops its tracking; the flag clears with it.
	ports.set(nil, nil)
	br.mu.Lock()
	br.tabs[0].URL = "https://example.com/"
	br.mu.Unlock()
	agentPageWaitFor(t, "the dropped tracking", func() bool {
		_, ok := app.pageTrack.stoppedSnapshot("c1")["t1"]
		return !ok
	})
}
