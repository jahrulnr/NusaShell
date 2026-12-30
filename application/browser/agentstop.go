package appbrowser

// The stopped-server check: while the watcher has pages it opened still
// in a tab, the tracker polls the host's port table every
// agentPagePollEvery and marks each tracked tab's page stopped when its
// port stops listening — clearing when it listens again. With nothing
// tracked nothing runs.

import (
	"context"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// agentPagePollEvery is a var so tests can shrink the check's clock;
// production polls every five seconds.
var agentPagePollEvery = 5 * time.Second

// agentPageTracker is the App's record of agent-opened server pages:
// convID → tabID → the port that tab's page serves. down mirrors it as
// convID → tabID → stopped, the flags presentState reads.
type agentPageTracker struct {
	app *App

	mu      sync.Mutex
	tabs    map[string]map[string]int
	down    map[string]map[string]bool
	running bool
	every   time.Duration
	cancel  context.CancelFunc
	done    chan struct{}
}

// pageTracker answers the App's tracker, creating it on first use.
func (a *App) pageTracker() *agentPageTracker {
	a.pageMu.Lock()
	defer a.pageMu.Unlock()
	if a.pageTrack == nil {
		a.pageTrack = &agentPageTracker{
			app: a, tabs: map[string]map[string]int{}, down: map[string]map[string]bool{},
		}
	}
	return a.pageTrack
}

// trackAgentPage records that tabID of convID shows the server page on
// port and makes sure the poller runs.
func (a *App) trackAgentPage(convID, tabID string, port int) {
	if tabID == "" || port <= 0 {
		return
	}
	t := a.pageTracker()
	t.mu.Lock()
	if t.tabs[convID] == nil {
		t.tabs[convID] = map[string]int{}
	}
	t.tabs[convID][tabID] = port
	if !t.running {
		t.running = true
		t.every = agentPagePollEvery
		ctx, cancel := context.WithCancel(context.Background())
		t.cancel, t.done = cancel, make(chan struct{})
		go t.run(ctx)
	}
	t.mu.Unlock()
}

// drop forgets everything the thread had tracked — its browser closed.
func (t *agentPageTracker) drop(convID string) {
	t.mu.Lock()
	delete(t.tabs, convID)
	delete(t.down, convID)
	t.mu.Unlock()
}

// stoppedSnapshot answers the thread's stopped flags by tab id.
func (t *agentPageTracker) stoppedSnapshot(convID string) map[string]bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]bool, len(t.down[convID]))
	for tabID, stopped := range t.down[convID] {
		out[tabID] = stopped
	}
	return out
}

// run polls until the cancel lands or nothing is tracked anymore — the
// last tick with an empty set stops the loop for good.
func (t *agentPageTracker) run(ctx context.Context) {
	defer close(t.done)
	tick := time.NewTicker(t.every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.tick(ctx)
		}
	}
}

// tick reconciles the tracked tabs against the live tab lists, asks the
// port table once for every port still tracked, and republishes the
// stopped set when it moved — pushing the state to chrome watchers.
func (t *agentPageTracker) tick(ctx context.Context) {
	t.mu.Lock()
	if len(t.tabs) == 0 {
		t.running = false
		if t.cancel != nil {
			t.cancel()
		}
		t.mu.Unlock()
		return
	}
	tracked := make(map[string]map[string]int, len(t.tabs))
	for convID, tabs := range t.tabs {
		cp := make(map[string]int, len(tabs))
		for tabID, port := range tabs {
			cp[tabID] = port
		}
		tracked[convID] = cp
	}
	t.mu.Unlock()

	// A tab that closed or navigated away drops its tracking; a tab
	// list that cannot be read keeps every entry — unverifiable is not
	// gone.
	ports := map[int]bool{}
	for convID, tabs := range tracked {
		urls, ok := t.app.agentTabURLs(ctx, convID)
		if !ok {
			for _, port := range tabs {
				ports[port] = true
			}
			continue
		}
		t.mu.Lock()
		for tabID, port := range tabs {
			if agentPageURLPort(urls[tabID]) != port {
				delete(t.tabs[convID], tabID)
				delete(t.down[convID], tabID)
				continue
			}
			ports[port] = true
		}
		if len(t.tabs[convID]) == 0 {
			delete(t.tabs, convID)
			delete(t.down, convID)
		}
		t.mu.Unlock()
	}

	live := map[int]bool{}
	if len(ports) > 0 {
		lctx, cancel := context.WithTimeout(ctx, agentPageScanTimeout)
		listeners, err := t.app.pageDeps.Ports.Listen(lctx)
		cancel()
		if err != nil {
			return
		}
		for _, l := range listeners {
			live[l.Port] = true
		}
	}

	// Recompute the stopped set under the lock and see whether it moved.
	t.mu.Lock()
	changed := map[string]bool{}
	for convID, tabs := range t.tabs {
		if t.down[convID] == nil {
			t.down[convID] = map[string]bool{}
		}
		for tabID, port := range tabs {
			stopped := !live[port]
			if t.down[convID][tabID] != stopped {
				t.down[convID][tabID] = stopped
				changed[convID] = true
			}
		}
	}
	t.mu.Unlock()
	for convID := range changed {
		if s, ok := t.app.browser.Session(convID); ok {
			s.NotifyState()
		}
	}
}

// agentTabURLs lists the thread's tab id → address on whichever browser
// path answers; false when the list cannot be read this tick.
func (a *App) agentTabURLs(ctx context.Context, convID string) (map[string]string, bool) {
	if nb, ok := a.nativeLive(); ok {
		lctx, cancel := context.WithTimeout(ctx, agentPageScanTimeout)
		tabs, _, err := a.nativeTabs(lctx, convID, nb)
		cancel()
		if err != nil {
			return nil, false
		}
		out := make(map[string]string, len(tabs))
		for _, t := range tabs {
			out[t.ID] = t.Page.URL
		}
		return out, true
	}
	out := map[string]string{}
	for _, t := range a.browser.Tabs(convID) {
		out[t.ID] = t.URL
	}
	return out, true
}

// agentPageStopped marks the state's pages whose tracked port stopped
// listening: the page of the active tab, and each tab's own flag.
func (a *App) agentPageStopped(convID string, st *dservice.BrowserState) {
	a.pageMu.Lock()
	t := a.pageTrack
	a.pageMu.Unlock()
	if t == nil {
		return
	}
	down := t.stoppedSnapshot(convID)
	if len(down) == 0 {
		return
	}
	active := ""
	for i := range st.Tabs {
		st.Tabs[i].Stopped = down[st.Tabs[i].ID]
		if st.Tabs[i].Active {
			active = st.Tabs[i].ID
		}
	}
	st.Page.Stopped = down[active]
}
