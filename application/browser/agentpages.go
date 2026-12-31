package appbrowser

// The agent-page watcher: while a qualifying turn runs, it reads the
// host's listening-port table, keeps what the turn's tool results printed,
// probes the new loopback ports the domain rule admits, and opens the
// page in the thread's browser tab — once per (thread, port). It never
// delays a tool result: every scan and probe runs on the watch's own
// goroutine, and the note it earns reaches the agent as an appended
// reminder, never an edit of what was sent.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// agentPageScanEvery and agentPageTail are vars so tests can shrink the
// watch's clocks; production values are the constants' namesakes.
var (
	agentPageScanEvery = 2 * time.Second
	agentPageTail      = 15 * time.Second
)

const (
	// agentPageScanTimeout bounds one Listen+Holders round.
	agentPageScanTimeout = 5 * time.Second
	// agentPageBaselineTimeout bounds the baseline read at watch start.
	agentPageBaselineTimeout = 3 * time.Second
	// agentPageProbeTimeout bounds one GET probe.
	agentPageProbeTimeout = 2 * time.Second
	// agentPageProbeBody caps how much of a probe answer is read.
	agentPageProbeBody = 256 << 10
	// agentPageUnprintedScans is how many scans an unprinted port must
	// survive before it may open — and only while no printed URL proved
	// usable. Six scans (~12 s) keeps the root from winning the
	// once-per-port race before a long call's printed URL arrives.
	agentPageUnprintedScans = 6
	// agentPageProbeTries is how many probe-and-open attempts a candidate
	// gets while it keeps listening before the watch gives up on it.
	agentPageProbeTries = 4
	// agentPageCandidates caps the distinct (URL, source) candidates one
	// provenance class keeps per port — ordinary prints and MCP prints
	// each get their own budget of agentPageCandidates, so an ordinary
	// flood can never crowd out an MCP server's own URLs. The retry map
	// stays within twice that many entries: the unprinted root's entry
	// is retired the moment printed candidates exist.
	agentPageCandidates = 32
	// agentPageNote is the reminder body the agent reads; <url> is the
	// page NusaShell opened.
	agentPageNote = "NusaShell opened %s in this thread's browser tab. To look at or test that page, continue in that tab."
	// agentPageFileCandidates caps the files one turn may report — a
	// runaway writer cannot grow the end-of-turn scan without bound.
	agentPageFileCandidates = 64
)

// AgentPageDeps wires the watcher at composition: the host's port table,
// the ports this process itself listens on (never opened), and whether
// the feature is on — browser.showAgentPages, read live on each watch so
// a Settings change applies without a restart.
type AgentPageDeps struct {
	Ports    dservice.PortListeners
	OwnPorts []int
	Enabled  func() bool
}

// UseAgentPages wires the page watcher; a nil ports table or a missing
// switch leaves it off — Watch then answers nil and turns behave as
// before. The switch itself is read on each watch, so flipping
// browser.showAgentPages applies without a restart.
func (a *App) UseAgentPages(deps AgentPageDeps) {
	if deps.Ports == nil || deps.Enabled == nil {
		return
	}
	a.pageDeps = &deps
}

// agentRunWindow is one agent turn's span, for the "another thread of the
// same agent ran since baseline" rule.
type agentRunWindow struct {
	convID string
	start  time.Time
	end    time.Time // zero while the turn runs
}

// agentOpenedPage is the foreground page NusaShell opened for a thread:
// which tab and which address, so Status can mark it for the client.
type agentOpenedPage struct {
	tabID string
	url   string
}

// agentPageNoteEarned is one note the watch earned: the port it opened
// on, so a later drain can drop it when the server is already gone. A
// file note carries no port — the file's own existence was the check.
type agentPageNoteEarned struct {
	port int
	file bool
	body string
}

// agentPagePrint is the URL a turn printed for a port and who printed
// it: "" for an ordinary tool result, the server name for an MCP
// server's — the provenance the mcp: marker rule reads.
type agentPagePrint struct {
	url string
	src string
}

// WatchAgentPages starts the turn's page watch and returns nil when the
// feature is off. It answers at once: the baseline — the ports already
// listening — is read on the watch's own goroutine, so a slow port table
// (netstat on Windows and macOS) never stalls the turn.
func (a *App) WatchAgentPages(ctx context.Context, convID, agentID string) dservice.AgentPageWatch {
	d := a.pageDeps
	if d == nil || !d.Enabled() {
		return nil
	}
	own := map[int]bool{}
	for _, p := range d.OwnPorts {
		own[p] = true
	}
	workCtx, workCancel := context.WithCancel(context.Background())
	w := &agentPageWatch{
		app: a, deps: *d, convID: convID, agentID: agentID,
		baseline: map[int]bool{}, ownPorts: own, started: a.now(), ownPID: os.Getpid(),
		printed: map[int][]agentPagePrint{}, inner: map[int]bool{},
		seen: map[dservice.ListeningPort]int{}, tries: map[int]map[agentPagePrint]int{}, dead: map[dservice.ListeningPort]bool{},
		baselineReady: make(chan struct{}),
		stop:          make(chan struct{}), done: make(chan struct{}),
		retireCh: make(chan struct{}),
		workCtx:  workCtx, workCancel: workCancel,
	}
	// Register before the watch runs: a previous watch of this
	// conversation — still tailing, scanning, or finishing its
	// post-done work — is signaled to retire before the new one takes
	// its place. Other conversations keep their own.
	a.pageMu.Lock()
	if a.pageWatches == nil {
		a.pageWatches = map[string]*agentPageWatch{}
	}
	if old := a.pageWatches[convID]; old != nil {
		old.retire()
	}
	a.pageWatches[convID] = w
	a.pageMu.Unlock()
	go w.run()
	return w
}

