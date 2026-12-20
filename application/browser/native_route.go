package appbrowser

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The desktop-native Fetch routes: the room keeps the same rule list
// the chromedp session does, every live tab arms the bridge's Fetch
// domain, and one pump goroutine per armed tab long-polls pauses into
// the room's disposition pool. Every decision — validation, matching,
// times, header ops, fulfill/fail/continue/continueResponse — is the
// domain's; this file only sequences bridge calls.

// nativeFetchWaitMs is the pump's long-poll slice: the bridge holds a
// fetch_wait up to timeoutMs, so 1000 ms is both the pause latency floor
// and the cancellation granularity.
const nativeFetchWaitMs = 1000

// nativeRouteDeadline is the per-disposition budget on the native path.
// The bridge continues an unanswered pause at 10 s, so Core answers
// inside min(RouteDispositionTimeout, 8 s) — 8 s here — leaving the
// round trip margin the chromedp path does not need. Tests inject a
// shorter one through App.routeDeadline.
const nativeRouteDeadline = min(dservice.RouteDispositionTimeout, 8*time.Second)

// nativeRouteTab is one tab's Fetch arming and pump handle.
type nativeRouteTab struct {
	armed    bool
	response bool
	cancel   context.CancelFunc
}

// nativeRoute is Route on the native bridge: validate and store the
// rule, sync every live tab's interception, and report the rule state —
// the same result shape the chromedp path returns.
func (a *App) nativeRoute(ctx context.Context, convID string, rule dservice.BrowserRouteRule, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	entry, err := dservice.NewRouteEntry(rule)
	if err != nil {
		return Result{}, invalid(err)
	}
	entry.ID = "rt_" + strings.ToLower(rand.Text()[:10])
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	if len(r.routes) >= dservice.RouteRuleCap {
		a.mu.Unlock()
		return Result{}, invalid(fmt.Errorf("%w: at most %d rules per session", dservice.ErrRouteInvalid, dservice.RouteRuleCap))
	}
	r.routes = append(r.routes, entry)
	a.mu.Unlock()
	if err := a.nativeRouteSync(ctx, convID, nb); err != nil {
		a.mu.Lock()
		r := a.nativeRoomLocked(convID)
		r.routes = removeNativeRoute(r.routes, entry.ID)
		a.mu.Unlock()
		_ = a.nativeRouteSync(ctx, convID, nb)
		return Result{}, err
	}
	return Result{Page: cur.Page, Text: jsonText(map[string]any{"rule": entry.State()})}, nil
}

// nativeRoutes is Routes on the native bridge: the room's rule list
// plus its WebSocket rules and init scripts, in the chromedp shape.
func (a *App) nativeRoutes(ctx context.Context, convID string, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	rules := make([]dservice.BrowserRouteState, 0, len(r.routes))
	for _, e := range r.routes {
		rules = append(rules, e.State())
	}
	ws := make([]dservice.BrowserWSRouteState, 0, len(r.wsRoutes))
	for _, w := range r.wsRoutes {
		ws = append(ws, w.State)
	}
	scripts := make([]dservice.BrowserInitScript, 0, len(r.initScripts))
	for _, s := range r.initScripts {
		scripts = append(scripts, dservice.BrowserInitScript{ID: s.ID, Source: s.Source})
	}
	a.mu.Unlock()
	return Result{Page: cur.Page, Text: jsonText(map[string]any{
		"rules": rules, "webSocketRules": ws, "initScripts": scripts,
	})}, nil
}

// nativeClearRoutes is ClearRoutes on the native bridge: drop one rule
// or all of them, re-sync interception, and report the same shape.
func (a *App) nativeClearRoutes(ctx context.Context, convID, id string, nb dservice.NativeBrowser) (Result, error) {
	_, cur, err := a.nativeTabs(ctx, convID, nb)
	if err != nil {
		return Result{}, err
	}
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	before := len(r.routes)
	if id == "" {
		r.routes = nil
	} else {
		r.routes = removeNativeRoute(r.routes, id)
	}
	cleared := before - len(r.routes)
	a.mu.Unlock()
	// The sync runs even when nothing matched, as the chromedp path
	// does, so a half-armed tab cannot keep intercepting.
	if err := a.nativeRouteSync(ctx, convID, nb); err != nil {
		return Result{}, err
	}
	a.mu.Lock()
	r = a.nativeRoomLocked(convID)
	rules := make([]dservice.BrowserRouteState, 0, len(r.routes))
	for _, e := range r.routes {
		rules = append(rules, e.State())
	}
	a.mu.Unlock()
	return Result{Page: cur.Page, Text: jsonText(map[string]any{
		"cleared": cleared, "rules": rules,
	})}, nil
}

