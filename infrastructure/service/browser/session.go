package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/service/browser/pagescript"
)

const (
	// callWait bounds one DevTools call; it matches the 4-minute
	// tool-call ceiling so a slow page is not cut off early.
	callWait = 4 * time.Minute
	// navWait bounds the load-event wait inside Navigate and History,
	// at the same 4-minute ceiling.
	navWait       = 4 * time.Minute
	castQuality   = 60
	shotQuality   = 75
	watcherBuffer = 4
	// firstShotWait bounds the screenshot a viewer starts from: Chrome never
	// answers one taken of a tab that is leaving its blank page.
	firstShotWait = 10 * time.Second
	// shotTurnWait is how long a screenshot or a device change waits for the
	// one before it. A screenshot Chrome never answers must not block them.
	shotTurnWait = 2 * time.Second
)

// ErrUnavailable is a browser that could not do what was asked.
var ErrUnavailable = errors.New("the browser is unavailable")

// errNavSuperseded marks a navigation that never reached the wire because
// a newer one was asked for while it was still setting up.
var errNavSuperseded = errors.New("navigation superseded")

// Session is one tab, bound to a thread.
type Session struct {
	id      string
	profile string
	ctx     context.Context // the tab
	cancel  context.CancelFunc
	log     *slog.Logger

	emuMu sync.Mutex // one device change at a time
	// shotTurn holds one token: a screenshot puts the screen size it started
	// with back when it ends, which would undo a device change made meanwhile.
	shotTurn chan struct{}
	// annotating is a mark in flight; marks run one at a time.
	annotating atomic.Bool
	mu         sync.Mutex
	page       dservice.BrowserPage
	device     dservice.BrowserDevice
	lease      dservice.BrowserLease
	offer      *dservice.BrowserLoginOffer
	pointer    *dservice.BrowserPointer
	used       time.Time
	watchers   map[chan dservice.BrowserFrame]struct{}
	castStop   context.CancelFunc
	// authPrompt is the tab's open HTTP sign-in challenge; promptWake is
	// closed and replaced each time one opens, so a waiting Navigate
	// wakes. Guarded by mu.
	authPrompt *authPrompt
	promptWake chan struct{}

	// identity is what the tab presents, fixed at attach.
	identity tabIdentity
	// tabID is the tab's id in its thread; targetID its page target.
	tabID     string
	targetID  target.ID
	mainFrame cdp.FrameID
	// loader is the load of the page on screen, and docErrors the error
	// text of each document load that failed since: its failure and the
	// error page it ends on are separate events. Guarded by mu.
	loader    cdp.LoaderID
	docErrors map[cdp.LoaderID]string
	// blankTarget is the address a tab still on its blank page was last
	// asked to load; a commit of any other page clears it. Guarded by mu.
	blankTarget string
	// navSeq numbers the navigations asked for; a load's late end clears
	// Loading only while it is still the newest. Guarded by mu.
	navSeq uint64
	// historyMu orders the reads of the tab's history, so the last one to
	// finish is the newest.
	historyMu sync.Mutex
	// icon is the icon of the site on screen, guarded by mu. iconMu orders
	// its lookups and guards iconFrom, the addresses the last one read.
	icon     dservice.BrowserIcon
	iconMu   sync.Mutex
	iconFrom string
	// iconWaiting means a title's lookup has not started reading yet.
	iconWaiting atomic.Bool
	// zoomPicture means a picture of a new zoom is about to be taken.
	zoomPicture atomic.Bool
	// tabs is the thread's tab list, set on the active tab only; guarded by mu.
	tabs []dservice.BrowserTab
	// onPageChange runs after the page's URL or title moved, never under mu.
	onPageChange func()
	// detach ends the watch streams of this tab without ending the tab; each
	// detachViewers call closes it and installs a fresh one. Guarded by mu.
	detach chan struct{}
	// routeMu guards the request routes, the Fetch domain's mode, and
	// respOps; routeWatching means the Fetch watchers already run.
	routeMu       sync.Mutex
	routes        []*dservice.RouteEntry
	fetchMode     fetchMode
	routeWatching bool
	// respOps holds the response-stage header ops of a route rule that
	// continued a request, until that request's response pauses.
	respOps map[fetch.RequestID][]valueobject.BrowserHeaderOp
	// initMu guards the document-start scripts: init scripts and the
	// WebSocket route shim.
	initMu      sync.Mutex
	initScripts []*initScript
	wsRoutes    []*wsRoute
	wsShimID    page.ScriptIdentifier
	// pasteMu guards pasteDir, the private files a pasted file input uses
	// until this tab closes.
	pasteMu  sync.Mutex
	pasteDir string
	// netMu guards the network log.
	netMu      sync.Mutex
	netLog     []*NetEntry
	netPending map[network.RequestID]*NetEntry
	netSeq     int64
}

var _ dservice.BrowserSession = (*Session)(nil)

func newSession(id, profile string, tabCtx context.Context, cancel context.CancelFunc, mainFrame cdp.FrameID, log *slog.Logger, onLoad func() func(dservice.BrowserLoaded), onPageChange func()) *Session {
	s := &Session{id: id, profile: profile, ctx: tabCtx, cancel: cancel, mainFrame: mainFrame, log: log.With("conversation", id),
		page: dservice.BrowserPage{URL: "about:blank"}, used: time.Now(), onPageChange: onPageChange,
		watchers: map[chan dservice.BrowserFrame]struct{}{}, netPending: map[network.RequestID]*NetEntry{},
		docErrors: map[cdp.LoaderID]string{}, shotTurn: make(chan struct{}, 1),
		detach: make(chan struct{}), promptWake: make(chan struct{})}
	s.watchDocument()
	go s.followNavigation(onLoad)
	s.watchNetLog()
	return s
}

func newID(prefix string) string { return prefix + "_" + strings.ToLower(rand.Text()[:10]) }

