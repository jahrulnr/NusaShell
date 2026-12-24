package service

// Network routing rules: the provider-independent decisions behind
// Playwright-style request interception. A route rule is validated and
// normalized once (NewRouteEntry), matched first-hit-wins against each
// paused request (MatchRoute), and resolved into a RouteDecision that
// names the answer and carries everything a transport needs — no CDP or
// wire types appear here. The chromedp adapter and the native bridge
// both run these decisions; each maps a RouteDecision onto its own
// protocol calls.
//
// Scope and limits, mirrored from the adapter that first held them:
//   - Rules act at the request stage; the response stage exists only to
//     rewrite response headers, never bodies.
//   - Rewriting a cross-origin request changes the origin the response
//     is attributed to; the page's CORS checks apply to the rewrite
//     target.
//   - Rules are first-match-wins in insertion order. A rule whose
//     `times` budget is spent stays listed but stops matching until it
//     is cleared.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrRouteInvalid reports an invalid route rule (bad pattern, action,
// header, or body). The HTTP bridge maps it to 400.
var ErrRouteInvalid = errors.New("invalid route")

// Route rule actions, named after Playwright's route methods.
const (
	RouteFulfill  = "fulfill"
	RouteAbort    = "abort"
	RouteDelay    = "delay"
	RouteContinue = "continue"
)

const (
	// routeBodyCap bounds one synthetic response body held in memory.
	routeBodyCap = 4 << 20
	// routeHeaderCap bounds the synthetic header list per rule.
	routeHeaderCap = 64
	// routeHeaderValueCap bounds one header value.
	routeHeaderValueCap = 8 << 10
	// RoutePatternCap bounds a URL pattern; the WebSocket rules share it.
	RoutePatternCap = 4 << 10
	// routeDelayCap bounds one deliberate delay.
	routeDelayCap = 30 * time.Second
)

const (
	// RouteRuleCap bounds one browser's route rule list; every rule is
	// checked on every paused request while interception is armed. The
	// chromedp session and the native bridge share it.
	RouteRuleCap = 64
	// RoutePendingCap bounds the response-stage ops held for requests
	// whose response has not paused yet; past it the stash starts over.
	RoutePendingCap = 256
	// RouteConcurrency bounds in-flight dispositions so a burst of
	// image requests cannot spawn unbounded workers.
	RouteConcurrency = 16
	// RouteDispositionTimeout keeps one paused request from sitting
	// unresolved forever if its disposition wedges; the fallback
	// continue runs after it.
	RouteDispositionTimeout = 10 * time.Second
)

// routeResourceTypes is the accepted resourceType vocabulary (lowercase
// key) mapped onto the canonical type names the wire reports — the same
// strings the browser's resource type enum carries.
var routeResourceTypes = map[string]string{
	"document":           "Document",
	"stylesheet":         "Stylesheet",
	"image":              "Image",
	"media":              "Media",
	"font":               "Font",
	"script":             "Script",
	"texttrack":          "TextTrack",
	"xhr":                "XHR",
	"fetch":              "Fetch",
	"prefetch":           "Prefetch",
	"eventsource":        "EventSource",
	"websocket":          "WebSocket",
	"manifest":           "Manifest",
	"signedexchange":     "SignedExchange",
	"ping":               "Ping",
	"cspviolationreport": "CSPViolationReport",
	"preflight":          "Preflight",
	"fedcm":              "FedCM",
	"other":              "Other",
}

// RouteErrorReasonWire maps the lowercase abort vocabulary onto the
// reason names the wire protocols speak — CDP's enum, which the native
// bridge adopted verbatim. It is also the validation set: a reason is
// accepted exactly when it has a wire name.
var RouteErrorReasonWire = map[string]string{
	"failed":               "Failed",
	"aborted":              "Aborted",
	"timedout":             "TimedOut",
	"accessdenied":         "AccessDenied",
	"connectionclosed":     "ConnectionClosed",
	"connectionreset":      "ConnectionReset",
	"connectionrefused":    "ConnectionRefused",
	"connectionaborted":    "ConnectionAborted",
	"connectionfailed":     "ConnectionFailed",
	"namenotresolved":      "NameNotResolved",
	"internetdisconnected": "InternetDisconnected",
	"addressunreachable":   "AddressUnreachable",
	"blockedbyclient":      "BlockedByClient",
	"blockedbyresponse":    "BlockedByResponse",
}