// retire ends the watch early: the run loop returns at its next pass,
// workCtx cancels so a pending scan, probe, or tab operation hears it,
// and the watch's post-done work (file judgment, late reminders) is
// skipped. Neither waits on nor reverses an operation already completed.
func (w *agentPageWatch) retire() {
	w.retireOnce.Do(func() {
		close(w.retireCh)
		w.workCancel()
	})
}

// retired reports whether a newer generation superseded this watch.
func (w *agentPageWatch) retired() bool {
	select {
	case <-w.retireCh:
		return true
	default:
		return false
	}
}

// BeginAgentPageTurn signals the conversation's registered page watcher
// to retire, if any. The signal closes before this call returns, so the
// caller knows the old watch has been told; what the watch does with it
// — stop at its next scan pass, skip its turn-end work — happens on its
// own goroutine, and a scan or open already in flight is not interrupted.
// It runs whether or not the feature is on: a switched-off install has
// no watchers to retire anyway.
func (a *App) BeginAgentPageTurn(convID string) {
	a.pageMu.Lock()
	if w := a.pageWatches[convID]; w != nil {
		w.retire()
		delete(a.pageWatches, convID)
	}
	a.pageMu.Unlock()
}

// unregisterAgentPageWatch drops the watch's registration — called when
// its Finish goroutine ends, so the entry lives through the post-done
// work and a new turn arriving in that window can still signal it. Only
// while the map still points at it: a watch a newer turn already
// replaced cannot unregister its successor.
func (a *App) unregisterAgentPageWatch(convID string, w *agentPageWatch) {
	a.pageMu.Lock()
	if a.pageWatches[convID] == w {
		delete(a.pageWatches, convID)
	}
	a.pageMu.Unlock()
}

// NoteAgentRun marks an agent turn's start for the agent-held-port rule
// and returns the function that ends it. Provider rooms never call it —
// they hold no agent marker to judge against.
func (a *App) NoteAgentRun(agentID, convID string) func() {
	if agentID == "" {
		return func() {}
	}
	win := &agentRunWindow{convID: convID, start: a.now()}
	a.pageMu.Lock()
	if a.agentRuns == nil {
		a.agentRuns = map[string][]*agentRunWindow{}
	}
	a.agentRuns[agentID] = append(a.agentRuns[agentID], win)
	a.pageMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			a.pageMu.Lock()
			win.end = a.now()
			a.pageMu.Unlock()
		})
	}
}

// agentRanSince reports whether another thread of agentID ran at any
// point after since — the window that makes an agent-held port need the
// turn's own print.
func (a *App) agentRanSince(agentID, convID string, since time.Time) bool {
	a.pageMu.Lock()
	defer a.pageMu.Unlock()
	for _, win := range a.agentRuns[agentID] {
		if win.convID == convID {
			continue
		}
		end := win.end
		if end.IsZero() {
			end = a.now()
		}
		if end.After(since) {
			return true
		}
	}
	return false
}

// agentPageDone reports whether the (thread, port) pair was already
// opened or recorded — once per pair, in memory.
func (a *App) agentPageDone(convID string, port int) bool {
	a.pageMu.Lock()
	defer a.pageMu.Unlock()
	return a.openedPages[convID][port]
}

// markAgentPageDone records the (thread, port) pair as handled.
func (a *App) markAgentPageDone(convID string, port int) {
	a.pageMu.Lock()
	defer a.pageMu.Unlock()
	if a.openedPages == nil {
		a.openedPages = map[string]map[int]bool{}
	}
	if a.openedPages[convID] == nil {
		a.openedPages[convID] = map[int]bool{}
	}
	a.openedPages[convID][port] = true
}

// agentFileDone reports whether the (thread, file) pair was already
// opened or recorded — once per pair, in memory.
func (a *App) agentFileDone(convID, abs string) bool {
	a.pageMu.Lock()
	defer a.pageMu.Unlock()
	return a.openedFiles[convID][abs]
}

// markAgentFileDone records the (thread, file) pair as handled.
func (a *App) markAgentFileDone(convID, abs string) {
	a.pageMu.Lock()
	defer a.pageMu.Unlock()
	if a.openedFiles == nil {
		a.openedFiles = map[string]map[string]bool{}
	}
	if a.openedFiles[convID] == nil {
		a.openedFiles[convID] = map[string]bool{}
	}
	a.openedFiles[convID][abs] = true
}

// ForgetAgentPages drops the thread's automatic-open dedup — the
// once-per-(thread, port) and once-per-(thread, file) marks — when the
// room itself is deleted. Close keeps them: closing the last tab must
// not let a later watch reopen what the owner dismissed.
func (a *App) ForgetAgentPages(convID string) {
	a.pageMu.Lock()
	delete(a.openedPages, convID)
	delete(a.openedFiles, convID)
	a.pageMu.Unlock()
}

// markAgentOpened records the foreground page NusaShell opened for the
// thread, for Status's AgentOpened mark.
func (a *App) markAgentOpened(convID, tabID, rawurl string) {
	if tabID == "" {
		return
	}
	a.pageMu.Lock()
	defer a.pageMu.Unlock()
	if a.agentOpened == nil {
		a.agentOpened = map[string]agentOpenedPage{}
	}
	a.agentOpened[convID] = agentOpenedPage{tabID: tabID, url: rawurl}
}