// Reload reloads the page as r says. Without Wait the command returns as
// soon as Chromium accepts it; with Wait it resolves on the page's load
// event, an open sign-in prompt, or the wait's end. A page that failed to
// load is on Page, as after Navigate. A tab still on its blank page has
// nothing to reload, so it loads the address it was last asked for;
// nothing of that page is on screen, so Hard changes nothing there.
func (s *Session) Reload(ctx context.Context, r dservice.BrowserReload) error {
	s.mu.Lock()
	target := s.blankTarget
	s.mu.Unlock()
	if target != "" {
		// Stop the pending load before asking again: declining its sign-in
		// prompt alone lets the 401 page commit, which aborts the new load.
		if err := s.StopLoading(ctx); err != nil {
			return err
		}
		if r.Wait {
			return s.Navigate(ctx, dservice.BrowserLoad{URL: target, Wait: true})
		}
		// Chrome holds the navigate reply while a sign-in prompt is open,
		// so the load outlives this call and its caller's context — and
		// Navigate{Wait:false} already runs the load off the caller's back.
		return s.Navigate(ctx, dservice.BrowserLoad{URL: target})
	}
	if err := s.stopParkedLoad(ctx); err != nil {
		return err
	}
	if !r.Wait {
		c, cancel := s.call(ctx, callWait)
		defer cancel()
		_, err := chromedp.Call(c, page.Reload, page.ReloadParams{IgnoreCache: &r.Hard})
		return s.fail(err)
	}
	c, cancel := s.call(ctx, navWait+5*time.Second)
	defer cancel()
	// Subscribe before reloading so the commit, the load event, and a
	// sign-in prompt cannot be missed; a slow page resolves when the wait
	// runs out.
	subCtx, unsub := context.WithTimeout(c, navWait)
	defer unsub()
	loaded := chromedp.Events(subCtx, page.LoadEventFired)
	navigated := chromedp.Events(subCtx, page.FrameNavigated)
	wake := s.promptSignal()
	committed := make(chan struct{}, 1)
	go func() {
		for ev, err := range navigated {
			if err != nil {
				return
			}
			if ev.Frame != nil && ev.Frame.ParentID == "" {
				committed <- struct{}{}
				return
			}
		}
	}()
	// Chrome holds the reload reply while a sign-in challenge parks the
	// load, so — as in Navigate — the call runs beside the wait: a prompt
	// that opens first ends Reload with the prompt already in state. The
	// deferred cancel ends the goroutine's wait when Reload returns
	// early; the command itself was already sent and the reload proceeds.
	replies := make(chan error, 1)
	go func() {
		_, err := chromedp.Call(c, page.Reload, page.ReloadParams{IgnoreCache: &r.Hard})
		replies <- err
	}()
	select {
	case err := <-replies:
		if err != nil {
			return s.fail(err)
		}
	case <-wake:
		return nil
	case <-subCtx.Done():
		s.refresh()
		return nil
	}
	// The commit decides whether the page loaded, so it is awaited before
	// the load. An error page is waited out too: Chrome refuses the next
	// command while that page is still attaching.
	select {
	case <-committed:
	case <-wake:
		return nil
	case <-subCtx.Done():
		s.refresh()
		return nil
	}
	waitLoad(loaded, wake, subCtx)
	if s.Page().Error != nil {
		s.setLoading(false)
	}
	s.refresh()
	return nil
}

// stopParkedLoad ends a load that waits on the tab's sign-in prompt, prompt
// included. Declining the prompt alone lets the site's 401 page commit, which
// aborts the load that comes next.
func (s *Session) stopParkedLoad(ctx context.Context) error {
	if s.State().AuthPrompt == nil {
		return nil
	}
	return s.StopLoading(ctx)
}

// StopLoading stops the page's current load and declines an open sign-in
// prompt: the stopped load is what the challenge belonged to, so the
// prompt must not outlive it.
func (s *Session) StopLoading(ctx context.Context) error {
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	if _, err := chromedp.Call(c, page.StopLoading, cdp.Empty{}); err != nil {
		return s.fail(err)
	}
	s.cancelAuthPrompt(ctx)
	s.setLoading(false)
	return nil
}

// inherit carries the routes, WebSocket routes, and init scripts of the
// session this one replaces (a profile switch) and installs them here.
func (s *Session) inherit(old *Session) {
	old.routeMu.Lock()
	routes := old.routes
	old.routeMu.Unlock()
	old.initMu.Lock()
	scripts, ws := old.initScripts, old.wsRoutes
	old.initMu.Unlock()
	s.routeMu.Lock()
	s.routes = routes
	s.routeMu.Unlock()
	s.initMu.Lock()
	s.initScripts, s.wsRoutes = scripts, ws
	for _, sc := range s.initScripts {
		sc.identifier = ""
	}
	s.initMu.Unlock()
	if err := s.applyDocumentScripts(); err != nil {
		s.log.Warn("document scripts not carried to the new profile", "error", err)
	}
	if err := s.armRoutes(); err != nil {
		s.log.Warn("browser routes not carried to the new profile", "error", err)
	}
}

type NetEntry = dservice.BrowserNetEntry

const (
	netLogCap     = 300
	netPendingCap = 256
)

// watchNetLog fills the network log for the tab's whole life. One ordered
// listener sees a request before its response or failure, and has seen
// an event before the command that follows it returns.
func (s *Session) watchNetLog() {
	err := chromedp.Listen(s.ctx, func(ev any) {
		switch ev := ev.(type) {
		case *network.EventRequestWillBeSent:
			e := &NetEntry{TS: time.Now().UnixMilli(), Type: string(ev.Type)}
			if ev.Request != nil {
				e.Method, e.URL = ev.Request.Method, ev.Request.URL
			}
			s.netMu.Lock()
			if len(s.netPending) >= netPendingCap {
				for id := range s.netPending {
					delete(s.netPending, id)
					break
				}
			}
			s.netPending[ev.RequestID] = e
			s.netMu.Unlock()
		case *network.EventResponseReceived:
			s.netMu.Lock()
			e := s.takePendingLocked(ev.RequestID)
			if ev.Response != nil {
				e.Status, e.URL, e.Type = ev.Response.Status, ev.Response.URL, string(ev.Type)
			}
			s.pushNetEntry(e)
			s.netMu.Unlock()
		case *network.EventLoadingFailed:
			if ev.Canceled {
				return
			}
			s.netMu.Lock()
			e := s.takePendingLocked(ev.RequestID)
			e.Error = ev.ErrorText
			s.pushNetEntry(e)
			s.netMu.Unlock()
		}
	})
	if err != nil {
		s.log.Warn("browser network log unavailable", "error", err)
	}
}

// takePendingLocked removes and returns the request's entry, or a fresh
// one for a request seen only by its outcome. Callers hold netMu.
func (s *Session) takePendingLocked(id network.RequestID) *NetEntry {
	if e := s.netPending[id]; e != nil {
		delete(s.netPending, id)
		return e
	}
	return &NetEntry{TS: time.Now().UnixMilli()}
}

func (s *Session) pushNetEntry(e *NetEntry) {
	s.netSeq++
	e.Seq = s.netSeq
	s.netLog = append(s.netLog, e)
	if len(s.netLog) > netLogCap {
		s.netLog = s.netLog[len(s.netLog)-netLogCap:]
	}
}

// NetLog is the network log, oldest first.
func (s *Session) NetLog() []NetEntry {
	s.netMu.Lock()
	defer s.netMu.Unlock()
	out := make([]NetEntry, len(s.netLog))
	for i, e := range s.netLog {
		out[i] = *e
	}
	return out
}

// Profile is the profile the tab runs in.
func (s *Session) Profile() string { return s.profile }

// Device is the current device profile.
func (s *Session) Device() dservice.BrowserDevice {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.device
}

// State is what a viewer shows around the picture.
func (s *Session) State() dservice.BrowserState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateLocked()
}

