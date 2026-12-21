package appbrowser

// Native session recording (ticket #320, P3b): the chromedp capture's
// native mirror. One recording per room feeds the shared a.live writer;
// every live native tab is its own capture bundle — a recording-gated
// init-script tap drained by a live evaluate, the bridge's net and nav
// rings under private cursors, and the same Recorder writes the
// chromedp path makes. There is no __nusaRecPush binding and no
// download capture on native; both are documented differences.
//
// Cursor rule: a tab's net/nav cursors start at the ring tip taken when
// the tab syncs — a discard drain, never a backfill of history that
// predates the recording. The NetLog read keeps its own cursor on the
// same rings; recording cursors are private so a network_log read can
// never starve network.jsonl (chromedp feeds both sinks from one CDP
// stream independently — two cursors are the same independence).

import (
	"context"
	"errors"
	"sync"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// nativeRecNetPendingCap bounds the per-tab pending-request table —
// the native mirror of recNetPendingCap in service/browser/recording.go.
const nativeRecNetPendingCap = 1024

// nativeRecDrainLimit is the per-call ring drain page; the bridge caps
// limit at 500.
const nativeRecDrainLimit = 500

// nativeRecTab is one tab's capture state inside a recording epoch.
type nativeRecTab struct {
	// tapID is the identifier the recording tap's init script answered;
	// "" until the install lands.
	tapID string
	// navAfter/netAfter are the private ring cursors — deliberately not
	// the NetLog read's netDrained, which must keep its own position.
	navAfter int64
	netAfter int64
	// netPend is the pending-request bookkeeping behind network.jsonl.
	netPend map[string]*nativeRecNetReq
	// synced reports the tap installed, both cursors initialized at the
	// ring tips, and the tab's current-page navigate written.
	synced bool
}

// cancelNativeRecLocked stops the room's capture loop when the room's
// native state is torn down — lease swap, release, room delete, tab
// sweep. The writer stays live like a chromedp session's recorder does
// when its tab dies: StopRecording or the repository's purge/interrupt
// still finalizes it. Callers hold a.mu.
func cancelNativeRecLocked(r *nativeRoom) {
	if r == nil || r.rec == nil {
		return
	}
	r.rec.cancel()
	r.rec = nil
}

// nativeRecNetReq is the pending-request bookkeeping behind
// network.jsonl — the native mirror of recNetReq in
// service/browser/recording.go minus the CDP-only fields (documentUrl,
// initiatorUrl, frameId) the bridge never sees.
type nativeRecNetReq struct {
	method       string
	url          string
	resourceType string
	ts           float64 // the request event's wall-clock ms
}

// nativeRecording is the room's live recording epoch: the writer every
// tab feeds, the per-tab capture state, and the loop's cancel. rec.mu
// serializes every cursor/tap mutation — the drain loop, an arm-time
// attach, and stop's final flush all run under it.
type nativeRecording struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	writer drepo.RecordingWriter
	tabs   map[string]*nativeRecTab
}

// nativeStartRecording is StartRecording on the native bridge: the same
// preconditions and texts as the chromedp path, the session label
// convID+"/native" with profile "native" (decision 9), the tap installed
// on every live tab, and one capture loop per room.
func (a *App) nativeStartRecording(ctx context.Context, convID, env string, nb dservice.NativeBrowser) (drepo.RecordingMeta, error) {
	if a.recordings == nil {
		return drepo.RecordingMeta{}, apperror.New(503, "recordings are not available", nil)
	}
	a.mu.Lock()
	if w := a.live[convID]; w != nil {
		a.mu.Unlock()
		return w.Meta(), apperror.New(409, "a recording is already running in this thread", nil)
	}
	r := a.nativeRoomLocked(convID)
	device := r.device
	a.mu.Unlock()

	s, err := a.scripts()
	if err != nil || s.RecordingTap == "" || s.RecordingDrain == "" {
		return drepo.RecordingMeta{}, errors.New("the native page scripts are not wired")
	}
	tabs, _, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return drepo.RecordingMeta{}, err
	}
	if len(tabs) == 0 {
		return drepo.RecordingMeta{}, errNativeNoTab
	}
	w, err := a.recordings.Start(convID+"/native", convID, "native", env, func(text string) string { return a.Mask(convID, text) })
	if err != nil {
		return drepo.RecordingMeta{}, err
	}
	recCtx, cancel := context.WithCancel(context.Background())
	rec := &nativeRecording{
		ctx: recCtx, cancel: cancel, done: make(chan struct{}),
		writer: w, tabs: map[string]*nativeRecTab{},
	}
	a.mu.Lock()
	a.live[convID] = w
	r.rec = rec
	a.mu.Unlock()

	// The epoch's opening events mirror Session.Record: one viewport for
	// the room's device, then each live tab syncs eagerly — tap install,
	// cursors at the ring tips, its current page as a navigate — so the
	// cursor boundary is the recording's start, not the first loop tick.
	// A tab whose sync fails stays unsynced for the loop to retry.
	w.Append("system", "viewport", map[string]any{
		"width": device.Width, "height": device.Height, "dpr": device.DPR, "mobile": device.Mobile,
	})
	rec.mu.Lock()
	for _, tab := range tabs {
		rt := &nativeRecTab{}
		rec.tabs[tab.ID] = rt
		a.nativeRecSyncTab(ctx, convID, tab, nb, rec, rt)
	}
	rec.mu.Unlock()

	tick := a.recTick
	if tick <= 0 {
		tick = dservice.RecordingDrainInterval
	}
	go a.nativeRecLoop(convID, nb, rec, tick)
	return w.Meta(), nil
}