// agentOpenedForeground reports whether the state's active tab is still
// the page NusaShell opened in the foreground: same tab, same address —
// an owner navigation or tab switch clears the mark by itself.
func (a *App) agentOpenedForeground(convID string, st dservice.BrowserState) bool {
	a.pageMu.Lock()
	op := a.agentOpened[convID]
	a.pageMu.Unlock()
	if op.tabID == "" {
		return false
	}
	for _, t := range st.Tabs {
		if !t.Active {
			continue
		}
		return t.ID == op.tabID && agentPageSameURL(t.URL, op.url)
	}
	return false
}

// agentPageWatch is one turn's watch: it implements dservice.AgentPageWatch.
type agentPageWatch struct {
	app     *App
	deps    AgentPageDeps
	convID  string
	agentID string

	// baseline is the port set listening when the watch started; ownPorts
	// are this process's own listeners — neither may open. portsOff
	// disables port scanning for the watch when the baseline read
	// fails: with no baseline every listener would look new.
	baseline map[int]bool
	ownPorts map[int]bool
	started  time.Time
	ownPID   int
	portsOff bool

	mu        sync.Mutex
	printed   map[int][]agentPagePrint        // port → distinct (URL, source) candidates in arrival order
	inner     map[int]bool                    // ports named inside another URL — never probed
	seen      map[dservice.ListeningPort]int  // unprinted sightings per listener tuple, reset when it drops
	tries     map[int]map[agentPagePrint]int  // probe-and-open attempts per candidate — a new pair gets its own budget
	dead      map[dservice.ListeningPort]bool // a debugger answered — that listener tuple is never a page
	usable    bool                            // a printed URL probed successfully
	notes     []agentPageNoteEarned
	opened    bool // this watch already opened any server page — a file open yields to it, later pages stay background
	files     []string
	filesDone bool // the end-of-turn file judgment already ran
	began     bool // a tool call began — scans may run

	baselineReady chan struct{} // closed once the baseline read lands
	stop          chan struct{}
	stopOnce      sync.Once
	done          chan struct{}

	// retireCh is the newer generation's signal: a watch a later turn (or
	// watch) superseded stops scanning at its next pass and, once it
	// regains control, skips the file judgment and late notes — an
	// operation already in flight still finishes. It is independent of
	// Finish's bounded tail — a retired watch does not wait it out.
	// Closing it also cancels workCtx, so a pending scan, probe, or tab
	// operation hears the retirement through its context; a browser or
	// Desktop call that already completed is not reversed.
	retireCh   chan struct{}
	retireOnce sync.Once

	// workCtx is the watch's own cancellable work context — never the
	// caller's turn context, which ends before the tail should. Every
	// scan, probe, and watcher-initiated tab or document operation
	// derives its timeout from it, so retirement cancels what is still
	// pending.
	workCtx    context.Context
	workCancel context.CancelFunc
}

// Started marks that a tool call began: a long call can print nothing —
// a dev server's ">/dev/null &" — so scanning begins here, not at the
// first result. It waits, bounded, for the baseline read so the first
// scan never judges ports against an empty table.
func (w *agentPageWatch) Started() {
	select {
	case <-w.baselineReady:
	case <-time.After(agentPageBaselineTimeout + agentPageScanTimeout):
	}
	w.mu.Lock()
	w.began = true
	w.mu.Unlock()
}

// Report feeds one tool result's text: the printed URLs and the ports
// named inside other URLs.
func (w *agentPageWatch) Report(text string) {
	if text == "" {
		return
	}
	pages, inner := dservice.ExtractAgentPages(text)
	w.mu.Lock()
	w.began = true
	for _, p := range pages {
		w.addPrinted(p.Port, agentPagePrint{url: p.URL})
	}
	for _, p := range inner {
		w.inner[p] = true
	}
	w.mu.Unlock()
}

// addPrinted records one (URL, source) candidate for the port, deduped
// against the pairs already held — a re-report never refreshes anything.
// Each provenance class — ordinary prints, and MCP prints carrying any
// nonempty source — keeps its own agentPageCandidates budget, so a port
// holds at most twice that many distinct pairs for the watch's whole
// life: past a class's cap a new distinct pair of that class is
// rejected outright, accepted candidates are never evicted, and a
// rejected pair earns no retry state because it is never probed. The
// first printed pair also retires the unprinted root's retry entry: a
// printed port probes only its candidates, so the entry could never be
// read again.
// Caller holds w.mu.
func (w *agentPageWatch) addPrinted(port int, pair agentPagePrint) {
	list := w.printed[port]
	if slices.Contains(list, pair) {
		return
	}
	mcp := pair.src != ""
	n := 0
	for _, c := range list {
		if (c.src != "") == mcp {
			n++
		}
	}
	if n >= agentPageCandidates {
		return
	}
	if len(list) == 0 {
		delete(w.tries[port], agentPagePrint{})
	}
	w.printed[port] = append(list, pair)
}

// ReportMCP feeds one external MCP server's tool result: its prints carry
// the server's name, so a port that server's own marker holds may open —
// even one already listening at baseline, like the server's own web UI.
// The name stays bound to the exact URL it printed: an ordinary report
// never acquires it, and the MCP pair keeps its own place in line.
func (w *agentPageWatch) ReportMCP(server, text string) {
	if text == "" || server == "" {
		return
	}
	pages, inner := dservice.ExtractAgentPages(text)
	w.mu.Lock()
	w.began = true
	for _, p := range pages {
		w.addPrinted(p.Port, agentPagePrint{url: p.URL, src: server})
	}
	for _, p := range inner {
		w.inner[p] = true
	}
	w.mu.Unlock()
}

// ReportFile records one local file the turn produced or linked; the
// end-of-turn judgment resolves and qualifies it then.
func (w *agentPageWatch) ReportFile(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	w.mu.Lock()
	if len(w.files) < agentPageFileCandidates {
		w.files = append(w.files, path)
	}
	w.mu.Unlock()
}