// NotifyState rebroadcasts the current state — the app's stopped-server
// check signals through it when a page's port starts or stops listening.
func (s *Session) NotifyState() {
	s.changed()
}

func (s *Session) stateLocked() dservice.BrowserState {
	return dservice.BrowserState{Page: s.page, Device: s.device, Lease: s.lease, Profile: s.profile, LoginOffer: s.offer, AgentPointer: s.pointer, Tabs: s.tabs, AuthPrompt: authPromptView(s.authPrompt)}
}

// ShowAgentPointer tells viewers where the agent acts next.
func (s *Session) ShowAgentPointer(x, y float64, action string) {
	s.mu.Lock()
	var seq int64 = 1
	if s.pointer != nil {
		seq = s.pointer.Seq + 1
	}
	s.pointer = &dservice.BrowserPointer{X: x, Y: y, Action: action, Seq: seq}
	s.mu.Unlock()
	s.changed()
}

// changed tells viewers the state moved. Capturing and enqueueing the
// snapshot hold s.mu so two concurrent updates cannot enqueue an old
// snapshot last.
func (s *Session) changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stateLocked()
	s.broadcastLocked(dservice.BrowserFrame{State: &st})
}

// UpdateDevice reads the current device, applies change, and writes the
// result in one transaction under the device lock.
func (s *Session) UpdateDevice(ctx context.Context, change func(dservice.BrowserDevice) (dservice.BrowserDevice, error)) error {
	s.emuMu.Lock()
	defer s.emuMu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s.ended() {
		return s.fail(s.ctx.Err())
	}
	prev := s.Device()
	d, err := change(prev)
	if err != nil {
		return err
	}
	d.Width, d.Height = min(max(d.Width, 200), 4096), min(max(d.Height, 200), 4096)
	if d.DPR <= 0 {
		d.DPR = 1
	}
	d.DPR = min(d.DPR, 5)
	if d == prev {
		return nil
	}
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	width, height, dpr := d.Layout()
	done := s.takeShotTurn(c)
	_, err = chromedp.Call(c, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
		Width: int64(width), Height: int64(height), DeviceScaleFactor: dpr, Mobile: d.Mobile})
	done()
	if err != nil {
		return s.fail(err)
	}
	if d.UserAgent != prev.UserAgent {
		// "" is the tab's own identity, not the browser's raw user agent.
		ua := d.UserAgent
		if ua == "" {
			ua = s.identity.baseUA
		}
		if _, err := chromedp.Call(c, emulation.SetUserAgentOverride, emulation.SetUserAgentOverrideParams{UserAgent: ua, AcceptLanguage: s.identity.locale}); err != nil {
			return s.fail(err)
		}
	}
	if d.Touch != prev.Touch {
		if _, err := chromedp.Call(c, emulation.SetTouchEmulationEnabled, emulation.SetTouchEmulationEnabledParams{Enabled: d.Touch, MaxTouchPoints: 5}); err != nil {
			return s.fail(err)
		}
	}
	s.mu.Lock()
	s.device = d
	s.page.Width, s.page.Height = width, height
	s.mu.Unlock()
	s.changed()
	// The screencast may stay silent when only the zoom moved, because the
	// picture kept its size.
	if d.Zoom != prev.Zoom && s.zoomPicture.CompareAndSwap(false, true) {
		go s.sendPicture()
	}
	return nil
}

// takeShotTurn waits for the screenshot or device change in progress, at most
// shotTurnWait. The caller calls the returned function when it is done.
func (s *Session) takeShotTurn(ctx context.Context) func() {
	wait := time.NewTimer(shotTurnWait)
	defer wait.Stop()
	select {
	case s.shotTurn <- struct{}{}:
		return func() { <-s.shotTurn }
	case <-wait.C:
	case <-ctx.Done():
	}
	return func() {}
}

// capture takes a screenshot in its turn. Chrome finishes a screenshot whose
// caller has left, so the turn ends when Chrome answers, not when ctx does.
func (s *Session) capture(ctx context.Context, params page.CaptureScreenshotParams) ([]byte, error) {
	done := s.takeShotTurn(ctx)
	if err := ctx.Err(); err != nil {
		done()
		return nil, s.fail(err)
	}
	type answer struct {
		data []byte
		err  error
	}
	answered := make(chan answer, 1)
	go func() {
		defer done()
		c, cancel := context.WithTimeout(s.ctx, callWait)
		defer cancel()
		res, err := chromedp.Call(c, page.CaptureScreenshot, params)
		if err != nil {
			answered <- answer{err: err}
			return
		}
		answered <- answer{data: res.Data}
	}()
	select {
	case a := <-answered:
		if a.err != nil {
			return nil, s.fail(a.err)
		}
		return a.data, nil
	case <-ctx.Done():
		return nil, s.fail(ctx.Err())
	}
}

// sendPicture sends the viewers a screenshot of the page as it is now. The
// device lock makes it wait for a change in progress.
func (s *Session) sendPicture() {
	s.emuMu.Lock()
	s.zoomPicture.Store(false)
	s.emuMu.Unlock()
	s.mu.Lock()
	watched := len(s.watchers) > 0
	s.mu.Unlock()
	if !watched {
		return
	}
	c, cancel := context.WithTimeout(s.ctx, zoomShotWait)
	defer cancel()
	if shot, err := s.Screenshot(c); err == nil {
		s.broadcast(dservice.BrowserFrame{JPEG: shot})
	}
}

// Lease is who drives input now.
func (s *Session) Lease() dservice.BrowserLease {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lease
}

// Takeover gives viewer the input, ending the agent's lock.
func (s *Session) Takeover(viewer string) {
	s.emuMu.Lock()
	defer s.emuMu.Unlock()
	s.mu.Lock()
	s.lease = dservice.BrowserLease{Controller: viewer}
	s.mu.Unlock()
	s.changed()
}

// Release hands the input back.
func (s *Session) Release(viewer string) {
	s.emuMu.Lock()
	defer s.emuMu.Unlock()
	s.mu.Lock()
	if s.lease.Controller != viewer {
		s.mu.Unlock()
		return
	}
	s.lease.Controller = ""
	s.mu.Unlock()
	s.changed()
}

// SetAgentLock keeps viewers out while on.
func (s *Session) SetAgentLock(on bool) {
	s.emuMu.Lock()
	defer s.emuMu.Unlock()
	s.mu.Lock()
	s.lease.AgentLock = on
	if on {
		s.lease.Controller = ""
	}
	s.mu.Unlock()
	s.changed()
}

// Done is closed when the tab is gone.
func (s *Session) Done() <-chan struct{} { return s.ctx.Done() }

func (s *Session) ended() bool { return s.ctx.Err() != nil }