// nativeRecLoop is the room's one capture loop — the native mirror of
// the chromedp session's recDrainLoop plus its CDP watchers folded into
// a tick. It ends on stop's cancel or on the writer finishing underneath
// it (purge, interrupt); only the writer-finished case cleans up itself,
// because a cancelled epoch's owner does the untap and finalize.
func (a *App) nativeRecLoop(convID string, nb dservice.NativeBrowser, rec *nativeRecording, tick time.Duration) {
	defer close(rec.done)
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-rec.ctx.Done():
			return
		case <-rec.writer.Done():
			a.nativeRecCleanup(convID, rec)
			return
		case <-ticker.C:
			a.nativeRecSweep(rec.ctx, convID, nb, rec)
		}
	}
}

// nativeRecCleanup ends an epoch the writer finished underneath Core —
// purge or interrupt — best-effort: taps off, live map and room state
// cleared when they still name this epoch.
func (a *App) nativeRecCleanup(convID string, rec *nativeRecording) {
	untapCtx, untapCancel := context.WithTimeout(context.Background(), nativeCloseWait)
	if nb, ok := a.nativeLive(); ok {
		a.nativeRecUntap(untapCtx, convID, nb, rec)
	}
	untapCancel()
	a.mu.Lock()
	if a.live[convID] == rec.writer {
		delete(a.live, convID)
	}
	if r := a.nativeRooms[convID]; r != nil && r.rec == rec {
		r.rec = nil
	}
	a.mu.Unlock()
}

// nativeArmRecording attaches a freshly armed tab to the room's live
// recording, when one runs — the tap lands at arm time so the tab's
// first document can carry it. Best-effort: a failure leaves the tab
// unsynced and the loop retries, never failing the tab's open.
func (a *App) nativeArmRecording(ctx context.Context, convID, tabID string, nb dservice.NativeBrowser) {
	a.mu.Lock()
	var rec *nativeRecording
	if r := a.nativeRooms[convID]; r != nil {
		rec = r.rec
	}
	a.mu.Unlock()
	if rec == nil {
		return
	}
	state, err := nb.State(ctx, convID, tabID)
	if err != nil {
		return
	}
	page := state.Page
	rec.mu.Lock()
	defer rec.mu.Unlock()
	rt := rec.tabs[tabID]
	if rt == nil {
		rt = &nativeRecTab{}
		rec.tabs[tabID] = rt
	}
	if rt.synced {
		return
	}
	a.nativeRecSyncTab(rec.ctx, convID, dservice.NativeBrowserTab{ID: tabID, Page: page}, nb, rec, rt)
}