// liveNotes drops the notes whose port no longer listens — a server
// that died with its call is never announced. A port table that cannot
// be read keeps every note: unverifiable is not dead.
func (w *agentPageWatch) liveNotes(notes []agentPageNoteEarned) []string {
	if len(notes) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(w.workCtx, agentPageScanTimeout)
	defer cancel()
	listeners, err := w.deps.Ports.Listen(ctx)
	if err != nil {
		out := make([]string, 0, len(notes))
		for _, n := range notes {
			out = append(out, n.body)
		}
		return out
	}
	live := map[int]bool{}
	for _, l := range listeners {
		live[l.Port] = true
	}
	var out []string
	for _, n := range notes {
		if n.file || live[n.port] {
			out = append(out, n.body)
		}
	}
	return out
}

// TakeNotes drains the reminder bodies earned so far, dropping any whose
// page already stopped listening.
func (w *agentPageWatch) TakeNotes() []string {
	w.mu.Lock()
	notes := w.notes
	w.notes = nil
	w.mu.Unlock()
	return w.liveNotes(notes)
}

// Finish ends the watch after the bounded tail; the file judgment and
// the notes still undrained when it closes run once the tail is done —
// a server page the tail opens still wins over a file — and go to onLate.
func (w *agentPageWatch) Finish(onLate func(body string)) {
	w.stopOnce.Do(func() { close(w.stop) })
	go func() {
		// The registration outlives the run loop: it clears only when
		// this post-done work ends, so a turn beginning in between can
		// still signal the watch. A retired watch skips the work — the
		// newer generation owns the file judgment and the late notes —
		// and still unregisters on the way out. workCancel is released
		// here too: pending operations derived from it are done either
		// way, and nothing the watch started should outlive it.
		defer w.workCancel()
		defer w.app.unregisterAgentPageWatch(w.convID, w)
		<-w.done
		if w.retired() {
			return
		}
		w.evalFiles()
		w.mu.Lock()
		late := w.notes
		w.notes = nil
		w.mu.Unlock()
		for _, n := range w.liveNotes(late) {
			if w.retired() {
				return
			}
			onLate(n)
		}
	}()
}

// evalFiles is the turn-end file judgment: the files the turn's tools
// wrote, media saved, or the reply linked, kept to the ones inside the
// room's folders that exist, have a visual viewer, and were modified
// after the turn began. Exactly one distinct file opens — through the
// same tab rules a server page gets — unless this turn already opened a
// server page; two or more open none.
func (w *agentPageWatch) evalFiles() {
	w.mu.Lock()
	if w.filesDone {
		w.mu.Unlock()
		return
	}
	w.filesDone = true
	opened := w.opened
	cands := slices.Clone(w.files)
	w.mu.Unlock()
	if opened || len(cands) == 0 {
		return
	}
	d := w.app.docs()
	if d == nil || d.files == nil {
		return
	}
	ctx, cancel := context.WithTimeout(w.workCtx, agentPageScanTimeout)
	defer cancel()
	var found []string
	seen := map[string]bool{}
	for _, raw := range cands {
		rc, info, abs, err := d.files.Open(ctx, w.convID, raw)
		if err != nil {
			continue
		}
		head := make([]byte, 512)
		n, _ := io.ReadFull(rc, head)
		_ = rc.Close()
		if seen[abs] {
			continue
		}
		seen[abs] = true
		if !dservice.ViewerFor(info.Name(), head[:n]).Visual() || !info.ModTime().After(w.started) {
			continue
		}
		found = append(found, abs)
		if len(found) > 1 {
			break
		}
	}
	if len(found) != 1 {
		return
	}
	// Retirement may have landed while the candidates were being read:
	// a superseded watch opens nothing.
	if w.retired() {
		return
	}
	w.openAgentFile(ctx, found[0])
}

// openAgentFile opens the one qualifying file in the thread's tab under
// the same foreground/background and once-per-(thread, file) rules a
// server page gets, and earns the same reminder note.
func (w *agentPageWatch) openAgentFile(ctx context.Context, abs string) {
	if w.app.agentFileDone(w.convID, abs) {
		return
	}
	a := w.app
	c, u, reused, err := a.resolveDocument(ctx, w.convID, abs)
	if err != nil {
		return
	}
	tabs, err := a.documentTabs(ctx, w.convID)
	if err != nil {
		return
	}
	c, u, held, err := a.documentTarget(ctx, w.convID, c, u, reused, tabs)
	if err != nil || held != nil {
		if held != nil {
			a.markAgentFileDone(w.convID, abs)
		}
		return
	}
	activate := w.activate(ctx)
	tabID, ok := w.openTab(ctx, u, activate)
	if !ok {
		return
	}
	// Same rule as open: a tab the retired watch published is not its
	// to mark or announce.
	if w.retired() {
		return
	}
	a.markAgentFileDone(w.convID, abs)
	if _, native := a.nativeLive(); native {
		a.recordNativeDocumentTab(c, tabID)
	} else {
		a.recordDocumentTabs(c, w.convID)
	}
	if activate {
		a.markAgentOpened(w.convID, tabID, a.PresentPage(dservice.BrowserPage{URL: u}).URL)
	}
	w.mu.Lock()
	w.notes = append(w.notes, agentPageNoteEarned{file: true, body: fmt.Sprintf(agentPageNote, abs)})
	w.mu.Unlock()
}