func (s *Session) close() {
	s.cancel()
	s.mu.Lock()
	if s.authPrompt != nil && s.authPrompt.timer != nil {
		s.authPrompt.timer.Stop()
	}
	s.mu.Unlock()
	s.pasteMu.Lock()
	dir := s.pasteDir
	s.pasteDir = ""
	s.pasteMu.Unlock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

func (s *Session) touch() {
	s.mu.Lock()
	s.used = time.Now()
	s.mu.Unlock()
}

// idleFor reports a session no tool used for d and nobody watches.
func (s *Session) idleFor(d time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.watchers) == 0 && time.Since(s.used) > d
}

// call is a tab context that also ends with the caller's ctx.
func (s *Session) call(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if err := s.ctx.Err(); err != nil {
		c, cancel := context.WithCancel(context.Background())
		cancel()
		return c, cancel
	}
	s.touch()
	c, cancel := context.WithTimeout(s.ctx, d)
	stop := context.AfterFunc(ctx, cancel)
	return c, func() { stop(); cancel() }
}

// fail maps a CDP error: a closed tab is the session ending.
func (s *Session) fail(err error) error {
	if err == nil {
		return nil
	}
	if s.ctx.Err() != nil {
		return apperror.New(410, "the browser session ended", err)
	}
	// s.call bounds each CDP wait inside the tool's own deadline. A parent
	// cancellation arrives as context.Canceled through the AfterFunc, so a
	// DeadlineExceeded here is the browser failing to answer in time.
	if errors.Is(err, context.DeadlineExceeded) {
		return &dservice.ToolTimeout{What: "the browser", Wait: callWait, Err: err}
	}
	return err
}

// Page is the current page and viewport.
func (s *Session) Page() dservice.BrowserPage {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.page
	if p.URL == "about:blank" {
		p.PendingURL = s.blankTarget
	}
	return p
}

// mainFrameLoading reports whether id is the tab's top frame.
func (s *Session) mainFrameLoading(id cdp.FrameID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return id == s.mainFrame
}

// setLoading records the main frame's load state and tells viewers only
// when it flips. The thread's tab list follows too, so a background tab's
// spinner reaches the live view.
func (s *Session) setLoading(on bool) {
	s.mu.Lock()
	if s.page.Loading == on {
		s.mu.Unlock()
		return
	}
	s.page.Loading = on
	s.mu.Unlock()
	s.changed()
	s.pageChanged()
}

// watchDocument keeps Page's address and load error on the document the
// main frame shows, also when the page moves on its own. One ordered
// listener sees them before the command that follows the commit returns.
func (s *Session) watchDocument() {
	err := chromedp.Listen(s.ctx, func(ev any) {
		switch ev := ev.(type) {
		case *network.EventLoadingFailed:
			if ev.Type == network.ResourceTypeDocument && !ev.Canceled {
				s.documentFailed(cdp.LoaderID(ev.RequestID), ev.ErrorText)
			}
			return
		case *page.EventFrameNavigated:
			if ev.Frame == nil || ev.Frame.ParentID != "" {
				return
			}
			s.mu.Lock()
			s.mainFrame, s.loader = ev.Frame.ID, ev.Frame.LoaderID
			if ev.Frame.URL != "about:blank" {
				s.blankTarget = ""
			}
			if ev.Frame.UnreachableURL != "" || !sameOrigin(s.page.URL, ev.Frame.URL) {
				s.icon = dservice.BrowserIcon{}
			}
			s.page.URL, s.page.Error = ev.Frame.URL, nil
			if ev.Frame.UnreachableURL != "" {
				s.page.Error = dservice.NewBrowserLoadError(ev.Frame.UnreachableURL, s.docErrors[s.loader])
			}
			clear(s.docErrors)
			s.mu.Unlock()
		case *page.EventNavigatedWithinDocument:
			s.mu.Lock()
			main := ev.FrameID == s.mainFrame
			if main {
				s.page.URL = ev.URL
			}
			s.mu.Unlock()
			if !main {
				return
			}
		default:
			return
		}
		// changed() must run even when URL and title are unchanged: a
		// second failure on the same host looks identical to refresh(), so
		// only the pushed state carries the new failed address.
		go func() {
			s.changed()
			s.pageChanged()
			s.refresh()
		}()
	})
	if err != nil {
		s.log.Warn("browser navigation events unavailable", "error", err)
	}
}

// documentFailed records why the document of load id could not load. The
// error page it ends on may be on screen already, or still to come.
func (s *Session) documentFailed(id cdp.LoaderID, reason string) {
	if dservice.BrowserLoadAborted(reason) {
		return
	}
	s.mu.Lock()
	if s.loader != id || s.page.Error == nil {
		s.docErrors[id] = reason
		s.mu.Unlock()
		return
	}
	next := dservice.NewBrowserLoadError(s.page.Error.URL, reason)
	same := *next == *s.page.Error
	s.page.Error = next
	s.mu.Unlock()
	if !same {
		go s.changed()
	}
}

// followNavigation keeps Page's loading state and tells viewers; each
// finished load is reported to onLoad's handler.
func (s *Session) followNavigation(onLoad func() func(dservice.BrowserLoaded)) {
	load := chromedp.Events(s.ctx, page.LoadEventFired)
	started := chromedp.Events(s.ctx, page.FrameStartedLoading)
	stopped := chromedp.Events(s.ctx, page.FrameStoppedLoading)
	go func() {
		for _, err := range load {
			if err != nil {
				return
			}
			s.setLoading(false)
			if !s.refresh() {
				continue
			}
			go s.refreshIcon(true)
			p := s.Page()
			if fn := onLoad(); fn != nil && p.Error == nil {
				fn(dservice.BrowserLoaded{ConversationID: s.id, Profile: s.Profile(), URL: p.URL, Title: p.Title})
			}
		}
	}()
	go func() {
		for ev, err := range started {
			if err != nil {
				return
			}
			if s.mainFrameLoading(ev.FrameID) {
				s.setLoading(true)
			}
		}
	}()
	go func() {
		for ev, err := range stopped {
			if err != nil {
				return
			}
			if s.mainFrameLoading(ev.FrameID) {
				s.setLoading(false)
			}
		}
	}()
}

// refreshHistory reads whether the tab can go back and forward, the
// address the current entry was asked for, and tells viewers when the
// first changed.
func (s *Session) refreshHistory(ctx context.Context) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	hist, err := chromedp.Call(ctx, page.GetNavigationHistory, cdp.Empty{})
	if err != nil {
		return
	}
	back, forward := historyEntry(hist, -1) != nil, historyEntry(hist, 1) != nil
	s.mu.Lock()
	same := s.page.CanGoBack == back && s.page.CanGoForward == forward
	s.page.CanGoBack, s.page.CanGoForward = back, forward
	// The requested address is the current entry's userTypedURL — the
	// address asked for before any redirect — unless the previous entry
	// was asked for the same one: a pushState move away from the page
	// that was asked for leaves nothing to find the tab by.
	s.page.RequestedURL = ""
	if i := int(hist.CurrentIndex); i >= 0 && i < len(hist.Entries) {
		if requested := hist.Entries[i].UserTypedURL; requested != "" &&
			(i == 0 || hist.Entries[i-1].UserTypedURL != requested) {
			s.page.RequestedURL = requested
		}
	}
	s.mu.Unlock()
	if !same {
		s.changed()
	}
}

