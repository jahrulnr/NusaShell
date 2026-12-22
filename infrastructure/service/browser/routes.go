package browser

// Network routing for the browser_use agent: Playwright-style page.route on
// top of CDP's Fetch domain. Rules are session-scoped. Fetch stays armed on
// every tab for the tab's whole life — the document-only pattern alone
// catches HTTP sign-in challenges — and widens to every request while a
// route or profile header rule needs interception, to both stages while a
// response op exists.
//
// The rule decisions — validation, matching, header ops, and the answer a
// pause gets — live in the domain (dservice.BrowserRouteRule's siblings in
// infrastructure/domain/service/browser_route.go) so the native bridge runs
// the same rules. This file keeps the session's rule list, the Fetch domain's
// armed state, and the mapping from a RouteDecision onto CDP calls.
//
// Scope and limits, stated here because they are not obvious from the API:
//   - Fetch interception covers requests the renderer makes on behalf of the
//     tab's frames. Requests served by a service worker after it is running,
//     and traffic from extensions, are not intercepted.
//   - Rules act at the request stage: that is the one that can rewrite a URL
//     or fail a request before it leaves the browser. The response stage is
//     armed only while a response header op exists (a profile header rule, or
//     a route's headerOps with response set); it changes headers, never bodies.
//   - Rewriting a cross-origin request changes the origin the response is
//     attributed to; the page's CORS checks apply to the rewrite target.
//     Fulfilling a cross-origin request needs its Access-Control-Allow-Origin
//     header set by the rule itself.
//   - Rules are first-match-wins in insertion order. A rule whose `times`
//     budget is spent stays listed but stops matching until it is cleared.

