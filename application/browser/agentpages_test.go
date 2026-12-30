package appbrowser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// agentPagePortsFake is a controllable PortListeners: the test sets the
// listener table and the holder answers directly.
type agentPagePortsFake struct {
	mu        sync.Mutex
	listeners []dservice.ListeningPort
	holders   map[int]dservice.PortHolder
}

func (f *agentPagePortsFake) Listen(context.Context) ([]dservice.ListeningPort, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]dservice.ListeningPort(nil), f.listeners...), nil
}

func (f *agentPagePortsFake) Holders(_ context.Context, ports []int) (map[int]dservice.PortHolder, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[int]dservice.PortHolder{}
	for _, p := range ports {
		if h, ok := f.holders[p]; ok {
			out[p] = h
		}
	}
	return out, nil
}

func (f *agentPagePortsFake) set(listeners []dservice.ListeningPort, holders map[int]dservice.PortHolder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listeners = listeners
	f.holders = holders
}

func (f *agentPagePortsFake) add(port int, addr string, holder dservice.PortHolder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listeners = append(f.listeners, dservice.ListeningPort{Port: port, Addr: addr})
	if f.holders == nil {
		f.holders = map[int]dservice.PortHolder{}
	}
	f.holders[port] = holder
}

// agentPageSessionFake is the BrowserSession the chromedp-path tests
// need: only State is read.
type agentPageSessionFake struct {
	dservice.BrowserSession
	state dservice.BrowserState
}

func (s *agentPageSessionFake) State() dservice.BrowserState { return s.state }
func (s *agentPageSessionFake) NotifyState()                 {}

// agentPageBrowserFake is a chromedp-path Browser: tabs, adds, and
// navigates are recorded; everything else is the embedded nil port.
type agentPageBrowserFake struct {
	dservice.Browser
	mu        sync.Mutex
	tabs      []dservice.BrowserTab
	active    int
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
	br.sess.state.Lease.Controller = "owner-view"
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

func TestAgentPageWatchAgentOpenedMark(t *testing.T) {
	agentPageShrinkClocks(t)
	app, ports, br := agentPageFixture(t)
	port, rawurl, _ := agentPageServer(t, agentPageHTML)
	w := app.WatchAgentPages(context.Background(), "c1", "ag1")
	w.Started()
	w.Report("at " + rawurl)
	ports.add(port, "127.0.0.1", dservice.PortHolder{PID: 424242, Marker: "agent:ag1", Readable: true})
	agentPageWaitFor(t, "open", func() bool { return br.addedLen() == 1 })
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
	for i := 0; i < 2; i++ {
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