// historyEntry is the entry step away from the current one, nil when the
// tab has none. The blank page a tab opens on is not a place to go back to.
func historyEntry(hist page.GetNavigationHistoryResult, step int) *page.NavigationEntry {
	i := int(hist.CurrentIndex) + step
	if i < 0 || i >= len(hist.Entries) || (i == 0 && step < 0 && hist.Entries[0].URL == "about:blank") {
		return nil
	}
	return hist.Entries[i]
}

// refresh reads the page's url, title, and history and tells viewers;
// false when the page did not answer.
func (s *Session) refresh() bool {
	c, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	s.refreshHistory(c)
	res, err := chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{
		Expression: `({url: location.href, title: document.title})`, ReturnByValue: new(true)})
	if err != nil || res.Result == nil {
		return false
	}
	var p struct{ URL, Title string }
	if json.Unmarshal(res.Result.Value, &p) != nil {
		return false
	}
	s.mu.Lock()
	same := s.page.URL == p.URL && s.page.Title == p.Title
	s.page.URL, s.page.Title = p.URL, p.Title
	s.mu.Unlock()
	if same {
		return true
	}
	s.changed()
	s.pageChanged()
	return true
}

// pageChanged tells the thread's tab list the page moved; the caller holds no lock.
func (s *Session) pageChanged() {
	if s.onPageChange != nil {
		s.onPageChange()
	}
}

// setPage records a page's URL and title as the browser reported them, and
// tells viewers and the thread's tab list when either moved.
func (s *Session) setPage(url, title string) {
	s.mu.Lock()
	same := s.page.URL == url && s.page.Title == title
	s.page.URL, s.page.Title = url, title
	s.mu.Unlock()
	if same {
		return
	}
	s.changed()
	s.pageChanged()
}

// setTabs stores the thread's tab list and tells viewers.
func (s *Session) setTabs(tabs []dservice.BrowserTab) {
	s.mu.Lock()
	s.tabs = tabs
	s.mu.Unlock()
	s.changed()
}

// detachViewers ends the watch streams of this tab without ending the tab. A
// viewer whose stream ends asks for the thread's active tab and follows it.
func (s *Session) detachViewers() {
	s.mu.Lock()
	close(s.detach)
	s.detach = make(chan struct{})
	s.mu.Unlock()
}

// Navigate loads load's address. With Wait it waits for the page's load
// event (a slow page resolves at the timeout), or for an open sign-in
// prompt: the load is parked on the challenge, and the prompt's state is
// what the caller answers. Without Wait it returns as soon as the load has
// started — Page.Loading is already true — and the load outlives the
// call's context like Reload's; a page that then fails is on Page as its
// error. A page that failed to load is not an error here either way: Page
// carries it.
func (s *Session) Navigate(ctx context.Context, load dservice.BrowserLoad) error {
	// Stop the parked load before declining its prompt; otherwise its 401
	// page can commit and abort this navigation.
	if err := s.stopParkedLoad(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	pending := false
	if s.page.URL == "about:blank" && s.blankTarget != load.URL {
		s.blankTarget = load.URL
		pending = true
	}
	s.navSeq++
	seq := s.navSeq
	s.mu.Unlock()
	if pending {
		// The blank page's pending address is state the viewers and the
		// tab list show while the load is still on its way.
		s.changed()
		s.pageChanged()
	}
	if !load.Wait {
		// The frame events keep Loading honest from here; setting it now
		// makes Page report the started load on return.
		s.setLoading(true)
		go func() {
			if err := s.navigate(context.WithoutCancel(ctx), load.URL, seq); err != nil {
				s.log.Debug("navigate did not finish", "error", err)
				if s.navCurrent(seq) {
					s.setLoading(false)
				}
			}
		}()
		return nil
	}
	return s.navigate(ctx, load.URL, seq)
}

// navCurrent reports whether seq is still the newest navigation asked for,
// so a superseded load's late end cannot clear a newer one's Loading.
func (s *Session) navCurrent(seq uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.navSeq == seq
}

// navigate is Navigate's load itself: it subscribes before asking so the
// commit, the load event, and a sign-in prompt cannot be missed.
func (s *Session) navigate(ctx context.Context, url string, seq uint64) error {
	c, cancel := s.call(ctx, navWait+5*time.Second)
	defer cancel()
	// Subscribe before navigating so the load event cannot be missed; a
	// slow page resolves when the wait runs out.
	subCtx, unsub := context.WithTimeout(c, navWait)
	defer unsub()
	loaded := chromedp.Events(subCtx, page.LoadEventFired)
	wake := s.promptSignal()
	// Chrome holds the navigate reply while a sign-in challenge parks the
	// load, so the call runs beside the wait: a prompt that opens first
	// ends Navigate with the prompt already in state. The deferred cancel
	// ends the goroutine's wait when Navigate returns early; the command
	// itself was already sent and the navigation proceeds.
	type navReply struct {
		res page.NavigateResult
		err error
	}
	replies := make(chan navReply, 1)
	go func() {
		// A navigation a newer one superseded while this one was still
		// setting up must not reach the wire: last address asked wins.
		if !s.navCurrent(seq) {
			replies <- navReply{err: errNavSuperseded}
			return
		}
		res, err := chromedp.Call(c, page.Navigate, page.NavigateParams{URL: url})
		replies <- navReply{res, err}
	}()
	var res page.NavigateResult
	select {
	case r := <-replies:
		if errors.Is(r.err, errNavSuperseded) {
			return nil
		}
		if r.err != nil {
			return s.fail(r.err)
		}
		res = r.res
	case <-wake:
		return nil
	case <-subCtx.Done():
		s.refresh()
		return nil
	}
	if dservice.BrowserLoadAborted(res.ErrorText) {
		if s.navCurrent(seq) {
			s.setLoading(false)
		}
		return fmt.Errorf("navigation failed: %s", strings.TrimPrefix(res.ErrorText, "net::"))
	}
	if res.ErrorText != "" {
		s.documentFailed(res.LoaderID, res.ErrorText)
		s.waitErrorPage(subCtx, loaded, wake)
		if s.navCurrent(seq) {
			s.setLoading(false)
		}
	} else if res.LoaderID != "" {
		waitLoad(loaded, wake, subCtx)
	} else if s.navCurrent(seq) {
		// A same-document move commits no loader and fires no load
		// events, so nothing else clears the Loading this navigation
		// raised; its own return does.
		s.setLoading(false)
	}
	s.refresh()
	return nil
}

// waitErrorPage lets the browser's error page settle, because Chrome
// refuses commands while it attaches. It is a local page, so the wait is
// short.
func (s *Session) waitErrorPage(ctx context.Context, loaded iter.Seq2[page.EventLoadEventFired, error], wake <-chan struct{}) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	waitLoad(loaded, wake, c)
}