// run reads the baseline, then scans every agentPageScanEvery until
// Finish arms the tail; the tail keeps scanning for agentPageTail so a
// server that starts listening after its call returned is still caught.
// The stop channel stays closed once Finish lands, so its case is
// disabled after the first receive — left selectable it would win
// every pass and spin the loop for the whole tail.
func (w *agentPageWatch) run() {
	defer close(w.done)
	w.readBaseline()
	close(w.baselineReady)
	tick := time.NewTicker(agentPageScanEvery)
	defer tick.Stop()
	stopC := w.stop
	var tailC <-chan time.Time
	for {
		select {
		case <-tick.C:
			w.scan()
		case <-w.retireCh:
			return
		case <-stopC:
			stopC = nil
			t := time.NewTimer(agentPageTail)
			defer t.Stop()
			tailC = t.C
		case <-tailC:
			return
		}
	}
}

// readBaseline fills the port set the watch started with — every port
// already listening is someone else's server, never this turn's. A
// failed read disables port scanning for the watch: without a baseline
// every listener would pass for the turn's own, and a preexisting
// server could open. File candidates never needed the port table.
func (w *agentPageWatch) readBaseline() {
	ctx, cancel := context.WithTimeout(w.workCtx, agentPageBaselineTimeout)
	defer cancel()
	listeners, err := w.deps.Ports.Listen(ctx)
	if err != nil {
		w.portsOff = true
		return
	}
	for _, l := range listeners {
		w.baseline[l.Port] = true
	}
}

// scan reads the port table once and considers every port new since the
// baseline.
func (w *agentPageWatch) scan() {
	// A retired watch does no more work: the select may have picked a
	// tick that was already due when the retirement landed.
	if w.retired() {
		return
	}
	select {
	case <-w.baselineReady:
	default:
		return
	}
	if w.portsOff {
		return
	}
	w.mu.Lock()
	began := w.began
	w.mu.Unlock()
	if !began {
		return
	}
	ctx, cancel := context.WithTimeout(w.workCtx, agentPageScanTimeout)
	defer cancel()
	listeners, err := w.deps.Ports.Listen(ctx)
	if err != nil {
		return
	}
	present := map[dservice.ListeningPort]bool{}
	var fresh, mcpBaseline []dservice.ListeningPort
	for _, l := range listeners {
		present[l] = true
		if w.ownPorts[l.Port] {
			continue
		}
		if w.baseline[l.Port] {
			// A baseline port stays a candidate only when an MCP server's
			// own result printed it — its web UI may listen from start.
			// The domain rule still decides; anything else baseline stays
			// closed.
			w.mu.Lock()
			hasMCP := false
			for _, c := range w.printed[l.Port] {
				if c.src != "" {
					hasMCP = true
					break
				}
			}
			w.mu.Unlock()
			if hasMCP {
				mcpBaseline = append(mcpBaseline, l)
			}
			continue
		}
		fresh = append(fresh, l)
	}
	// An unprinted listener's sightings count consecutive scans, keyed
	// by its full (addr, port, socket) tuple — two addresses sharing a
	// port count separately, an identical tuple counts once per scan,
	// and one that stops listening or is replaced starts over.
	seenTuple := map[dservice.ListeningPort]bool{}
	candidates := slices.DeleteFunc(append(fresh, mcpBaseline...), func(l dservice.ListeningPort) bool {
		if seenTuple[l] {
			return true
		}
		seenTuple[l] = true
		return false
	})
	w.mu.Lock()
	for p := range w.seen {
		if !present[p] {
			delete(w.seen, p)
		}
	}
	// A debugger mark dies with its listener tuple: once the socket
	// disappears from a successful snapshot the mark is dropped, so a
	// later listener — even the same address and port under a new
	// socket — may be probed anew.
	for l := range w.dead {
		if !present[l] {
			delete(w.dead, l)
		}
	}
	w.mu.Unlock()
	if len(candidates) == 0 {
		return
	}
	// Holders is the expensive half — a /proc walk on Linux — so it is
	// asked once per scan for the candidates' sockets, and never for a
	// port already settled (inner, dead, or opened/recorded by an
	// earlier watch of this thread). A listener with no socket identity
	// is never asked: it keeps the unreadable-holder fallback.
	var ask []dservice.ListeningPort
	w.mu.Lock()
	for _, l := range candidates {
		if l.SocketID == 0 || w.inner[l.Port] || w.dead[l] {
			continue
		}
		ask = append(ask, l)
	}
	w.mu.Unlock()
	// A port another watch of this thread already opened or recorded is
	// settled — it never earns another holder lookup.
	ask = slices.DeleteFunc(ask, func(l dservice.ListeningPort) bool { return w.app.agentPageDone(w.convID, l.Port) })
	var holders map[uint64][]dservice.PortHolder
	if len(ask) > 0 {
		if h, err := w.deps.Ports.Holders(ctx, ask); err == nil {
			holders = h
		}
	}
	for _, l := range candidates {
		// First readable holder wins, else the first holder in the
		// adapter's stable order — the multi-holder policy is separate.
		var h dservice.PortHolder
		if hs := holders[l.SocketID]; len(hs) > 0 {
			h = hs[0]
			for _, cand := range hs {
				if cand.Readable {
					h = cand
					break
				}
			}
		}
		w.consider(l, h)
	}
}