// removeNativeRoute drops every rule with id, preserving order — the
// chromedp session's removeRoute.
func removeNativeRoute(rules []*dservice.RouteEntry, id string) []*dservice.RouteEntry {
	out := rules[:0]
	for _, r := range rules {
		if r.ID != id {
			out = append(out, r)
		}
	}
	return out
}

// nativeRouteSync brings every remembered live tab's Fetch arming in
// line with the room's rules. A tab the bridge reports gone leaves the
// remembered set and does not fail the sync; any other failure is
// returned after the remaining tabs were tried. routeSyncMu spans the
// whole sweep — the chromedp routeMu role — so concurrent route calls
// cannot interleave one tab's enable and disable.
func (a *App) nativeRouteSync(ctx context.Context, convID string, nb dservice.NativeBrowser) error {
	a.routeSyncMu.Lock()
	defer a.routeSyncMu.Unlock()
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	tabs := append([]dservice.NativeBrowserTab(nil), r.tabs...)
	a.mu.Unlock()
	var firstErr error
	for _, tab := range tabs {
		if err := a.nativeSyncTabFetchLocked(ctx, convID, tab.ID, nb); err != nil {
			if errors.Is(err, dservice.ErrTabNotFound) {
				a.forgetNativeTab(convID, tab.ID)
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// nativeSyncTabFetch is syncFetchLocked for one tab, called from
// nativeArmTab: it takes routeSyncMu so a tab armed at open cannot
// interleave with a room-wide sync.
func (a *App) nativeSyncTabFetch(ctx context.Context, convID, tabID string, nb dservice.NativeBrowser) error {
	a.routeSyncMu.Lock()
	defer a.routeSyncMu.Unlock()
	return a.nativeSyncTabFetchLocked(ctx, convID, tabID, nb)
}

// nativeSyncTabFetchLocked is the per-tab arm/disarm itself; callers
// hold routeSyncMu.
func (a *App) nativeSyncTabFetchLocked(ctx context.Context, convID, tabID string, nb dservice.NativeBrowser) error {
	a.mu.Lock()
	r := a.nativeRoomLocked(convID)
	want, response := dservice.NeedsFetch(r.routes, r.profileRules)
	var st *nativeRouteTab
	if r.routeTabs != nil {
		st = r.routeTabs[tabID]
	}
	need := ""
	switch {
	case want && (st == nil || !st.armed || st.response != response):
		need = "enable"
	case !want && st != nil && st.armed:
		need = "disable"
	}
	a.mu.Unlock()
	if need == "" {
		return nil
	}
	if need == "disable" {
		if err := nb.FetchDisable(ctx, convID, tabID); err != nil {
			return err
		}
		a.mu.Lock()
		if r := a.nativeRoomLocked(convID); r != nil {
			if st := r.routeTabs[tabID]; st != nil {
				st.armed, st.response = false, false
				if st.cancel != nil {
					st.cancel()
					st.cancel = nil
				}
			}
		}
		a.mu.Unlock()
		return nil
	}
	if err := nb.FetchEnable(ctx, convID, tabID, response); err != nil {
		return err
	}
	a.mu.Lock()
	r = a.nativeRoomLocked(convID)
	if r.routeCtx == nil {
		r.routeCtx, r.routeCancel = context.WithCancel(context.Background())
	}
	if r.routeTabs == nil {
		r.routeTabs = map[string]*nativeRouteTab{}
	}
	st = r.routeTabs[tabID]
	if st == nil {
		st = &nativeRouteTab{}
		r.routeTabs[tabID] = st
	}
	st.armed, st.response = true, response
	if st.cancel == nil {
		pctx, cancel := context.WithCancel(r.routeCtx)
		st.cancel = cancel
		go a.nativeRoutePump(pctx, r, convID, tabID, nb)
	}
	a.mu.Unlock()
	return nil
}

// cancelNativeRoutesLocked stops every route pump a room owns and drops
// the per-tab arm state; callers hold a.mu. The rule list is the
// caller's choice: room drop clears it with the room, Close keeps it
// like the WebSocket rules so the next tab re-arms.
func cancelNativeRoutesLocked(r *nativeRoom) {
	if r == nil {
		return
	}
	if r.routeCancel != nil {
		r.routeCancel()
		r.routeCancel = nil
	}
	r.routeCtx = nil
	r.routeTabs = nil
	r.routeResp = nil
}

// nativeRouteTimeout is the disposition budget: the injected test value
// or the production constant.
func (a *App) nativeRouteTimeout() time.Duration {
	if a.routeDeadline > 0 {
		return a.routeDeadline
	}
	return nativeRouteDeadline
}

// nativeRoutePendingEnter reserves one disposition slot; false means
// the room is at routePendingCap and the pause must continue unchanged.
func (a *App) nativeRoutePendingEnter(r *nativeRoom) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.routePending >= dservice.RoutePendingCap {
		return false
	}
	r.routePending++
	return true
}

func (a *App) nativeRoutePendingLeave(r *nativeRoom) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.routePending > 0 {
		r.routePending--
	}
}

// nativeRoutePump is the tab's waiter loop: long-poll the bridge for
// the oldest unanswered pause and hand each to the room's disposition
// pool. It ends on cancel, on a bridge error, and on a tab the bridge
// reports gone — the last also leaves the remembered set.
func (a *App) nativeRoutePump(ctx context.Context, r *nativeRoom, convID, tabID string, nb dservice.NativeBrowser) {
	for {
		if ctx.Err() != nil {
			return
		}
		pause, err := nb.FetchWait(ctx, convID, tabID, nativeFetchWaitMs)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, dservice.ErrTabNotFound) {
				a.forgetNativeTab(convID, tabID)
			}
			return
		}
		if pause == nil {
			continue
		}
		if !a.nativeRoutePendingEnter(r) {
			a.nativeRouteSend(ctx, convID, tabID, pause.RequestID, nb,
				dservice.NativeFetchAnswer{Action: string(dservice.RouteActionContinue)})
			continue
		}
		go a.nativeRouteWork(ctx, r, convID, tabID, pause, nb)
	}
}