// waitLoad parks until the next event in loaded, the tab's sign-in
// prompt, or subCtx's end — whichever comes first. Navigate and Reload
// share the wait.
func waitLoad(loaded iter.Seq2[page.EventLoadEventFired, error], wake <-chan struct{}, subCtx context.Context) {
	fired := make(chan struct{}, 1)
	go func() {
		for _, err := range loaded {
			if err != nil {
				return
			}
			select {
			case fired <- struct{}{}:
			default:
			}
			return
		}
	}()
	select {
	case <-fired:
	case <-wake:
	case <-subCtx.Done():
	}
}

// History moves back or forward one entry.
func (s *Session) History(ctx context.Context, step int) error {
	if err := s.stopParkedLoad(ctx); err != nil {
		return err
	}
	c, cancel := s.call(ctx, navWait+5*time.Second)
	defer cancel()
	hist, err := chromedp.Call(c, page.GetNavigationHistory, cdp.Empty{})
	if err != nil {
		return s.fail(err)
	}
	entry := historyEntry(hist, step)
	if entry == nil {
		return nil
	}
	subCtx, unsub := context.WithTimeout(c, navWait)
	defer unsub()
	loaded := chromedp.Events(subCtx, page.LoadEventFired)
	wake := s.promptSignal()
	// An entry the page itself added (pushState) moves within the document.
	moved := make(chan struct{}, 1)
	if err := chromedp.Listen(subCtx, func(ev any) {
		switch ev := ev.(type) {
		case *page.EventFrameNavigated:
			if ev.Frame == nil || ev.Frame.ParentID != "" {
				return
			}
		case *page.EventNavigatedWithinDocument:
			if !s.mainFrameLoading(ev.FrameID) {
				return
			}
		default:
			return
		}
		select {
		case moved <- struct{}{}:
		default:
		}
	}); err != nil {
		return s.fail(err)
	}
	if _, err := chromedp.Call(c, page.NavigateToHistoryEntry, page.NavigateToHistoryEntryParams{EntryID: entry.ID}); err != nil {
		return s.fail(err)
	}
	select {
	case <-moved:
		if s.Page().Error != nil {
			s.waitErrorPage(subCtx, loaded, wake)
			s.setLoading(false)
		}
	case <-wake:
		return nil
	case <-subCtx.Done():
	}
	s.refresh()
	return nil
}

// Eval runs expression in the page and returns its JSON value. Promises are
// awaited; values JSON cannot hold (NaN, 10n) come back as strings.
func (s *Session) Eval(ctx context.Context, expression string) (json.RawMessage, error) {
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	res, err := chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{
		Expression: expression, AwaitPromise: new(true), ReturnByValue: new(true)})
	if err != nil {
		return nil, s.fail(err)
	}
	if ex := res.ExceptionDetails; ex != nil {
		desc := ex.Text
		if ex.Exception != nil && ex.Exception.Description != "" {
			desc = ex.Exception.Description
		}
		return nil, apperror.New(422, "javascript error: "+desc, nil)
	}
	if res.Result == nil {
		return json.RawMessage("null"), nil
	}
	if u := string(res.Result.UnserializableValue); u != "" {
		if u == "-0" {
			return json.RawMessage("-0"), nil
		}
		return json.Marshal(u)
	}
	if len(res.Result.Value) == 0 {
		return json.RawMessage("null"), nil
	}
	return res.Result.Value, nil
}

// Snapshot is the page as an indented tree with element refs.
func (s *Session) Snapshot(ctx context.Context) (string, error) {
	raw, err := s.Eval(ctx, pagescript.Snapshot)
	if err != nil {
		return "", err
	}
	return pagescript.SnapshotText(raw)
}

// Screenshot is a JPEG of the viewport.
func (s *Session) Screenshot(ctx context.Context) ([]byte, error) {
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	q := int64(shotQuality)
	return s.capture(c, page.CaptureScreenshotParams{Format: page.CaptureScreenshotFormatJpeg, Quality: &q})
}

// Point resolves a ref to the center of its element.
func (s *Session) Point(ctx context.Context, ref string) (float64, float64, error) {
	raw, err := s.Eval(ctx, pagescript.ActionPoint(ref))
	if err != nil {
		return 0, 0, err
	}
	return pagescript.ActionPointDecode(ref, raw)
}

// Focus focuses a ref's element.
func (s *Session) Focus(ctx context.Context, ref string) (bool, error) {
	raw, err := s.Eval(ctx, pagescript.Focus(ref))
	if err != nil {
		return false, err
	}
	return pagescript.FocusDecode(ref, raw)
}

// Select picks options of a <select> by value or label.
func (s *Session) Select(ctx context.Context, ref string, values []string) (string, error) {
	raw, err := s.Eval(ctx, pagescript.Select(ref, values))
	if err != nil {
		return "", err
	}
	return pagescript.SelectDecode(raw)
}

// Fill sets several fields through their native setters.
func (s *Session) Fill(ctx context.Context, fields []dservice.BrowserField) (string, error) {
	raw, err := s.Eval(ctx, pagescript.Fill(fields))
	if err != nil {
		return "", err
	}
	return pagescript.FillDecode(raw)
}

// WaitPollInterval and WaitTextBound are the page-text wait's poll
// cadence and cap; the native bridge path waits on the same values (its
// package test pins them equal).
const (
	WaitPollInterval = 250 * time.Millisecond
	WaitTextBound    = 10 * time.Second
)

// WaitText polls the page text until text appears or, gone, disappears.
func (s *Session) WaitText(ctx context.Context, text string, gone bool) error {
	expr := pagescript.WaitText(text, gone)
	deadline := time.Now().Add(WaitTextBound)
	for {
		raw, err := s.Eval(ctx, expr)
		if err != nil && s.ctx.Err() != nil {
			return s.fail(err)
		}
		var found bool
		if err == nil && json.Unmarshal(raw, &found) == nil && found != gone {
			return nil
		}
		if time.Now().After(deadline) {
			want := "appear"
			if gone {
				want = "disappear"
			}
			return fmt.Errorf("timed out waiting for %q to %s", text, want)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(WaitPollInterval):
		}
	}
}

// Console is the page's captured console.
func (s *Session) Console(ctx context.Context) (json.RawMessage, error) {
	return s.Eval(ctx, ConsoleRead)
}

// Move moves the pointer; buttons is the held-buttons mask of a drag.
func (s *Session) Move(ctx context.Context, x, y float64, buttons int) error {
	if s.Device().Touch && buttons > 0 {
		return s.Touch(ctx, "touchMove", x, y)
	}
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	_, err := chromedp.Call(c, input.DispatchMouseEvent, input.DispatchMouseEventParams{Type: input.DispatchMouseEventTypeMouseMoved, X: x, Y: y, Buttons: int64(buttons)})
	return s.fail(err)
}