// consider judges one new listener: the domain rule first, the probe
// second, the open last. A printed port picks one candidate per scan:
// the candidate with the fewest spent attempts goes first — every
// eligible candidate earns an attempt before any earns a second — and
// at equal attempts a URL naming more than the bare root (a path, a
// query, a fragment) outranks it, ties keeping arrival order. So a
// failing root cannot starve the keyed URL printed after it, yet a
// keyed URL that already failed yields the next scan to a root still
// on its first try. A candidate the rule refuses is skipped without
// spending its budget: provenance is the pair's, not the port's.
func (w *agentPageWatch) consider(l dservice.ListeningPort, h dservice.PortHolder) {
	w.mu.Lock()
	cands := slices.Clone(w.printed[l.Port])
	spent := make(map[agentPagePrint]int, len(w.tries[l.Port]))
	maps.Copy(spent, w.tries[l.Port])
	isInner := w.inner[l.Port]
	dead := w.dead[l]
	usable := w.usable
	w.mu.Unlock()
	if isInner || dead {
		return
	}
	agentRan := w.app.agentRanSince(w.agentID, w.convID, w.started)
	may := func(printed bool, source string) bool {
		return dservice.AgentPagePort{
			Addr: l.Addr, Port: l.Port, PID: h.PID, Marker: h.Marker, Readable: h.Readable,
			ConvID: w.convID, AgentID: w.agentID, Printed: printed, Source: source,
			Baseline: w.baseline[l.Port],
			AgentRan: agentRan, Inner: isInner, OwnPID: w.ownPID,
		}.MayShow()
	}
	var pair agentPagePrint
	printed := false
	if len(cands) > 0 {
		bestAtt, bestRank := agentPageProbeTries, 2
		for _, c := range cands {
			if w.baseline[l.Port] && c.src == "" {
				continue
			}
			att := spent[c]
			if att >= agentPageProbeTries || !may(true, c.src) || !agentPageAddrMatch(c.url, l.Addr) {
				continue
			}
			rank := 1
			if !agentPageBareRoot(c.url) {
				rank = 0
			}
			if att < bestAtt || (att == bestAtt && rank < bestRank) {
				pair, printed, bestAtt, bestRank = c, true, att, rank
			}
		}
		if !printed {
			return
		}
	} else {
		if spent[agentPagePrint{}] >= agentPageProbeTries {
			return
		}
		w.mu.Lock()
		w.seen[l]++
		n := w.seen[l]
		w.mu.Unlock()
		if usable || n < agentPageUnprintedScans {
			return
		}
		if !may(false, "") {
			return
		}
	}
	if w.app.agentPageDone(w.convID, l.Port) {
		return
	}
	ctx, cancel := context.WithTimeout(w.workCtx, agentPageScanTimeout)
	target, landed, ok := w.probe(ctx, l, pair.url, printed)
	cancel()
	// A watch retired while its probe was in flight opens nothing and
	// spends no retry budget: the newer generation owns the candidate.
	// This is a best-effort check, not an atomic commit — a retirement
	// landing after it still races the open itself.
	if w.retired() {
		return
	}
	if !ok || !w.open(target, landed) {
		w.mu.Lock()
		// An unprinted-root probe that fails after printed candidates
		// arrived must not write its entry: the candidates already
		// filled the retry budget, and this would be a 65th the caps
		// never admitted. Printed candidates always carry a URL, so
		// only the zero pair is checked.
		if pair != (agentPagePrint{}) || len(w.printed[l.Port]) == 0 {
			if w.tries[l.Port] == nil {
				w.tries[l.Port] = map[agentPagePrint]int{}
			}
			w.tries[l.Port][pair]++
		}
		w.mu.Unlock()
		return
	}
	if printed {
		w.mu.Lock()
		w.usable = true
		w.mu.Unlock()
	}
}

// probe GETs the candidate: no proxy, a 2 s budget, redirects followed
// only to the same loopback port, a 2xx status and an HTML content type
// required. A debugger port — /json/version answering
// webSocketDebuggerUrl — is marked dead and never opened. It answers
// the target it probed — the browser re-walks any redirect itself, so a
// key-for-cookie hop still happens where cookies live — plus the URL
// the probe's own redirect chain landed on, which is what a foreground
// open may be marked with.
func (w *agentPageWatch) probe(ctx context.Context, l dservice.ListeningPort, printed string, isPrinted bool) (string, string, bool) {
	addrs := agentPageProbeAddrs(l.Addr)
	if len(addrs) == 0 {
		return "", "", false
	}
	client := agentPageHTTPClient()
	for _, addr := range addrs {
		base := "http://" + addr + ":" + strconv.Itoa(l.Port)
		if w.agentPageDebugger(ctx, client, base) {
			w.mu.Lock()
			w.dead[l] = true
			w.mu.Unlock()
			return "", "", false
		}
		target := base + "/"
		if isPrinted {
			target = printed
		}
		if ok, landed := agentPageGet(ctx, client, target); ok {
			return target, landed, true
		}
	}
	return "", "", false
}

// agentPageDebugger reports whether the listener answers /json/version
// with a webSocketDebuggerUrl — a DevTools-protocol endpoint (Chrome or
// the Node inspector), never a page to open.
func (w *agentPageWatch) agentPageDebugger(ctx context.Context, client *http.Client, base string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/json/version", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, agentPageProbeBody))
	return strings.Contains(string(body), "webSocketDebuggerUrl")
}

// agentPageGet GETs target and reports whether the answer is a page: a
// 2xx status with an HTML content type. Redirects are followed only back
// onto the same loopback port; anything else — including the 3xx an
// off-port redirect leaves behind — is not a page. On success it also
// answers the final request URL the redirect chain landed on; a failed
// GET answers no usable URL.
func agentPageGet(ctx context.Context, client *http.Client, target string) (bool, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return false, ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	html := strings.EqualFold(strings.TrimSpace(ct), "text/html")
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, agentPageProbeBody))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !html {
		return false, ""
	}
	final := ""
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	return true, final
}

