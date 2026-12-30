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

// UseAgentPages wires the page watcher; a nil ports table or a disabled
// switch leaves it off — Watch then answers nil and turns behave as
// before.
func (a *App) UseAgentPages(deps AgentPageDeps) {
	if deps.Ports == nil || deps.Enabled == nil || !deps.Enabled() {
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
	if d == nil || d.Enabled == nil || !d.Enabled() {
		return nil
	}
	own := map[int]bool{}
	for _, p := range d.OwnPorts {
		own[p] = true
	}
	w := &agentPageWatch{
		app: a, deps: *d, convID: convID, agentID: agentID,
		baseline: map[int]bool{}, ownPorts: own, started: a.now(), ownPID: os.Getpid(),
		printed: map[int]agentPagePrint{}, inner: map[int]bool{}, holders: map[int]dservice.PortHolder{},
		seen: map[int]int{}, probes: map[int]int{}, dead: map[int]bool{},
		baselineReady: make(chan struct{}),
		stop:          make(chan struct{}), done: make(chan struct{}),
	}
	go w.run()
	return w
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
	// are this process's own listeners — neither may open.
	baseline map[int]bool
	ownPorts map[int]bool
	started  time.Time
	ownPID   int

	mu        sync.Mutex
	printed   map[int]agentPagePrint      // port → the URL the turn printed for it and who printed it
	inner     map[int]bool                // ports named inside another URL — never probed
	seen      map[int]int                 // unprinted sightings, reset when the port drops
	probes    map[int]int                 // probe-and-open attempts per port
	dead      map[int]bool                // gave up, or a debugger answered
	holders   map[int]dservice.PortHolder // resolved once per port — the /proc walk is the expensive half
	usable    bool                        // a printed URL probed successfully
	notes     []agentPageNoteEarned
	openedFg  bool // this watch already opened a foreground page
	opened    bool // this watch already opened any server page — a file open yields to it
	files     []string
	filesDone bool // the end-of-turn file judgment already ran
	began     bool // a tool call began — scans may run

	baselineReady chan struct{} // closed once the baseline read lands
	stop          chan struct{}
	stopOnce      sync.Once
	done          chan struct{}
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
		if _, ok := w.printed[p.Port]; !ok {
			w.printed[p.Port] = agentPagePrint{url: p.URL}
		}
	}
	for _, p := range inner {
		w.inner[p] = true
	}
	w.mu.Unlock()
}