// Click presses and releases a mouse button at a point; on a touch device
// it taps.
func (s *Session) Click(ctx context.Context, x, y float64, button string, count int) error {
	if s.Device().Touch {
		if err := s.Touch(ctx, "touchStart", x, y); err != nil {
			return err
		}
		return s.Touch(ctx, "touchEnd", x, y)
	}
	if err := s.Move(ctx, x, y, 0); err != nil {
		return err
	}
	if err := s.Press(ctx, x, y, button, count, true); err != nil {
		return err
	}
	return s.Press(ctx, x, y, button, count, false)
}

// Press is one half of a click, for drags.
func (s *Session) Press(ctx context.Context, x, y float64, button string, count int, down bool) error {
	if s.Device().Touch {
		phase := "touchEnd"
		if down {
			phase = "touchStart"
		}
		return s.Touch(ctx, phase, x, y)
	}
	btn := input.MouseButton(button)
	if btn == "" {
		btn = input.MouseButtonLeft
	}
	t := input.DispatchMouseEventTypeMouseReleased
	if down {
		t = input.DispatchMouseEventTypeMousePressed
	}
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	_, err := chromedp.Call(c, input.DispatchMouseEvent,
		input.DispatchMouseEventParams{Type: t, X: x, Y: y, Button: btn, ClickCount: int64(max(count, 1))})
	return s.fail(err)
}

// Touch is one touch phase at a point.
func (s *Session) Touch(ctx context.Context, phase string, x, y float64) error {
	t := input.DispatchTouchEventType(phase)
	points := []*input.TouchPoint{}
	switch t {
	case input.DispatchTouchEventTypeTouchStart, input.DispatchTouchEventTypeTouchMove:
		points = append(points, &input.TouchPoint{X: x, Y: y})
	case input.DispatchTouchEventTypeTouchEnd, input.DispatchTouchEventTypeTouchCancel:
	default:
		return fmt.Errorf("invalid touch phase %q", phase)
	}
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	_, err := chromedp.Call(c, input.DispatchTouchEvent, input.DispatchTouchEventParams{Type: t, TouchPoints: points})
	return s.fail(err)
}

// FocusedEditable reports whether the focused element takes text.
func (s *Session) FocusedEditable(ctx context.Context) (bool, error) {
	raw, err := s.Eval(ctx, `(() => { let e = document.activeElement; while (e && e.shadowRoot && e.shadowRoot.activeElement) e = e.shadowRoot.activeElement; if (!e) return false; if (e.isContentEditable) return true; if (e.disabled || e.readOnly) return false; if (e.tagName === 'TEXTAREA') return true; return e.tagName === 'INPUT' && !['button','checkbox','color','file','hidden','image','radio','range','reset','submit'].includes(e.type); })()`)
	if err != nil {
		return false, err
	}
	var editable bool
	err = json.Unmarshal(raw, &editable)
	return editable, err
}

// Type inserts text into the focused element.
func (s *Session) Type(ctx context.Context, text string) error {
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	_, err := chromedp.Call(c, input.InsertText, input.InsertTextParams{Text: text})
	return s.fail(err)
}

// Key presses one key by its DOM name, with a CDP modifier mask.
func (s *Session) Key(ctx context.Context, name string, modifiers int) error {
	r, err := keyRune(name)
	if err != nil {
		return err
	}
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	for _, p := range kb.Encode(r) {
		p.Modifiers |= int64(modifiers)
		if _, err := chromedp.Call(c, input.DispatchKeyEvent, *p); err != nil {
			return s.fail(err)
		}
	}
	return nil
}

// Scroll turns the wheel at a point.
func (s *Session) Scroll(ctx context.Context, x, y, dx, dy float64) error {
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	// Chromium wants both deltas on every wheel event, and the typed
	// params drop zero values — so the raw call carries them.
	params := struct {
		Type   input.DispatchMouseEventType `json:"type"`
		X      float64                      `json:"x"`
		Y      float64                      `json:"y"`
		DeltaX float64                      `json:"deltaX"`
		DeltaY float64                      `json:"deltaY"`
	}{Type: input.DispatchMouseEventTypeMouseWheel, X: x, Y: y, DeltaX: dx, DeltaY: dy}
	// On an ended tab s.call hands back a plain cancelled context with no
	// chromedp target; that answers "session ended" rather than
	// dereferencing a nil target.
	cc := chromedp.FromContext(c)
	if cc == nil || cc.Target == nil {
		return s.fail(context.Canceled)
	}
	return s.fail(cc.Target.Call(c, "Input.dispatchMouseEvent", params, nil))
}

// Watch streams frames to one viewer. The screencast runs while anyone
// watches.
func (s *Session) Watch(ctx context.Context) <-chan dservice.BrowserFrame {
	ch := make(chan dservice.BrowserFrame, watcherBuffer)
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		close(ch)
		return ch
	}
	s.watchers[ch] = struct{}{}
	first := len(s.watchers) == 1
	st := s.stateLocked()
	ch <- dservice.BrowserFrame{State: &st}
	detach := s.detach
	s.mu.Unlock()
	// A still page sends no screencast frame, so every viewer starts from
	// a screenshot. It may take firstShotWait, so nothing waits for it.
	go func() {
		c, cancel := context.WithTimeout(ctx, firstShotWait)
		defer cancel()
		shot, err := s.Screenshot(c)
		if err != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, watching := s.watchers[ch]; !watching {
			return
		}
		select {
		case ch <- dservice.BrowserFrame{JPEG: shot}:
		default:
		}
	}()
	if first {
		s.startCast()
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-s.ctx.Done():
		case <-detach:
		}
		s.mu.Lock()
		delete(s.watchers, ch)
		last := len(s.watchers) == 0
		stop := s.castStop
		if last {
			s.castStop = nil
		}
		s.mu.Unlock()
		if last && stop != nil {
			stop()
		}
		close(ch)
	}()
	return ch
}

func (s *Session) broadcast(f dservice.BrowserFrame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.broadcastLocked(f)
}

// broadcastLocked sends f to every watcher; the caller holds s.mu. A full
// state queue drops its oldest frame for the new state — viewers never
// need a stale snapshot — while a full JPEG queue just skips a frame.
func (s *Session) broadcastLocked(f dservice.BrowserFrame) {
	for ch := range s.watchers {
		select {
		case ch <- f:
		default:
			if f.State == nil {
				continue // a slow viewer skips JPEGs
			}
			// Retain the new state by making room if the reader hasn't
			// already done so.
			select {
			case <-ch:
			default:
			}
			ch <- f
		}
	}
}

// zoomShotWait bounds the screenshot that stands in for a screencast frame.
const zoomShotWait = 4 * time.Second