// agentPageHTTPClient is the probe's client: no proxy, redirects only to
// the same loopback port, bounded hops.
func agentPageHTTPClient() *http.Client {
	return &http.Client{
		Timeout: agentPageProbeTimeout,
		Transport: &http.Transport{
			Proxy: nil,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			first := via[0].URL
			if !agentPageLoopbackURL(req.URL) || agentPageEffectivePort(req.URL) != agentPageEffectivePort(first) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

// agentPageProbeAddrs maps a bound address to the loopback literals a
// probe may dial: the unspecified address becomes its loopback form.
func agentPageProbeAddrs(addr string) []string {
	addr = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(addr)), "[")
	addr = strings.TrimSuffix(addr, "]")
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return nil
	}
	if ip.IsUnspecified() {
		if ip.Is4() {
			return []string{"127.0.0.1"}
		}
		return []string{"[::1]", "127.0.0.1"}
	}
	if ip.Is4() {
		return []string{ip.String()}
	}
	return []string{"[" + ip.String() + "]"}
}

// agentPageLoopbackURL reports whether u names a loopback or unspecified
// host — the only places a redirect may land.
func agentPageLoopbackURL(u *url.URL) bool {
	h := strings.ToLower(u.Hostname())
	if h == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// agentPageEffectivePort answers u's port with the scheme default filled.
func agentPageEffectivePort(u *url.URL) int {
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err == nil {
			return n
		}
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

// open shows the probed page in the thread's tab: an existing tab on the
// port is recorded and nothing opens; otherwise a new or blank tab loads
// it — always the probed target, never the redirect's landing — foreground
// unless the rules say background. A foreground open is marked with the
// URL the probe's own redirect chain landed on: the browser re-walks the
// same redirects, so the active tab's address is what the mark compares.
// It answers whether the port is settled — opened, or already shown — so
// a failed open counts against the probe tries instead of retrying every
// scan. The note is earned only when a page really opened.
func (w *agentPageWatch) open(nav, landed string) bool {
	u, err := url.Parse(nav)
	if err != nil || u.Host == "" {
		return false
	}
	port := agentPageEffectivePort(u)
	if port <= 0 {
		return false
	}
	// A tab already on the port — loopback names equal — is recorded and
	// nothing opens.
	if w.tabOnPort(port) {
		w.app.markAgentPageDone(w.convID, port)
		return true
	}
	ctx, cancel := context.WithTimeout(w.workCtx, agentPageScanTimeout)
	defer cancel()
	activate := w.activate(ctx)
	tabID, ok := w.openTab(ctx, nav, activate)
	if !ok {
		return false
	}
	// The open may have published despite a retirement that landed
	// inside it — cancellation cannot revoke that — but a retired watch
	// marks, tracks, and earns nothing.
	if w.retired() {
		return false
	}
	w.app.markAgentPageDone(w.convID, port)
	w.app.trackAgentPage(w.convID, tabID, port)
	w.mu.Lock()
	w.opened = true
	w.mu.Unlock()
	if activate && landed != "" {
		w.app.markAgentOpened(w.convID, tabID, landed)
	}
	w.mu.Lock()
	w.notes = append(w.notes, agentPageNoteEarned{port: port, body: fmt.Sprintf(agentPageNote, nav)})
	w.mu.Unlock()
	return true
}

// activate decides foreground vs background. Only the watch's first
// page may come forward: once it has opened one — foreground or
// background — every later open stays behind. The owner driving the
// tab, a chromedp session whose current page sits on a dirty document,
// or — on the desktop's native tabs, where driving is unknown — the
// thread already holding a page all mean background too.
func (w *agentPageWatch) activate(ctx context.Context) bool {
	w.mu.Lock()
	opened := w.opened
	w.mu.Unlock()
	if opened {
		return false
	}
	if nb, ok := w.app.nativeLive(); ok {
		tabs, _, err := w.app.nativeTabs(ctx, w.convID, nb)
		if err != nil {
			return false
		}
		for _, t := range tabs {
			if !agentPageBlankURL(t.Page.URL) {
				return false
			}
		}
		return true
	}
	if s, ok := w.app.browser.Session(w.convID); ok {
		if s.State().Lease.Controller != "" || w.app.pageDirtyDoc(s.Page()) {
			return false
		}
	}
	return true
}

// openTab opens final in a new or the thread's blank tab and answers the
// tab's id.
func (w *agentPageWatch) openTab(ctx context.Context, final string, activate bool) (string, bool) {
	if nb, ok := w.app.nativeLive(); ok {
		return w.openNativeTab(ctx, final, activate, nb)
	}
	return w.openChromeTab(ctx, final, activate)
}

// openChromeTab reuses the thread's blank tab when it may be navigated —
// a blank tab the owner is looking at is navigated only when the open is
// a foreground one — else adds a tab.
func (w *agentPageWatch) openChromeTab(ctx context.Context, final string, activate bool) (string, bool) {
	tabs := w.app.browser.Tabs(w.convID)
	before := map[string]bool{}
	var blankID string
	blankActive := false
	for _, t := range tabs {
		before[t.ID] = true
		if blankID == "" && agentPageBlankURL(t.URL) {
			blankID, blankActive = t.ID, t.Active
		}
	}
	load := dservice.BrowserLoad{URL: final}
	if blankID != "" && !(blankActive && !activate) {
		if activate && !blankActive {
			if _, err := w.app.browser.SelectTab(w.convID, blankID); err != nil {
				blankID = ""
			}
		}
		if blankID != "" {
			err := w.app.browser.NavigateTab(ctx, w.convID, blankID, load)
			if err == nil {
				return blankID, true
			}
			// A cancelled navigate must not fall through to AddTab: the
			// watch is done, and a second operation could publish a tab
			// nobody owns.
			if ctx.Err() != nil {
				return "", false
			}
		}
	}
	_, _ = w.app.browser.AddTab(ctx, w.convID, load, activate)
	// With the work context cancelled the call's outcome is unknown —
	// it may have published anyway — so no tab is inferred from the
	// before/after diff: a new entry could be another actor's.
	if ctx.Err() != nil || w.retired() {
		return "", false
	}
	// The tab may exist even when the navigate failed — look for it
	// before deciding nothing opened, so a retry cannot duplicate it.
	after := w.app.browser.Tabs(w.convID)
	for _, a := range slices.Backward(after) {
		if !before[a.ID] {
			return a.ID, true
		}
	}
	return "", false
}

// openNativeTab is the Desktop-native open: the same blank-tab reuse and
// new-tab rules through the bridge, selecting the tab only when the open
// is a foreground one.
func (w *agentPageWatch) openNativeTab(ctx context.Context, final string, activate bool, nb dservice.NativeBrowser) (string, bool) {
	tabs, cur, err := w.app.nativeTabs(ctx, w.convID, nb)
	if err != nil {
		return "", false
	}
	load := dservice.BrowserLoad{URL: final}
	for _, t := range tabs {
		if !agentPageBlankURL(t.Page.URL) {
			continue
		}
		if t.ID == cur.ID && !activate {
			continue
		}
		if activate && t.ID != cur.ID {
			if _, err := nb.Show(ctx, w.convID, t.ID); err == nil {
				w.app.selectNativeTab(w.convID, t)
			}
		}
		page, err := nb.Navigate(ctx, w.convID, t.ID, load)
		if err != nil {
			return "", false
		}
		w.app.noteNativeTab(w.convID, dservice.NativeBrowserTab{ID: t.ID, Page: page})
		return t.ID, true
	}
	w.app.mu.Lock()
	profile := nativeRoomProfile(w.app.nativeRoomLocked(w.convID))
	w.app.mu.Unlock()
	tab, err := nb.Open(ctx, w.convID, profile)
	if err != nil {
		return "", false
	}
	if activate {
		w.app.selectNativeTab(w.convID, tab)
	} else {
		w.app.noteNativeTab(w.convID, tab)
	}
	w.app.nativeApplyProfile(ctx, w.convID, tab.ID, profile, nb)
	if err := w.app.nativeArmTab(ctx, w.convID, tab.ID, nb); err != nil {
		return "", false
	}
	page, err := nb.Navigate(ctx, w.convID, tab.ID, load)
	if err != nil {
		// The tab exists and stays, like nativeOpen's own failure — it
		// counts as opened so no retry duplicates it.
		return tab.ID, true
	}
	w.app.noteNativeTab(w.convID, dservice.NativeBrowserTab{ID: tab.ID, Page: page})
	return tab.ID, true
}

// tabOnPort reports whether a tab of the thread already shows a loopback
// page on the port — the "already on that port" record, which opens
// nothing.
func (w *agentPageWatch) tabOnPort(port int) bool {
	if nb, ok := w.app.nativeLive(); ok {
		ctx, cancel := context.WithTimeout(w.workCtx, agentPageScanTimeout)
		tabs, _, err := w.app.nativeTabs(ctx, w.convID, nb)
		cancel()
		if err != nil {
			return false
		}
		for _, t := range tabs {
			if agentPageURLPort(t.Page.URL) == port {
				return true
			}
		}
		return false
	}
	for _, t := range w.app.browser.Tabs(w.convID) {
		if agentPageURLPort(t.URL) == port {
			return true
		}
	}
	return false
}

// agentPageBlankURL reports whether a tab address is the empty page a
// new tab starts on — never a page to protect from navigation.
func agentPageBlankURL(raw string) bool {
	switch strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), "/") {
	case "", "about:blank", "chrome://newtab", "chrome://newtab/", "edge://newtab", "chrome-search://local-ntp":
		return true
	}
	return false
}