// ReportMCP feeds one external MCP server's tool result: its prints carry
// the server's name, so a port that server's own marker holds may open —
// even one already listening at baseline, like the server's own web UI.
// An MCP print supersedes an ordinary one for the same port: it is the
// server's own claim about its address.
func (w *agentPageWatch) ReportMCP(server, text string) {
	if text == "" || server == "" {
		return
	}
	pages, inner := dservice.ExtractAgentPages(text)
	w.mu.Lock()
	w.began = true
	for _, p := range pages {
		w.printed[p.Port] = agentPagePrint{url: p.URL, src: server}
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
	ctx, cancel := context.WithTimeout(context.Background(), agentPageScanTimeout)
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
		<-w.done
		w.evalFiles()
		w.mu.Lock()
		late := w.notes
		w.notes = nil
		w.mu.Unlock()
		for _, n := range w.liveNotes(late) {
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
	ctx, cancel := context.WithTimeout(context.Background(), agentPageScanTimeout)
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
func (w *agentPageWatch) run() {
	defer close(w.done)
	w.readBaseline()
	close(w.baselineReady)
	tick := time.NewTicker(agentPageScanEvery)
	defer tick.Stop()
	var tailC <-chan time.Time
	for {
		select {
		case <-tick.C:
			w.scan()
		case <-w.stop:
			if tailC == nil {
				t := time.NewTimer(agentPageTail)
				defer t.Stop()
				tailC = t.C
			}
		case <-tailC:
			return
		}
	}
}

// readBaseline fills the port set the watch started with — every port
// already listening is someone else's server, never this turn's.
func (w *agentPageWatch) readBaseline() {
	ctx, cancel := context.WithTimeout(context.Background(), agentPageBaselineTimeout)
	defer cancel()
	listeners, err := w.deps.Ports.Listen(ctx)
	if err != nil {
		return
	}
	for _, l := range listeners {
		w.baseline[l.Port] = true
	}
}

// scan reads the port table once and considers every port new since the
// baseline.
func (w *agentPageWatch) scan() {
	select {
	case <-w.baselineReady:
	default:
		return
	}
	w.mu.Lock()
	began := w.began
	w.mu.Unlock()
	if !began {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentPageScanTimeout)
	defer cancel()
	listeners, err := w.deps.Ports.Listen(ctx)
	if err != nil {
		return
	}
	present := map[int]bool{}
	var fresh, mcpBaseline []dservice.ListeningPort
	for _, l := range listeners {
		present[l.Port] = true
		if w.ownPorts[l.Port] {
			continue
		}
		if w.baseline[l.Port] {
			// A baseline port stays a candidate only when an MCP server's
			// own result printed it — its web UI may listen from start.
			// The domain rule still decides; anything else baseline stays
			// closed.
			w.mu.Lock()
			pr, printed := w.printed[l.Port]
			w.mu.Unlock()
			if printed && pr.src != "" {
				mcpBaseline = append(mcpBaseline, l)
			}
			continue
		}
		fresh = append(fresh, l)
	}
	candidates := append(fresh, mcpBaseline...)
	// An unprinted port's sightings count consecutive scans: one that
	// stops listening starts over.
	w.mu.Lock()
	for p := range w.seen {
		if !present[p] {
			delete(w.seen, p)
		}
	}
	w.mu.Unlock()
	if len(candidates) == 0 {
		return
	}
	// Holders is the expensive half — a /proc walk on Linux — so it is
	// asked once per port, and never for a port already settled (inner,
	// dead, or opened/recorded by an earlier watch of this thread). A
	// port with no holder yet is asked again: its process may still be
	// binding.
	var ask []int
	w.mu.Lock()
	for _, l := range candidates {
		if w.inner[l.Port] || w.dead[l.Port] {
			continue
		}
		if _, ok := w.holders[l.Port]; !ok {
			ask = append(ask, l.Port)
		}
	}
	w.mu.Unlock()
	// A port another watch of this thread already opened or recorded is
	// settled — it never earns another holder lookup.
	ask = slices.DeleteFunc(ask, func(p int) bool { return w.app.agentPageDone(w.convID, p) })
	if len(ask) > 0 {
		if holders, err := w.deps.Ports.Holders(ctx, ask); err == nil {
			w.mu.Lock()
			for p, h := range holders {
				w.holders[p] = h
			}
			w.mu.Unlock()
		}
	}
	for _, l := range candidates {
		w.mu.Lock()
		h := w.holders[l.Port]
		w.mu.Unlock()
		w.consider(l, h)
	}
}

// consider judges one new listener: the domain rule first, the probe
// second, the open last.
func (w *agentPageWatch) consider(l dservice.ListeningPort, h dservice.PortHolder) {
	w.mu.Lock()
	pr, isPrinted := w.printed[l.Port]
	printed, source := pr.url, pr.src
	isInner := w.inner[l.Port]
	dead := w.dead[l.Port]
	usable := w.usable
	w.mu.Unlock()
	if isInner || dead {
		return
	}
	if !isPrinted {
		w.mu.Lock()
		w.seen[l.Port]++
		n := w.seen[l.Port]
		w.mu.Unlock()
		if usable || n < agentPageUnprintedScans {
			return
		}
	}
	may := dservice.AgentPagePort{
		Addr: l.Addr, Port: l.Port, PID: h.PID, Marker: h.Marker, Readable: h.Readable,
		ConvID: w.convID, AgentID: w.agentID, Printed: isPrinted, Source: source,
		Baseline: w.baseline[l.Port],
		AgentRan: w.app.agentRanSince(w.agentID, w.convID, w.started),
		Inner:    isInner, OwnPID: w.ownPID,
	}.MayShow()
	if !may {
		return
	}
	if w.app.agentPageDone(w.convID, l.Port) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentPageScanTimeout)
	target, ok := w.probe(ctx, l, printed, isPrinted)
	cancel()
	if !ok || !w.open(target) {
		w.mu.Lock()
		w.probes[l.Port]++
		if w.probes[l.Port] >= agentPageProbeTries {
			w.dead[l.Port] = true
		}
		w.mu.Unlock()
		return
	}
	if isPrinted {
		w.mu.Lock()
		w.usable = true
		w.mu.Unlock()
	}
}

// probe GETs the candidate: no proxy, a 2 s budget, redirects followed
// only to the same loopback port, a 2xx status and an HTML content type
// required. A debugger port — /json/version answering
// webSocketDebuggerUrl — is marked dead and never opened. It answers
// the target it probed: the browser re-walks any redirect itself, so a
// key-for-cookie hop still happens where cookies live.
func (w *agentPageWatch) probe(ctx context.Context, l dservice.ListeningPort, printed string, isPrinted bool) (string, bool) {
	addrs := agentPageProbeAddrs(l.Addr)
	if len(addrs) == 0 {
		return "", false
	}
	client := agentPageHTTPClient()
	for _, addr := range addrs {
		base := "http://" + addr + ":" + strconv.Itoa(l.Port)
		if w.agentPageDebugger(ctx, client, base) {
			w.mu.Lock()
			w.dead[l.Port] = true
			w.mu.Unlock()
			return "", false
		}
		target := base + "/"
		if isPrinted {
			target = printed
		}
		if agentPageGet(ctx, client, target) {
			return target, true
		}
	}
	return "", false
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
// off-port redirect leaves behind — is not a page.
func agentPageGet(ctx context.Context, client *http.Client, target string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	html := strings.EqualFold(strings.TrimSpace(ct), "text/html")
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, agentPageProbeBody))
	return resp.StatusCode >= 200 && resp.StatusCode < 300 && html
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
// it, foreground unless the rules say background. It answers whether the
// port is settled — opened, or already shown — so a failed open counts
// against the probe tries instead of retrying every scan. The note is
// earned only when a page really opened.
func (w *agentPageWatch) open(final string) bool {
	u, err := url.Parse(final)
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
	ctx, cancel := context.WithTimeout(context.Background(), agentPageScanTimeout)
	defer cancel()
	activate := w.activate(ctx)
	tabID, ok := w.openTab(ctx, final, activate)
	if !ok {
		return false
	}
	w.app.markAgentPageDone(w.convID, port)
	w.app.trackAgentPage(w.convID, tabID, port)
	w.mu.Lock()
	w.opened = true
	if activate {
		w.openedFg = true
	}
	w.mu.Unlock()
	if activate {
		w.app.markAgentOpened(w.convID, tabID, final)
	}
	w.mu.Lock()
	w.notes = append(w.notes, agentPageNoteEarned{port: port, body: fmt.Sprintf(agentPageNote, final)})
	w.mu.Unlock()
	return true
}

// activate decides foreground vs background: the owner driving the tab,
// this watch already having opened one, or — on the desktop's native
// tabs, where driving is unknown — the thread already holding a page all
// mean background.
func (w *agentPageWatch) activate(ctx context.Context) bool {
	w.mu.Lock()
	opened := w.openedFg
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
		if s.State().Lease.Controller != "" {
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
			if err := w.app.browser.NavigateTab(ctx, w.convID, blankID, load); err == nil {
				return blankID, true
			}
		}
	}
	_, _ = w.app.browser.AddTab(ctx, w.convID, load, activate)
	// The tab may exist even when the navigate failed — look for it
	// before deciding nothing opened, so a retry cannot duplicate it.
	after := w.app.browser.Tabs(w.convID)
	for i := len(after) - 1; i >= 0; i-- {
		if !before[after[i].ID] {
			return after[i].ID, true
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
		ctx, cancel := context.WithTimeout(context.Background(), agentPageScanTimeout)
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