// startCast runs the screencast until castStop.
func (s *Session) startCast() {
	ctx, stop := context.WithCancel(s.ctx)
	s.mu.Lock()
	s.castStop = stop
	s.mu.Unlock()
	frames := chromedp.Events(ctx, page.ScreencastFrame)
	q := int64(castQuality)
	if _, err := chromedp.Call(ctx, page.StartScreencast, page.StartScreencastParams{
		Format: page.StartScreencastFormat("jpeg"), Quality: &q, EveryNthFrame: 1}); err != nil {
		s.log.Warn("browser screencast did not start", "error", err)
		stop()
		return
	}
	go func() {
		defer func() {
			c, cancel := context.WithTimeout(s.ctx, 2*time.Second)
			_, _ = chromedp.Call(c, page.StopScreencast, cdp.Empty{})
			cancel()
		}()
		// Screencast frames are one pixel per CSS px, too coarse for a page
		// zoomed in: there a frame only says the page changed, and the
		// picture is a screenshot. Taking one may bring the same frame again,
		// or one whose text is drawn a little differently; that one costs
		// another screenshot, but the picture viewers already have is not
		// sent twice.
		var last, shown []byte
		for ev, err := range frames {
			if err != nil || ctx.Err() != nil {
				return
			}
			picture := ev.Data
			if s.Device().Zoom > 100 {
				same := bytes.Equal(ev.Data, last)
				last = ev.Data
				if same {
					picture = nil
				} else {
					c, cancel := context.WithTimeout(ctx, zoomShotWait)
					shot, err := s.Screenshot(c)
					cancel()
					if err != nil {
						last = nil // the next frame tries again
					}
					picture = shot
					if bytes.Equal(shot, shown) {
						picture = nil
					}
					shown = shot
				}
			} else {
				shown = nil
			}
			_, _ = chromedp.Call(ctx, page.ScreencastFrameAck, page.ScreencastFrameAckParams{SessionID: ev.SessionID})
			if picture != nil {
				s.broadcast(dservice.BrowserFrame{JPEG: picture})
			}
		}
	}()
}

// titleBinding is the CDP binding the title tap reports to.
const titleBinding = "__nusaReportTitle"

// watchTitles follows the page's URL and title as the in-page tap reports them.
// It runs for the tab's whole life, so a background tab's title reaches the
// thread's tab list.
func (s *Session) watchTitles() {
	for ev, err := range chromedp.Events(s.ctx, cdpruntime.BindingCalled) {
		if err != nil {
			return
		}
		if ev.Name != titleBinding {
			continue
		}
		var p struct{ URL, Title string }
		if json.Unmarshal([]byte(ev.Payload), &p) != nil {
			continue
		}
		s.setPage(p.URL, p.Title)
		// A site that changes its title on its own, a chat with a new
		// message, often changes its icon too. One waiting lookup reads
		// whatever changed until it starts.
		if s.iconWaiting.CompareAndSwap(false, true) {
			go s.refreshIcon(false)
		}
	}
}

// loginBinding is the CDP binding the login tap reports to.
const loginBinding = "__nusaReportLogin"

// watchLogins hands logins the page submits to the handler. Focus pings
// from the tap carry no login and are dropped.
func (s *Session) watchLogins(handler func() func(dservice.BrowserLoginCapture)) {
	for ev, err := range chromedp.Events(s.ctx, cdpruntime.BindingCalled) {
		if err != nil {
			return
		}
		if ev.Name != loginBinding {
			continue
		}
		var p struct {
			Kind     string `json:"kind"`
			Origin   string `json:"origin"`
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if json.Unmarshal([]byte(ev.Payload), &p) != nil || p.Kind != "" || p.Password == "" {
			continue
		}
		if fn := handler(); fn != nil {
			fn(dservice.BrowserLoginCapture{ConversationID: s.id, Profile: s.profile, Origin: p.Origin, Username: p.Username, Password: p.Password})
		}
	}
}

// SetLoginOffer shows or clears the save-login question.
func (s *Session) SetLoginOffer(offer *dservice.BrowserLoginOffer) {
	s.mu.Lock()
	s.offer = offer
	s.mu.Unlock()
	s.changed()
}

// fillLoginJS runs on document with the login as arguments, so the
// password never appears in script source.
const fillLoginJS = `function(origin, user, pass, replace) {
  if (location.origin !== origin) return 'other-origin';
  const target = window.__nusaLoginTarget;
  const scope = target && target.isConnected ? (target.form || document) : document;
  const pw = [...scope.querySelectorAll('input[type=password]')].find(i => !i.disabled && !i.readOnly);
  if (!pw) return 'no-field';
  if (!replace && pw.value && pw.value !== pass) return 'no-field';
  const put = (el, v) => { const d = Object.getOwnPropertyDescriptor(el.constructor.prototype, 'value'); d.set.call(el, v); el.dispatchEvent(new Event('input', {bubbles: true})); el.dispatchEvent(new Event('change', {bubbles: true})); };
  const form = pw.form || scope;
  const u = form.querySelector('input[type=email],input[name*=user i],input[name*=email i],input[name*=login i],input[autocomplete*=username i]')
    || [...form.querySelectorAll('input[type=text],input:not([type])')].find(i => !i.disabled && !i.readOnly);
  if (!replace && u && u.value && u.value !== user) return 'no-field';
  if (u && (replace || !u.value)) put(u, user);
  if (replace || !pw.value) put(pw, pass);
  return 'filled';
}`

// FillLogin fills the login form for origin.
func (s *Session) FillLogin(ctx context.Context, origin, username, password string, replace bool) (bool, error) {
	c, cancel := s.call(ctx, callWait)
	defer cancel()
	doc, err := chromedp.Call(c, cdpruntime.Evaluate, cdpruntime.EvaluateParams{Expression: "document"})
	if err != nil {
		return false, s.fail(err)
	}
	if doc.Result == nil || doc.Result.ObjectID == "" {
		return false, errors.New("the page has no document")
	}
	defer func() {
		_, _ = chromedp.Call(c, cdpruntime.ReleaseObject, cdpruntime.ReleaseObjectParams{ObjectID: doc.Result.ObjectID})
	}()
	var args []*cdpruntime.CallArgument
	for _, v := range []any{origin, username, password, replace} {
		raw, _ := json.Marshal(v)
		args = append(args, &cdpruntime.CallArgument{Value: raw})
	}
	res, err := chromedp.Call(c, cdpruntime.CallFunctionOn, cdpruntime.CallFunctionOnParams{
		FunctionDeclaration: fillLoginJS, ObjectID: doc.Result.ObjectID, Arguments: args, ReturnByValue: new(true)})
	if err != nil {
		return false, s.fail(err)
	}
	if res.Result == nil || res.ExceptionDetails != nil {
		return false, errors.New("the login form could not be filled")
	}
	return string(res.Result.Value) == `"filled"`, nil
}