// nativeRouteWork dispositions one pause: match under the room lock,
// decide with the domain, hold any delay inside the disposition
// budget, and answer through the bridge. A send failure or a spent
// budget falls back to a plain continue — a request is never left
// paused.
func (a *App) nativeRouteWork(ctx context.Context, r *nativeRoom, convID, tabID string, pause *dservice.NativeFetchPause, nb dservice.NativeBrowser) {
	defer a.nativeRoutePendingLeave(r)
	rp := nativeRoutePauseOf(pause)
	select {
	case r.routeSem <- struct{}{}:
		defer func() { <-r.routeSem }()
	case <-ctx.Done():
		return
	}
	a.mu.Lock()
	var rule *dservice.RouteEntry
	var respOps []valueobject.BrowserHeaderOp
	profileRules := r.profileRules
	if rp.ResponseStage() {
		respOps = nativeRouteTakeRespOps(r, rp)
	} else if rp.Request != nil {
		rule = dservice.MatchRoute(r.routes, *rp.Request)
	}
	a.mu.Unlock()
	decision := dservice.DecideRoute(rp, rule, profileRules, respOps)
	if !rp.ResponseStage() && len(decision.ResponseOps) > 0 {
		a.mu.Lock()
		nativeRouteStashRespOps(r, nativeRouteCDPID(pause.RequestID), decision.ResponseOps)
		a.mu.Unlock()
	}
	dctx, dcancel := context.WithTimeout(ctx, a.nativeRouteTimeout())
	defer dcancel()
	if decision.Delay > 0 {
		timer := time.NewTimer(decision.Delay)
		select {
		case <-timer.C:
		case <-dctx.Done():
			timer.Stop()
			if ctx.Err() == nil {
				a.nativeRouteDispositionFailed(r, rule, dctx.Err())
				a.nativeRouteFallback(ctx, r, convID, tabID, pause, nb, rp)
			}
			return
		case <-ctx.Done():
			timer.Stop()
			return
		}
		timer.Stop()
	}
	_, err := nb.FetchAnswer(dctx, convID, tabID, pause.RequestID, nativeRouteAnswerOf(decision))
	if err != nil && ctx.Err() == nil {
		a.nativeRouteDispositionFailed(r, rule, err)
		a.nativeRouteFallback(ctx, r, convID, tabID, pause, nb, rp)
	}
}

// nativeRouteFallback answers the pause the way an unmatched request
// continues — the same decision the chromedp path falls back to.
func (a *App) nativeRouteFallback(ctx context.Context, r *nativeRoom, convID, tabID string, pause *dservice.NativeFetchPause, nb dservice.NativeBrowser, rp dservice.RoutePause) {
	a.mu.Lock()
	profileRules := r.profileRules
	a.mu.Unlock()
	fallback := dservice.DecideRoute(rp, nil, profileRules, nil)
	a.nativeRouteSend(ctx, convID, tabID, pause.RequestID, nb, nativeRouteAnswerOf(fallback))
}

// nativeRouteDispositionFailed records the failure on the matched rule,
// like the chromedp session's noteRouteError; a cleared rule is not
// resurrected.
func (a *App) nativeRouteDispositionFailed(r *nativeRoom, rule *dservice.RouteEntry, err error) {
	if rule == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range r.routes {
		if e.ID == rule.ID {
			e.NoteError(err.Error())
			return
		}
	}
}