var (
	methodToken = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*$`)
	// headerToken is the RFC 7230 field-name token set.
	headerToken = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
)

// RouteEntry is the stored form of one rule: the normalized rule beside
// its compiled matcher, decoded body, and match accounting. Callers that
// mutate a slice of entries (MatchRoute) serialize access themselves.
type RouteEntry struct {
	BrowserRouteRule
	ID        string
	re        *regexp.Regexp
	body      []byte
	remaining int // -1 unlimited
	hits      int64
	lastError string
}

// NewRouteEntry validates a rule and returns its stored form: the same
// validation and normalization the adapter always ran, with the same
// error texts and caps.
func NewRouteEntry(in BrowserRouteRule) (*RouteEntry, error) {
	re, err := CompileRoutePattern(in.Pattern, in.Regex)
	if err != nil {
		return nil, err
	}
	r := &RouteEntry{BrowserRouteRule: in, re: re, remaining: -1}
	if in.Times < 0 {
		return nil, fmt.Errorf("%w: times must be 0 or positive", ErrRouteInvalid)
	}
	if in.Times > 0 {
		r.remaining = in.Times
	}
	if in.Method != "" {
		m := strings.ToUpper(strings.TrimSpace(in.Method))
		if !methodToken.MatchString(m) {
			return nil, fmt.Errorf("%w: invalid method %q", ErrRouteInvalid, in.Method)
		}
		r.Method = m
	}
	if in.ResourceType != "" {
		rt, ok := routeResourceTypes[strings.ToLower(strings.TrimSpace(in.ResourceType))]
		if !ok {
			return nil, fmt.Errorf("%w: unknown resourceType %q", ErrRouteInvalid, in.ResourceType)
		}
		// Fetch never sees the WebSocket handshake, so a rule here would
		// look registered and silently never match.
		if rt == "WebSocket" {
			return nil, fmt.Errorf("%w: use browser_route_ws for WebSockets; the Fetch domain does not intercept the handshake", ErrRouteInvalid)
		}
		r.ResourceType = rt
	}
	r.Action = strings.ToLower(strings.TrimSpace(in.Action))
	switch r.Action {
	case RouteFulfill:
		if r.Status == 0 {
			r.Status = 200
		}
		if r.Status < 100 || r.Status > 599 {
			return nil, fmt.Errorf("%w: status must be 100-599", ErrRouteInvalid)
		}
		if len(in.Headers) > routeHeaderCap {
			return nil, fmt.Errorf("%w: at most %d headers", ErrRouteInvalid, routeHeaderCap)
		}
		headers := make(map[string]string, len(in.Headers))
		for k, v := range in.Headers {
			name := strings.TrimSpace(k)
			if name == "" || !headerToken.MatchString(name) {
				return nil, fmt.Errorf("%w: invalid header name %q", ErrRouteInvalid, k)
			}
			if len(v) > routeHeaderValueCap {
				return nil, fmt.Errorf("%w: header %q is longer than %d bytes", ErrRouteInvalid, name, routeHeaderValueCap)
			}
			if strings.ContainsAny(v, "\r\n") {
				return nil, fmt.Errorf("%w: header %q contains a line break", ErrRouteInvalid, name)
			}
			headers[name] = v
		}
		r.Headers = headers
		if in.BodyBase64 {
			body, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.Body))
			if err != nil {
				return nil, fmt.Errorf("%w: bodyBase64 is not valid base64", ErrRouteInvalid)
			}
			r.body = body
		} else {
			r.body = []byte(in.Body)
		}
		if len(r.body) > routeBodyCap {
			return nil, fmt.Errorf("%w: body is larger than %d bytes", ErrRouteInvalid, routeBodyCap)
		}
	case RouteAbort:
		reason := strings.ToLower(strings.TrimSpace(in.ErrorReason))
		if reason == "" {
			reason = "failed"
		}
		if _, ok := RouteErrorReasonWire[reason]; !ok {
			return nil, fmt.Errorf("%w: unknown errorReason %q", ErrRouteInvalid, in.ErrorReason)
		}
		r.ErrorReason = reason
	case RouteDelay:
		if in.DelayMS <= 0 {
			return nil, fmt.Errorf("%w: delayMs must be positive", ErrRouteInvalid)
		}
		if time.Duration(in.DelayMS)*time.Millisecond > routeDelayCap {
			return nil, fmt.Errorf("%w: delayMs must not exceed %d", ErrRouteInvalid, routeDelayCap.Milliseconds())
		}
	case RouteContinue:
		if in.TargetURL != "" {
			u, err := url.Parse(strings.TrimSpace(in.TargetURL))
			if err != nil || !u.IsAbs() {
				return nil, fmt.Errorf("%w: targetUrl must be absolute", ErrRouteInvalid)
			}
			switch strings.ToLower(u.Scheme) {
			case "http", "https", "ws", "wss":
			default:
				return nil, fmt.Errorf("%w: targetUrl scheme must be http, https, ws, or wss", ErrRouteInvalid)
			}
			r.TargetURL = u.String()
		}
	default:
		return nil, fmt.Errorf("%w: action must be fulfill, abort, delay, or continue", ErrRouteInvalid)
	}
	if len(in.HeaderOps) > 0 {
		if r.Action != RouteContinue && r.Action != RouteDelay {
			return nil, fmt.Errorf("%w: headerOps need action continue or delay", ErrRouteInvalid)
		}
		if len(in.HeaderOps) > routeHeaderCap {
			return nil, fmt.Errorf("%w: at most %d headerOps", ErrRouteInvalid, routeHeaderCap)
		}
		for _, op := range in.HeaderOps {
			if err := valueobject.ValidateBrowserHeaderOp(op); err != nil {
				return nil, fmt.Errorf("%w: headerOps: %v", ErrRouteInvalid, err)
			}
		}
		r.HeaderOps = in.HeaderOps
	}
	return r, nil
}

// ValidateRouteRule validates and normalizes a rule without keeping its
// stored form — the same checks NewRouteEntry runs.
func ValidateRouteRule(in BrowserRouteRule) (BrowserRouteRule, error) {
	e, err := NewRouteEntry(in)
	if err != nil {
		return BrowserRouteRule{}, err
	}
	return e.BrowserRouteRule, nil
}

// CompileRoutePattern compiles a route pattern, wrapping errors as
// invalid routes.
func CompileRoutePattern(pattern string, regex bool) (*regexp.Regexp, error) {
	if len(pattern) > RoutePatternCap {
		return nil, fmt.Errorf("%w: pattern is longer than %d bytes", ErrRouteInvalid, RoutePatternCap)
	}
	re, err := valueobject.GlobURL(pattern, regex)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRouteInvalid, err)
	}
	return re, nil
}

// State is the rule as reported back to the agent: the body is replaced
// by its size so a listing cannot flood the tool result.
func (e *RouteEntry) State() BrowserRouteState {
	st := BrowserRouteState{
		ID:           e.ID,
		Pattern:      e.Pattern,
		Regex:        e.Regex,
		Method:       e.Method,
		ResourceType: e.ResourceType,
		Action:       e.Action,
		Status:       e.Status,
		Headers:      e.Headers,
		BodyBytes:    len(e.body),
		DelayMS:      e.DelayMS,
		TargetURL:    e.TargetURL,
		ErrorReason:  e.ErrorReason,
		Times:        e.Times,
		Hits:         e.hits,
		LastError:    e.lastError,
		HeaderOps:    e.HeaderOps,
	}
	st.Remaining = -1
	if e.remaining >= 0 {
		st.Remaining = e.remaining
	}
	return st
}

// NoteError records the last disposition failure for route_list. A rule
// already cleared since the failure is not resurrected — the caller looks
// the entry up in the live list first.
func (e *RouteEntry) NoteError(message string) { e.lastError = message }

// Matches reports whether the rule applies to one request: method,
// resource type, and the URL pattern, each only when the rule sets it.
func (e *RouteEntry) Matches(method, resourceType, rawURL string) bool {
	if e.Method != "" && !strings.EqualFold(e.Method, method) {
		return false
	}
	if e.ResourceType != "" && !strings.EqualFold(e.ResourceType, resourceType) {
		return false
	}
	return e.re.MatchString(rawURL)
}

// RouteRequest is the request half of a pause: what it asked for and the
// headers it sent.
type RouteRequest struct {
	Method       string
	ResourceType string
	URL          string
	Headers      map[string]string
}

// HeaderEntry is one name/value header pair in wire order.
type HeaderEntry struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// RoutePause is one interception pause as the decision sees it — no
// transport types. Request is nil when the pause carries no request.
// Stage is the transport's own word for the stage ("request" or
// "response") when it knows it explicitly; empty lets ResponseStage
// derive it from the status and error fields, as the chromedp pause does.
type RoutePause struct {
	ID              string
	Stage           string
	Request         *RouteRequest
	ResponseStatus  int
	ResponseHeaders []HeaderEntry
	ResponseError   string
}

// ResponseStage reports whether the pause happened at the response
// stage: an explicit Stage wins; otherwise a status or an error reason
// came back with it.
func (p RoutePause) ResponseStage() bool {
	if p.Stage != "" {
		return p.Stage == "response"
	}
	return p.ResponseStatus != 0 || p.ResponseError != ""
}

// MatchRoute returns a copy of the first matching rule and counts the
// hit. A rule whose times budget is spent no longer matches. The caller
// serializes access to the slice; the copy's accounting fields are the
// post-match values and its rule fields are read-only afterwards.
func MatchRoute(rules []*RouteEntry, req RouteRequest) *RouteEntry {
	for _, r := range rules {
		if r.remaining == 0 || !r.Matches(req.Method, req.ResourceType, req.URL) {
			continue
		}
		if r.remaining > 0 {
			r.remaining--
		}
		r.hits++
		hit := *r
		return &hit
	}
	return nil
}

// RouteHeaderRule is a profile's standing header change with its URL
// matcher compiled. A nil matcher matches every URL.
type RouteHeaderRule struct {
	Op valueobject.BrowserHeaderOp
	re *regexp.Regexp
}

// CompileRouteHeaderRules compiles the enabled rules of a profile, in
// order.
func CompileRouteHeaderRules(rules []valueobject.BrowserHeaderRule) ([]RouteHeaderRule, error) {
	var out []RouteHeaderRule
	for _, r := range rules {
		if r.Disabled {
			continue
		}
		hr := RouteHeaderRule{Op: r.BrowserHeaderOp}
		if r.Pattern != "" {
			re, err := valueobject.GlobURL(r.Pattern, false)
			if err != nil {
				return nil, fmt.Errorf("header rule %s: %w", r.Name, err)
			}
			hr.re = re
		}
		out = append(out, hr)
	}
	return out, nil
}

// HeaderOpsFor returns the rules' ops that apply to rawURL at one
// stage, in rule order.
func HeaderOpsFor(rules []RouteHeaderRule, rawURL string, response bool) []valueobject.BrowserHeaderOp {
	var out []valueobject.BrowserHeaderOp
	for _, r := range rules {
		if r.Op.Response != response || (r.re != nil && !r.re.MatchString(rawURL)) {
			continue
		}
		out = append(out, r.Op)
	}
	return out
}

// NeedsFetch reports whether interception must be armed at all and
// whether the response stage is needed: a route or an enabled profile
// header rule exists, and some op targets the response.
func NeedsFetch(routes []*RouteEntry, profileRules []RouteHeaderRule) (want, responseStage bool) {
	want = len(routes) > 0 || len(profileRules) > 0
	for _, r := range profileRules {
		responseStage = responseStage || r.Op.Response
	}
	for _, e := range routes {
		for _, op := range e.HeaderOps {
			responseStage = responseStage || op.Response
		}
	}
	return want, responseStage
}

// ApplyRequestHeaders returns the request headers after ops, keyed by
// the name as it was sent. Names match case-insensitively: set replaces
// every variant, add appends to an existing header (Cookie joins with
// "; ", the rest with ", ") or creates it, remove drops every variant.
func ApplyRequestHeaders(h map[string]string, ops []valueobject.BrowserHeaderOp) map[string]string {
	out := make(map[string]string, len(h)+len(ops))
	maps.Copy(out, h)
	for _, op := range ops {
		key, found := "", false
		for k := range out {
			if strings.EqualFold(k, op.Name) {
				key, found = k, true
				break
			}
		}
		switch op.Op {
		case "set":
			removeRequestHeader(out, op.Name)
			out[op.Name] = op.Value
		case "add":
			if !found {
				out[op.Name] = op.Value
				break
			}
			sep := ", "
			if strings.EqualFold(op.Name, "Cookie") {
				sep = "; "
			}
			out[key] = out[key] + sep + op.Value
		case "remove":
			removeRequestHeader(out, op.Name)
		}
	}
	return out
}

func removeRequestHeader(h map[string]string, name string) {
	for k := range h {
		if strings.EqualFold(k, name) {
			delete(h, k)
		}
	}
}

// sortedHeaderEntries lists headers as entries sorted by name so the
// same set always produces the same request.
func sortedHeaderEntries(h map[string]string) []HeaderEntry {
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]HeaderEntry, 0, len(names))
	for _, k := range names {
		out = append(out, HeaderEntry{Name: k, Value: h[k]})
	}
	return out
}

// ApplyResponseHeaders returns the response header entries after ops.
// Entries keep their order: set drops every entry of the name and
// appends one, add appends, remove drops every entry of the name.
func ApplyResponseHeaders(entries []HeaderEntry, ops []valueobject.BrowserHeaderOp) []HeaderEntry {
	out := append([]HeaderEntry(nil), entries...)
	for _, op := range ops {
		if op.Op == "add" {
			out = append(out, HeaderEntry{Name: op.Name, Value: op.Value})
			continue
		}
		kept := out[:0]
		for _, e := range out {
			if !strings.EqualFold(e.Name, op.Name) {
				kept = append(kept, e)
			}
		}
		out = kept
		if op.Op == "set" {
			out = append(out, HeaderEntry{Name: op.Name, Value: op.Value})
		}
	}
	return out
}

// RouteAction names what answers one pause, in the vocabulary the
// transports speak: continue and fulfill map onto the request calls,
// fail onto the failure call, continueResponse onto the response call.
type RouteAction string

const (
	RouteActionContinue         RouteAction = "continue"
	RouteActionFulfill          RouteAction = "fulfill"
	RouteActionFail             RouteAction = "fail"
	RouteActionContinueResponse RouteAction = "continueResponse"
)

// RouteDecision is the outcome of one paused request: everything a
// transport needs to answer it, computed without any wire types. The
// fields an action reads:
//
//	continue          — URL rewrites the request ("" keeps it);
//	                   SendHeaders sends RequestHeaders as the full list
//	fulfill           — Status, ResponseHeaders, Body
//	fail              — ErrorReason, the lowercase vocabulary the
//	                   transport maps onto its own enum
//	continueResponse  — ApplyResponse sends ResponseStatus and
//	                   ResponseHeaders (the paused status with ops
//	                   applied); without it the response continues
//	                   untouched
//
// Delay is set on a continue decision when the rule asked for one: the
// transport waits first. ResponseOps are the response-stage header ops
// to hold for this request until its response pauses (continue and
// delay rules only).
type RouteDecision struct {
	Action RouteAction

	URL            string
	SendHeaders    bool
	RequestHeaders []HeaderEntry

	Status          int
	ResponseHeaders []HeaderEntry
	Body            []byte

	ErrorReason string

	ApplyResponse  bool
	ResponseStatus int

	Delay       time.Duration
	ResponseOps []valueobject.BrowserHeaderOp
}

// DecideRoute resolves one pause: a response-stage pause always
// continues its response (with header ops when they apply); a
// request-stage pause gets its first matching rule's action, or a plain
// continue with only the profile's header ops.
func DecideRoute(pause RoutePause, rule *RouteEntry, profileRules []RouteHeaderRule, routeOps []valueobject.BrowserHeaderOp) RouteDecision {
	if pause.ResponseStage() {
		return decideResponse(pause, profileRules, routeOps)
	}
	return decideRequest(pause, rule, profileRules)
}

func decideRequest(pause RoutePause, rule *RouteEntry, profileRules []RouteHeaderRule) RouteDecision {
	req := pause.Request
	if req == nil {
		return RouteDecision{Action: RouteActionContinue}
	}
	if rule == nil {
		return continueDecision(req, nil, profileRules)
	}
	switch rule.Action {
	case RouteFulfill:
		return fulfillDecision(rule)
	case RouteAbort:
		return RouteDecision{Action: RouteActionFail, ErrorReason: rule.ErrorReason}
	case RouteDelay:
		d := continueDecision(req, rule.HeaderOps, profileRules)
		d.Delay = time.Duration(rule.DelayMS) * time.Millisecond
		d.URL = rule.TargetURL
		return d
	case RouteContinue:
		d := continueDecision(req, rule.HeaderOps, profileRules)
		d.URL = rule.TargetURL
		return d
	default:
		// Validation pins the action vocabulary; a rule that reaches here
		// anyway still gets released rather than hanging the page.
		return continueDecision(req, nil, profileRules)
	}
}

// continueDecision builds the continue answer: the profile's matching
// request ops, then the route rule's request ops, applied to the
// headers the page sent. The response-stage ops the rule carried are
// reported for the caller to hold until the response pauses.
func continueDecision(req *RouteRequest, routeOps []valueobject.BrowserHeaderOp, profileRules []RouteHeaderRule) RouteDecision {
	d := RouteDecision{Action: RouteActionContinue, ResponseOps: opsAtStage(routeOps, true)}
	ops := append(HeaderOpsFor(profileRules, req.URL, false), opsAtStage(routeOps, false)...)
	if len(ops) == 0 {
		return d
	}
	d.SendHeaders = true
	d.RequestHeaders = sortedHeaderEntries(ApplyRequestHeaders(req.Headers, ops))
	return d
}

// fulfillDecision builds the synthetic response: the rule's status and
// headers, Content-Length dropped because the transport computes the
// body length, and a Content-Type inferred only when the rule did not
// set one.
func fulfillDecision(rule *RouteEntry) RouteDecision {
	headers := make([]HeaderEntry, 0, len(rule.Headers)+1)
	hasType := false
	for name, value := range rule.Headers {
		if strings.EqualFold(name, "content-type") {
			hasType = true
		}
		if strings.EqualFold(name, "content-length") {
			continue
		}
		headers = append(headers, HeaderEntry{Name: name, Value: value})
	}
	if !hasType && len(rule.body) > 0 {
		headers = append(headers, HeaderEntry{Name: "Content-Type", Value: inferredContentType(rule.body, rule.BodyBase64)})
	}
	return RouteDecision{
		Action:          RouteActionFulfill,
		Status:          int(rule.Status),
		ResponseHeaders: headers,
		Body:            rule.body,
	}
}

// decideResponse builds the response-stage answer. Header ops apply
// only to a response that came back — an error-reason response goes on
// as it is — and only when an op exists: the profile's matching
// response rules, then the response ops of the route rule that
// continued the request.
func decideResponse(pause RoutePause, profileRules []RouteHeaderRule, routeOps []valueobject.BrowserHeaderOp) RouteDecision {
	d := RouteDecision{Action: RouteActionContinueResponse}
	req := pause.Request
	if req == nil || pause.ResponseStatus == 0 || pause.ResponseError != "" {
		return d
	}
	ops := append(HeaderOpsFor(profileRules, req.URL, true), routeOps...)
	if len(ops) == 0 {
		return d
	}
	d.ApplyResponse = true
	d.ResponseStatus = pause.ResponseStatus
	d.ResponseHeaders = ApplyResponseHeaders(pause.ResponseHeaders, ops)
	return d
}

// opsAtStage keeps the ops of one stage: response ops, or request ops.
func opsAtStage(ops []valueobject.BrowserHeaderOp, response bool) []valueobject.BrowserHeaderOp {
	var out []valueobject.BrowserHeaderOp
	for _, op := range ops {
		if op.Response == response {
			out = append(out, op)
		}
	}
	return out
}

// inferredContentType guesses a response type for a synthetic body:
// JSON when it parses as JSON, octet-stream for base64 payloads, text
// otherwise.
func inferredContentType(body []byte, binary bool) string {
	if binary {
		return "application/octet-stream"
	}
	if json.Valid(body) {
		return "application/json"
	}
	return "text/plain; charset=utf-8"
}