import (
	"context"
	"fmt"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Route actions, named after Playwright's route methods.
const (
	RouteFulfill  = dservice.RouteFulfill
	RouteAbort    = dservice.RouteAbort
	RouteDelay    = dservice.RouteDelay
	RouteContinue = dservice.RouteContinue
)

const (
	// The session bounds live in the domain so the native bridge reads
	// the same values: rule count, pending-response stash, the
	// disposition pool, and the per-request deadline.
	routeRuleCap            = dservice.RouteRuleCap
	routePendingCap         = dservice.RoutePendingCap
	routeConcurrency        = dservice.RouteConcurrency
	routeDispositionTimeout = dservice.RouteDispositionTimeout
)

// ErrRouteInvalid reports an invalid rule (bad pattern, action, header, or
// body). The HTTP bridge maps it to 400. The domain owns the rule; the
// sentinel is shared so errors.Is sees one identity everywhere.
var ErrRouteInvalid = dservice.ErrRouteInvalid

type RouteRule = dservice.BrowserRouteRule

type RouteState = dservice.BrowserRouteState

// AddRoute validates and registers one rule, arming interception when needed.
func (s *Session) AddRoute(in RouteRule) (RouteState, error) {
	rule, err := dservice.NewRouteEntry(in)
	if err != nil {
		return RouteState{}, err
	}
	rule.ID = newID("rt")

	s.routeMu.Lock()
	if len(s.routes) >= routeRuleCap {
		s.routeMu.Unlock()
		return RouteState{}, fmt.Errorf("%w: at most %d rules per session", ErrRouteInvalid, routeRuleCap)
	}
	s.routes = append(s.routes, rule)
	s.routeMu.Unlock()

	if err := s.armRoutes(); err != nil {
		s.routeMu.Lock()
		s.routes = removeRoute(s.routes, rule.ID)
		s.routeMu.Unlock()
		return RouteState{}, err
	}
	return rule.State(), nil
}

// ClearRoutes removes one rule by id, or every rule when id is empty, and
// reports how many were removed. Interception is re-synced afterwards, so it
// stays on while a profile header rule still needs it. The domain call runs
// under routeMu so a concurrent add cannot re-enable interception between the
// check and the disable.
func (s *Session) ClearRoutes(id string) int {
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	before := len(s.routes)
	if id == "" {
		s.routes = nil
	} else {
		s.routes = removeRoute(s.routes, id)
	}
	removed := before - len(s.routes)
	// A failed disable leaves interception on, which is safe: every paused
	// request is still released by the dispatcher.
	_ = s.syncFetchLocked()
	return removed
}

// Routes returns a snapshot of the session's rules, insertion order.
func (s *Session) Routes() []RouteState {
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	out := make([]RouteState, 0, len(s.routes))
	for _, r := range s.routes {
		out = append(out, r.State())
	}
	return out
}

func removeRoute(rules []*dservice.RouteEntry, id string) []*dservice.RouteEntry {
	out := rules[:0]
	for _, r := range rules {
		if r.ID != id {
			out = append(out, r)
		}
	}
	return out
}

// armRoutes brings the Fetch domain in line with the session's rules.
func (s *Session) armRoutes() error {
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	return s.syncFetchLocked()
}

// fetchMode is how much of the tab's traffic Fetch pauses: documents
// only — the sign-in prompt minimum — every request, or every request at
// both stages while a response op exists. fetchOff is the zero value: a
// session that never synced still arms.
type fetchMode int

const (
	fetchOff fetchMode = iota
	fetchDoc
	fetchAll
	fetchAllResponse
)

// syncFetchLocked re-arms Fetch when the needed pattern set changes.
// Interception is never disarmed: the document stage alone still catches
// HTTP sign-in challenges. The call stays under routeMu so a second add
// cannot observe a half-armed session and report success before the
// domain is actually on.
func (s *Session) syncFetchLocked() error {
	want, response := dservice.NeedsFetch(s.routes, s.identity.headers)
	mode := fetchDoc
	if want {
		mode = fetchAll
		if response {
			mode = fetchAllResponse
		}
	}
	if mode == s.fetchMode {
		return nil
	}
	ctx, cancel := context.WithTimeout(s.ctx, routeDispositionTimeout)
	defer cancel()
	params := fetch.EnableParams{HandleAuthRequests: new(true)}
	switch mode {
	case fetchDoc:
		params.Patterns = []*fetch.RequestPattern{{
			URLPattern:   "*",
			ResourceType: network.ResourceTypeDocument,
			RequestStage: fetch.RequestStageRequest,
		}}
	case fetchAllResponse:
		params.Patterns = []*fetch.RequestPattern{
			{URLPattern: "*", RequestStage: fetch.RequestStageRequest},
			{URLPattern: "*", RequestStage: fetch.RequestStageResponse},
		}
	}
	// fetchAll carries no patterns: every request pauses at the request
	// stage, and matching stays in the dispatcher.
	if _, err := chromedp.Call(ctx, fetch.Enable, params); err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	s.fetchMode = mode
	// The watchers outlive a pattern change on the same tab: a second
	// goroutine would handle every event twice.
	if !s.routeWatching {
		s.routeWatching = true
		go s.watchRoutes(s.ctx)
		go s.watchAuth(s.ctx)
	}
	return nil
}

// watchRoutes dispatches paused requests until the tab context ends. The event
// iterator must keep draining, so each disposition runs on its own goroutine
// with a bounded pool; the loop itself never calls CDP.
func (s *Session) watchRoutes(ctx context.Context) {
	tab := chromedp.FromContext(ctx).Target
	sem := make(chan struct{}, routeConcurrency)
	for ev, err := range cdp.Events[fetch.EventRequestPaused](ctx, tab, fetch.RequestPaused) {
		if err != nil {
			return
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		go func(ev fetch.EventRequestPaused) {
			defer func() { <-sem }()
			s.dispatchPaused(ctx, ev)
		}(ev)
	}
}

// routePauseOf folds a CDP pause into the transport-free shape the domain
// decides on. Request headers arrive as JSON values; they become strings
// the way the continue path always sent them.
func routePauseOf(ev fetch.EventRequestPaused) dservice.RoutePause {
	pause := dservice.RoutePause{
		ID:              string(ev.RequestID),
		ResponseStatus:  int(ev.ResponseStatusCode),
		ResponseError:   string(ev.ResponseErrorReason),
		ResponseHeaders: make([]dservice.HeaderEntry, 0, len(ev.ResponseHeaders)),
	}
	for _, h := range ev.ResponseHeaders {
		pause.ResponseHeaders = append(pause.ResponseHeaders, dservice.HeaderEntry{Name: h.Name, Value: h.Value})
	}
	if ev.Request != nil {
		headers := make(map[string]string, len(ev.Request.Headers))
		for k, v := range ev.Request.Headers {
			headers[k] = fmt.Sprint(v)
		}
		pause.Request = &dservice.RouteRequest{
			Method:       ev.Request.Method,
			ResourceType: string(ev.ResourceType),
			URL:          ev.Request.URL,
			Headers:      headers,
		}
	}
	return pause
}

// dispatchPaused resolves one paused request. A response-stage pause gets
// the response header ops. A request-stage pause gets the first matching
// route rule, or none; the profile's request header ops apply either way.
// It is always released: a request left paused would hang the page, so a
// failed disposition falls back to a plain continue.
func (s *Session) dispatchPaused(ctx context.Context, ev fetch.EventRequestPaused) {
	pause := routePauseOf(ev)
	if pause.ResponseStage() {
		s.continueResponse(ctx, ev.RequestID, pause, s.takeResponseOps(ev.RequestID))
		return
	}
	if pause.Request == nil {
		_ = sendContinueRequest(ctx, ev.RequestID, dservice.RouteDecision{Action: dservice.RouteActionContinue})
		return
	}
	s.routeMu.Lock()
	rule := dservice.MatchRoute(s.routes, *pause.Request)
	s.routeMu.Unlock()
	if rule == nil {
		decision := dservice.DecideRoute(pause, nil, s.identity.headers, nil)
		_ = sendContinueRequest(ctx, ev.RequestID, decision)
		return
	}
	decision := dservice.DecideRoute(pause, rule, s.identity.headers, nil)
	if len(decision.ResponseOps) > 0 {
		s.stashResponseOps(ev.RequestID, decision.ResponseOps)
	}
	actx, cancel := context.WithTimeout(ctx, routeDispositionTimeout)
	var err error
	switch decision.Action {
	case dservice.RouteActionFulfill:
		_, err = chromedp.Call(actx, fetch.FulfillRequest, fulfillRequestParams(ev.RequestID, decision))
	case dservice.RouteActionFail:
		_, err = chromedp.Call(actx, fetch.FailRequest, fetch.FailRequestParams{
			RequestID:   ev.RequestID,
			ErrorReason: network.ErrorReason(dservice.RouteErrorReasonWire[decision.ErrorReason]),
		})
	case dservice.RouteActionContinue:
		if decision.Delay > 0 {
			timer := time.NewTimer(decision.Delay)
			select {
			case <-timer.C:
				err = sendContinueRequest(actx, ev.RequestID, decision)
			case <-actx.Done():
				err = actx.Err()
			}
			timer.Stop()
		} else {
			err = sendContinueRequest(actx, ev.RequestID, decision)
		}
	}
	cancel()
	if err != nil {
		s.noteRouteError(rule.ID, err)
		// The paused request still needs an answer; a second failure only
		// means the id is already gone (navigation, tab close).
		fctx, fcancel := context.WithTimeout(ctx, routeDispositionTimeout)
		_ = sendContinueRequest(fctx, ev.RequestID, dservice.DecideRoute(pause, nil, s.identity.headers, nil))
		fcancel()
	}
	s.noteRouteHit(rule, ev)
}

// sendContinueRequest releases a paused request per the decision: a
// rewritten URL when set, and the full sorted header list only when an op
// applied — otherwise the request goes on as the page sent it.
func sendContinueRequest(ctx context.Context, id fetch.RequestID, decision dservice.RouteDecision) error {
	params := fetch.ContinueRequestParams{RequestID: id}
	if decision.URL != "" {
		params.URL = decision.URL
	}
	if decision.SendHeaders {
		params.Headers = cdpHeaderEntries(decision.RequestHeaders)
	}
	_, err := chromedp.Call(ctx, fetch.ContinueRequest, params)
	return err
}

// continueResponse releases a paused response. Its headers change only for
// a response that came back (an error-reason response goes on as it is)
// and only when an op applies: the profile's matching response rules, then
// the response ops of the route rule that continued the request. Chrome
// reads a changed header list together with its code.
func (s *Session) continueResponse(ctx context.Context, id fetch.RequestID, pause dservice.RoutePause, routeOps []valueobject.BrowserHeaderOp) {
	decision := dservice.DecideRoute(pause, nil, s.identity.headers, routeOps)
	params := fetch.ContinueResponseParams{RequestID: id}
	if decision.ApplyResponse {
		params.ResponseCode = int64(decision.ResponseStatus)
		params.ResponseHeaders = cdpHeaderEntries(decision.ResponseHeaders)
	}
	actx, cancel := context.WithTimeout(ctx, routeDispositionTimeout)
	defer cancel()
	_, _ = chromedp.Call(actx, fetch.ContinueResponse, params)
}

// fulfillRequestParams renders the fulfill decision as CDP parameters. The
// body is already decoded; the Content-Type was inferred at decision time
// only when the rule did not set one, so an explicit header always wins.
func fulfillRequestParams(id fetch.RequestID, d dservice.RouteDecision) fetch.FulfillRequestParams {
	return fetch.FulfillRequestParams{
		RequestID:       id,
		ResponseCode:    int64(d.Status),
		ResponseHeaders: cdpHeaderEntries(d.ResponseHeaders),
		Body:            d.Body,
	}
}

// cdpHeaderEntries renders the decision's plain header pairs as CDP entries.
func cdpHeaderEntries(in []dservice.HeaderEntry) []*fetch.HeaderEntry {
	out := make([]*fetch.HeaderEntry, 0, len(in))
	for _, h := range in {
		out = append(out, &fetch.HeaderEntry{Name: h.Name, Value: h.Value})
	}
	return out
}

// stashResponseOps keeps the response-stage ops of a request a route rule
// continued, until the request's response pauses.
func (s *Session) stashResponseOps(id fetch.RequestID, ops []valueobject.BrowserHeaderOp) {
	if len(ops) == 0 {
		return
	}
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	if len(s.respOps) >= routePendingCap {
		s.respOps = nil
	}
	if s.respOps == nil {
		s.respOps = map[fetch.RequestID][]valueobject.BrowserHeaderOp{}
	}
	s.respOps[id] = ops
}

// takeResponseOps returns and forgets the response-stage ops stashed for id.
func (s *Session) takeResponseOps(id fetch.RequestID) []valueobject.BrowserHeaderOp {
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	ops := s.respOps[id]
	delete(s.respOps, id)
	return ops
}

// noteRouteError records the last disposition failure for route_list. A rule
// already cleared since the failure is not resurrected.
func (s *Session) noteRouteError(id string, err error) {
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	for _, r := range s.routes {
		if r.ID == id {
			r.NoteError(err.Error())
			return
		}
	}
}

// noteRouteHit is where a recording notes a rule's first hit; recordings
// are not kept yet.
func (s *Session) noteRouteHit(rule *dservice.RouteEntry, ev fetch.EventRequestPaused) {}