// nativeRouteSend is one bounded FetchAnswer; callers that must not
// propagate the result ignore it.
func (a *App) nativeRouteSend(ctx context.Context, convID, tabID, requestID string, nb dservice.NativeBrowser, answer dservice.NativeFetchAnswer) {
	actx, cancel := context.WithTimeout(ctx, a.nativeRouteTimeout())
	defer cancel()
	_, _ = nb.FetchAnswer(actx, convID, tabID, requestID, answer)
}

// nativeRoutePauseOf folds a bridge pause into the transport-free shape
// the domain decides on. The bridge always reports the request fields;
// response fields ride only at response stage.
func nativeRoutePauseOf(p *dservice.NativeFetchPause) dservice.RoutePause {
	return dservice.RoutePause{
		ID:              p.RequestID,
		Stage:           p.Stage,
		Request:         &dservice.RouteRequest{Method: p.Method, ResourceType: p.ResourceType, URL: p.URL, Headers: p.Headers},
		ResponseStatus:  p.ResponseStatus,
		ResponseHeaders: p.ResponseHeaders,
	}
}

// nativeRouteAnswerOf renders the decision as the bridge's answer
// argument set: fulfill carries status, headers, and the base64 body;
// fail the lowercase reason the client maps onto the wire enum;
// continueResponse sends response headers only when ops applied — the
// bridge pairs them with the paused status itself.
func nativeRouteAnswerOf(d dservice.RouteDecision) dservice.NativeFetchAnswer {
	answer := dservice.NativeFetchAnswer{Action: string(d.Action)}
	switch d.Action {
	case dservice.RouteActionFulfill:
		answer.Status = d.Status
		answer.Headers = nativeRouteHeaderMap(d.ResponseHeaders)
		answer.BodyBase64 = base64.StdEncoding.EncodeToString(d.Body)
	case dservice.RouteActionFail:
		answer.ErrorReason = d.ErrorReason
	case dservice.RouteActionContinueResponse:
		if d.ApplyResponse {
			answer.ResponseHeaders = nativeRouteHeaderMap(d.ResponseHeaders)
		}
	default:
		if d.URL != "" {
			answer.URL = d.URL
		}
		if d.SendHeaders {
			answer.Headers = nativeRouteHeaderMap(d.RequestHeaders)
		}
	}
	return answer
}

// nativeRouteHeaderMap folds header entries into the object shape the
// bridge's header arguments take; a repeated name keeps the last value,
// the same collapse the bridge's own object form applies.
func nativeRouteHeaderMap(entries []dservice.HeaderEntry) map[string]string {
	if len(entries) == 0 {
		return nil
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		out[e.Name] = e.Value
	}
	return out
}

// nativeRouteCDPID recovers the CDP request id inside the bridge's
// "f<seq>-<cdpId>" pause id. Request- and response-stage pauses of one
// request carry different bridge ids but the same CDP id, which is what
// correlates the response-stage ops stash. An id that does not match
// the shape returns unchanged — both stages still agree on it.
func nativeRouteCDPID(requestID string) string {
	rest, ok := strings.CutPrefix(requestID, "f")
	if !ok {
		return requestID
	}
	seq, id, ok := strings.Cut(rest, "-")
	if !ok || seq == "" {
		return requestID
	}
	for i := 0; i < len(seq); i++ {
		if seq[i] < '0' || seq[i] > '9' {
			return requestID
		}
	}
	return id
}

// nativeRouteStashRespOps holds the response-stage ops of a continued
// request until its response pauses — the chromedp respOps stash,
// including the reset at the pending cap.
func nativeRouteStashRespOps(r *nativeRoom, cdpID string, ops []valueobject.BrowserHeaderOp) {
	if len(ops) == 0 {
		return
	}
	if r.routeResp == nil {
		r.routeResp = map[string][]valueobject.BrowserHeaderOp{}
	}
	if len(r.routeResp) >= dservice.RoutePendingCap {
		r.routeResp = map[string][]valueobject.BrowserHeaderOp{}
	}
	r.routeResp[cdpID] = ops
}

// nativeRouteTakeRespOps returns and forgets the response-stage ops
// held for the pause's request.
func nativeRouteTakeRespOps(r *nativeRoom, pause dservice.RoutePause) []valueobject.BrowserHeaderOp {
	if r.routeResp == nil {
		return nil
	}
	cdpID := nativeRouteCDPID(pause.ID)
	ops := r.routeResp[cdpID]
	delete(r.routeResp, cdpID)
	return ops
}