// agentPageURLPort answers the port a tab address names when it is a
// loopback http(s) URL; 0 otherwise.
func agentPageURLPort(raw string) int {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return 0
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return 0
	}
	h := strings.ToLower(u.Hostname())
	if h != "localhost" {
		ip, perr := netip.ParseAddr(strings.Trim(h, "[]"))
		if perr != nil || !(ip.IsLoopback() || ip.IsUnspecified()) {
			return 0
		}
	}
	return agentPageEffectivePort(u)
}

// agentPageAddrMatch reports whether a printed URL's host literal agrees
// with the listener's bound address: when both parse as specific IP
// literals — IPv4-mapped forms unmapped — they must be the same address,
// so a URL printed for another room's listener on a shared port is not
// opened through this one. Anything else — localhost, a hostname, an
// unspecified listener — keeps the port-level rule.
func agentPageAddrMatch(rawurl, addr string) bool {
	u, err := url.Parse(rawurl)
	if err != nil {
		return true
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || ip.IsUnspecified() {
		return true
	}
	lip, err := netip.ParseAddr(strings.Trim(addr, "[]"))
	if err != nil || lip.IsUnspecified() {
		return true
	}
	return ip.Unmap() == lip.Unmap()
}

// agentPageBareRoot reports whether a printed URL names only the
// server's root — no path beyond "/", no query, no fragment. Every
// server answers it, so a candidate carrying more — a keyed path, a
// query, a fragment — is the more likely page and probes first.
func agentPageBareRoot(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

// agentPageSameURL compares two addresses for the AgentOpened mark:
// scheme, host, port, path, and query — the fragment may differ.
func agentPageSameURL(a, b string) bool {
	ua, erra := url.Parse(a)
	ub, errb := url.Parse(b)
	if erra != nil || errb != nil {
		return a == b
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) &&
		strings.EqualFold(ua.Hostname(), ub.Hostname()) &&
		agentPageEffectivePort(ua) == agentPageEffectivePort(ub) &&
		ua.EscapedPath() == ub.EscapedPath() &&
		ua.RawQuery == ub.RawQuery
}