// nativeRecSweep is one capture pass: refresh the room's live tab set,
// sync tabs that joined or never finished, then drain every synced tab.
// It is the loop's tick body and stop's final flush — same code path,
// so the flush cannot diverge from what the loop would have done.
func (a *App) nativeRecSweep(ctx context.Context, convID string, nb dservice.NativeBrowser, rec *nativeRecording) {
	tabs, err := nb.List(ctx, convID)
	if err != nil {
		return // a dead bridge retries next tick; the epoch ends on cancel or writer Done
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	live := make(map[string]dservice.NativeBrowserTab, len(tabs))
	for _, t := range tabs {
		live[t.ID] = t
		if rec.tabs[t.ID] == nil {
			rec.tabs[t.ID] = &nativeRecTab{}
		}
	}
	for id := range rec.tabs {
		if _, ok := live[id]; !ok {
			delete(rec.tabs, id) // the tab died; its ring and tap died with it
		}
	}
	for _, t := range tabs {
		rt := rec.tabs[t.ID]
		if rt == nil {
			continue
		}
		if !rt.synced {
			a.nativeRecSyncTab(ctx, convID, t, nb, rec, rt)
			continue
		}
		a.nativeRecDrainTab(ctx, convID, t.ID, nb, rec, rt)
	}
}

// nativeRecSyncTab brings one tab into the epoch: install the tap as a
// document-start script (runImmediately false — the recording-gated
// install decision), initialize both ring cursors at their tips by
// discard-draining, and write the tab's current page as its navigate
// event — the per-tab half of Session.Record's opening writes.
func (a *App) nativeRecSyncTab(ctx context.Context, convID string, tab dservice.NativeBrowserTab, nb dservice.NativeBrowser, rec *nativeRecording, rt *nativeRecTab) {
	s, err := a.scripts()
	if err != nil || s.RecordingTap == "" {
		return
	}
	if rt.tapID == "" {
		id, err := nb.AddInitScript(ctx, convID, tab.ID, s.RecordingTap, false)
		if err != nil {
			return // retried next sweep
		}
		rt.tapID = id
	}
	if !a.nativeRecCursorInit(ctx, convID, tab.ID, nb, rt) {
		return
	}
	rec.writer.Append("browser", "navigate", map[string]any{"url": tab.Page.URL, "title": tab.Page.Title})
	rt.synced = true
}

// nativeRecCursorInit discard-drains both rings to their tips so the
// recording sees only events that land after the sync — never the
// tab's pre-epoch history. False means a drain failed; the tab retries.
func (a *App) nativeRecCursorInit(ctx context.Context, convID, tabID string, nb dservice.NativeBrowser, rt *nativeRecTab) bool {
	for {
		events, last, _, err := nb.NetDrain(ctx, convID, tabID, rt.netAfter, nativeRecDrainLimit)
		if err != nil {
			return false
		}
		rt.netAfter = last
		if len(events) < nativeRecDrainLimit {
			break
		}
	}
	for {
		d, err := nb.NavDrain(ctx, convID, tabID, rt.navAfter, nativeRecDrainLimit)
		if err != nil {
			return false
		}
		rt.navAfter = d.Last
		if len(d.Events) < nativeRecDrainLimit {
			break
		}
	}
	return true
}

// nativeRecDrainTab is one tab's capture pass — the chromedp capture's
// three sources folded into a tick: navigations from the nav ring,
// network lines from the net ring, and the in-page tap drain through a
// live evaluate. Each source fails independently, like the chromedp
// watchers do.
func (a *App) nativeRecDrainTab(ctx context.Context, convID, tabID string, nb dservice.NativeBrowser, rec *nativeRecording, rt *nativeRecTab) {
	// Navigations: each becomes the same event watchNav writes for
	// frameNavigated — {"url"} only; the bridge's title is provisional
	// at commit, so it is not written.
	for {
		d, err := nb.NavDrain(ctx, convID, tabID, rt.navAfter, nativeRecDrainLimit)
		if err != nil {
			break
		}
		for _, ev := range d.Events {
			rec.writer.Append("browser", "navigate", map[string]any{"url": ev.URL})
		}
		rt.navAfter = d.Last
		if len(d.Events) < nativeRecDrainLimit {
			break
		}
	}
	// Network: the private cursor drains the shared ring into
	// network.jsonl lines and network_error events.
	if rt.netPend == nil {
		rt.netPend = map[string]*nativeRecNetReq{}
	}
	for {
		events, last, _, err := nb.NetDrain(ctx, convID, tabID, rt.netAfter, nativeRecDrainLimit)
		if err != nil {
			break
		}
		for _, ev := range events {
			line, netErr := nativeRecNetEvent(rt.netPend, ev)
			rec.writer.AppendNet(line)
			if netErr != nil {
				rec.writer.Append("browser", "network_error", netErr)
			}
		}
		rt.netAfter = last
		if len(events) < nativeRecDrainLimit {
			break
		}
	}
	// The in-page tap: a live evaluate so the drain answers while the
	// tab loads — read-only, the one program allowed through the gate.
	s, err := a.scripts()
	if err != nil || s.RecordingDrain == "" {
		return
	}
	raw, err := a.nativeEvalLive(ctx, convID, tabID, s.RecordingDrain, nb)
	if err != nil || len(raw) == 0 {
		return
	}
	rec.writer.AppendDOMBatch(raw)
}

// nativeRecUntap removes the recording tap from every tab the epoch
// armed — best-effort, bounded, and safe to repeat (an identifier the
// tab does not hold answers removed=false).
func (a *App) nativeRecUntap(ctx context.Context, convID string, nb dservice.NativeBrowser, rec *nativeRecording) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for tabID, rt := range rec.tabs {
		if rt.tapID == "" {
			continue
		}
		_, _ = nb.RemoveInitScript(ctx, convID, tabID, rt.tapID)
		rt.tapID = ""
	}
}

// nativeStopRecording ends the room's epoch on the native bridge —
// called from StopRecording after liveRecording answered the writer:
// cancel the loop, one final flush of every tab, taps off, then the
// repository finalize. The loop is dead before the flush runs, so no
// drain races it.
func (a *App) nativeStopRecording(convID string, w drepo.RecordingWriter, nb dservice.NativeBrowser) (drepo.RecordingMeta, error) {
	a.mu.Lock()
	var rec *nativeRecording
	if r := a.nativeRooms[convID]; r != nil {
		rec = r.rec
	}
	a.mu.Unlock()
	if rec != nil {
		rec.cancel()
		<-rec.done
	}
	if rec != nil {
		flushCtx, flushCancel := context.WithTimeout(context.Background(), nativeCloseWait)
		a.nativeRecSweep(flushCtx, convID, nb, rec)
		a.nativeRecUntap(flushCtx, convID, nb, rec)
		flushCancel()
	}
	meta, err := w.Stop()
	a.mu.Lock()
	if a.live[convID] == w {
		delete(a.live, convID)
	}
	if r := a.nativeRooms[convID]; r != nil && r.rec == rec {
		r.rec = nil
	}
	a.mu.Unlock()
	if meta == nil {
		return drepo.RecordingMeta{}, err
	}
	return *meta, err
}

// nativeRecNetEvent maps one drained bridge network event onto the
// recording writes it produces — the native mirror of recCapture's
// onRequest/onResponse/onFinished/onFailed in
// infrastructure/service/browser/recording.go, kept as a pure function
// so the mapping table is testable without a loop. It returns the
// network.jsonl line and, for a >=400 response or a non-canceled
// failure, the network_error event data (nil otherwise). pend is the
// tab's pending-request table and is mutated exactly like cap.pending.
//
// Fields chromedp writes that the bridge cannot see stay absent:
// documentUrl, initiatorUrl, frameId, ttfbMs, encodedDataLength, and
// the redirect stage entirely (the bridge's ring has no redirect kind —
// a redirect hop surfaces as another request event on the same id).
func nativeRecNetEvent(pend map[string]*nativeRecNetReq, ev dservice.NativeNetEvent) (map[string]any, map[string]any) {
	switch ev.Kind {
	case "request":
		// A redirected request reuses the id: the pending entry is
		// replaced like cap.pending's, minus the redirect line chromedp
		// writes from redirectResponse — the bridge drops that detail.
		if len(pend) >= nativeRecNetPendingCap {
			for id := range pend {
				delete(pend, id)
				break
			}
		}
		pend[ev.RequestID] = &nativeRecNetReq{
			method: ev.Method, url: ev.URL, resourceType: ev.ResourceType, ts: ev.Time,
		}
		return map[string]any{
			"stage": "request", "requestId": ev.RequestID, "method": ev.Method,
			"url": ev.URL, "type": ev.ResourceType, "ts": int64(ev.Time),
		}, nil
	case "response":
		req := pend[ev.RequestID]
		u := ev.URL
		if u == "" && req != nil {
			u = req.url
		}
		line := map[string]any{
			"stage": "response", "requestId": ev.RequestID, "type": ev.ResourceType,
			"ts": int64(ev.Time), "status": ev.Status, "mimeType": ev.MimeType, "url": u,
		}
		if req != nil {
			line["method"] = req.method
		}
		if ev.Status >= 400 {
			e := map[string]any{"url": u, "status": ev.Status, "resourceType": ev.ResourceType}
			if req != nil {
				e["method"] = req.method
			}
			return line, e
		}
		return line, nil
	case "finished", "failed":
		req := pend[ev.RequestID]
		delete(pend, ev.RequestID)
		line := map[string]any{"stage": ev.Kind, "requestId": ev.RequestID}
		if ev.Kind == "failed" {
			line["errorText"] = ev.ErrorText
			line["canceled"] = ev.Canceled
		}
		if req != nil {
			line["method"], line["url"], line["type"] = req.method, req.url, req.resourceType
			if req.ts != 0 {
				line["durationMs"] = int64(ev.Time - req.ts)
			}
		}
		line["ts"] = int64(ev.Time)
		if ev.Kind == "failed" && !ev.Canceled {
			// The failed event carries no resource type; the pending
			// request's is the closest the bridge gives.
			rt := ""
			e := map[string]any{"error": ev.ErrorText}
			if req != nil {
				rt = req.resourceType
				e["method"], e["url"] = req.method, req.url
				if req.ts != 0 {
					e["durationMs"] = int64(ev.Time - req.ts)
				}
			}
			e["resourceType"] = rt
			return line, e
		}
		return line, nil
	}
	return nil, nil
}
