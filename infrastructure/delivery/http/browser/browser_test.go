package httpbrowser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeService implements only what these routes call.
type fakeService struct {
	Service
	started  []string
	startErr error
	state    dservice.BrowserState
	open     bool
}

func (f *fakeService) Start(_ context.Context, convID, url string) error {
	f.started = append(f.started, convID+" "+url)
	if f.startErr == nil {
		f.open = true
	}
	return f.startErr
}

func (f *fakeService) Status(context.Context, string) (dservice.BrowserState, bool, error) {
	return f.state, f.open, nil
}

func post(t *testing.T, svc Service, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), svc)
	req := httptest.NewRequest(http.MethodPost, "/api/conversations/c_1/browser", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestStartAnswersLikeStatus(t *testing.T) {
	svc := &fakeService{state: dservice.BrowserState{
		Page:    dservice.BrowserPage{URL: "https://example.com/", Title: "Example"},
		Profile: "default",
	}}
	w := post(t, svc, `{"url":"example.com"}`)
	if w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if len(svc.started) != 1 || svc.started[0] != "c_1 example.com" {
		t.Fatalf("started = %v", svc.started)
	}
	for _, want := range []string{`"open":true`, `"url":"https://example.com/"`, `"profile":"default"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("body lacks %s: %s", want, w.Body)
		}
	}
}

func TestStartWithoutAnAddressOpensABlankTab(t *testing.T) {
	svc := &fakeService{}
	if w := post(t, svc, `{}`); w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if len(svc.started) != 1 || svc.started[0] != "c_1 " {
		t.Fatalf("started = %v", svc.started)
	}
}

func TestStartRefusalsAreProblems(t *testing.T) {
	svc := &fakeService{startErr: apperror.New(400, "url must be an http or https address", nil)}
	w := post(t, svc, `{"url":"file:///etc/passwd"}`)
	if w.Code != 400 || !strings.Contains(w.Header().Get("Content-Type"), "problem+json") {
		t.Fatalf("status = %d, type = %q", w.Code, w.Header().Get("Content-Type"))
	}
	if !strings.Contains(w.Body.String(), "http or https") {
		t.Fatalf("detail lost: %s", w.Body)
	}

	// An unknown field is not ignored.
	if w := post(t, &fakeService{}, `{"url":"x.com","profile":"p"}`); w.Code != 400 {
		t.Fatalf("unknown field: status = %d", w.Code)
	}
}

type historyService struct {
	Service
	asked string
}

func (h *historyService) Visited(_ context.Context, profile, query string, limit int) ([]drepo.BrowserVisit, error) {
	h.asked = profile + "|" + query + "|" + strconv.Itoa(limit)
	return []drepo.BrowserVisit{{URL: "https://example.com/", Title: "Example", Visits: 3, VisitedAt: time.UnixMilli(42)}}, nil
}

// controlService records the new control routes' calls.
type controlService struct {
	Service
	steps   []int
	reloads int
	stops   int
	devices []string
	err     error
}

func (f *controlService) History(_ context.Context, _ string, step int) (appbrowser.Result, error) {
	f.steps = append(f.steps, step)
	return appbrowser.Result{}, f.err
}

func (f *controlService) Reload(context.Context, string) error {
	f.reloads++
	return f.err
}

func (f *controlService) StopLoading(context.Context, string) error {
	f.stops++
	return f.err
}

func (f *controlService) SetDevicePreset(_ context.Context, _ string, preset string) error {
	f.devices = append(f.devices, preset)
	return f.err
}

func (f *controlService) Status(context.Context, string) (dservice.BrowserState, bool, error) {
	return dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://example.com/"}}, true, nil
}

func call(t *testing.T, svc Service, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), svc)
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestHistoryStepAnswersStatus(t *testing.T) {
	svc := &controlService{}
	for _, delta := range []int{-1, 1} {
		w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/history",
			`{"delta":`+strconv.Itoa(delta)+`}`)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"open":true`) {
			t.Fatalf("delta %d: status %d: %s", delta, w.Code, w.Body)
		}
	}
	if len(svc.steps) != 2 || svc.steps[0] != -1 || svc.steps[1] != 1 {
		t.Fatalf("steps = %v", svc.steps)
	}
}

func TestHistoryStepRefusesOtherDeltas(t *testing.T) {
	for _, body := range []string{`{"delta":0}`, `{"delta":2}`, `{"delta":-2}`, `{}`, `{"delta":"back"}`} {
		svc := &controlService{}
		w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/history", body)
		if w.Code != 400 || len(svc.steps) != 0 {
			t.Fatalf("%s: status %d, steps %v", body, w.Code, svc.steps)
		}
	}
	w := call(t, &controlService{}, http.MethodPost, "/api/conversations/c_1/browser/history", `{"delta":0}`)
	if !strings.Contains(w.Body.String(), "browser history delta must be -1 or 1") {
		t.Fatalf("detail lost: %s", w.Body)
	}
}

func TestReloadAndStopAnswerStatus(t *testing.T) {
	svc := &controlService{}
	for _, path := range []string{"/api/conversations/c_1/browser/reload", "/api/conversations/c_1/browser/stop"} {
		w := call(t, svc, http.MethodPost, path, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"open":true`) {
			t.Fatalf("%s: status %d: %s", path, w.Code, w.Body)
		}
	}
	if svc.reloads != 1 || svc.stops != 1 {
		t.Fatalf("reloads %d stops %d", svc.reloads, svc.stops)
	}
}

func TestSetDevicePreset(t *testing.T) {
	svc := &controlService{}
	for _, preset := range []string{"responsive", "desktop", "mobile", "tablet"} {
		w := call(t, svc, http.MethodPut, "/api/conversations/c_1/browser/device",
			`{"preset":"`+preset+`"}`)
		if w.Code != 200 {
			t.Fatalf("%s: status %d: %s", preset, w.Code, w.Body)
		}
	}
	if len(svc.devices) != 4 {
		t.Fatalf("devices = %v", svc.devices)
	}
}

func TestControlsAnswer409WithNoBrowser(t *testing.T) {
	// The chromedp path's no-session conflict renders as the contract's
	// 409 problem — the same code the status route's siblings use.
	svc := &controlService{err: apperror.NewCoded(apperror.StatusConflict, "conflict", "the thread has no browser open", nil)}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/conversations/c_1/browser/history", `{"delta":-1}`},
		{http.MethodPost, "/api/conversations/c_1/browser/reload", ""},
		{http.MethodPost, "/api/conversations/c_1/browser/stop", ""},
		{http.MethodPut, "/api/conversations/c_1/browser/device", `{"preset":"mobile"}`},
	} {
		w := call(t, svc, tc.method, tc.path, tc.body)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"conflict"`) {
			t.Fatalf("%s %s: status %d body %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}

func TestSetDevicePresetRefusesOthers(t *testing.T) {
	for _, body := range []string{`{"preset":"custom"}`, `{"preset":"watch"}`, `{"preset":""}`, `{}`, `{"preset":7}`} {
		svc := &controlService{}
		w := call(t, svc, http.MethodPut, "/api/conversations/c_1/browser/device", body)
		if w.Code != 400 || len(svc.devices) != 0 {
			t.Fatalf("%s: status %d, devices %v", body, w.Code, svc.devices)
		}
	}
	w := call(t, &controlService{}, http.MethodPut, "/api/conversations/c_1/browser/device", `{"preset":"custom"}`)
	if !strings.Contains(w.Body.String(), "browser device preset is not one of responsive, desktop, mobile, tablet") {
		t.Fatalf("detail lost: %s", w.Body)
	}
}

func TestControlRoutesPassTheServiceProblem(t *testing.T) {
	// No browser open answers the problem the service reports — here the
	// native no-tab 404 — never a invented one.
	svc := &controlService{err: apperror.New(http.StatusNotFound, "the desktop browser preview has no open tab", nil)}
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/conversations/c_1/browser/history", `{"delta":1}`},
		{http.MethodPost, "/api/conversations/c_1/browser/reload", ""},
		{http.MethodPost, "/api/conversations/c_1/browser/stop", ""},
		{http.MethodPut, "/api/conversations/c_1/browser/device", `{"preset":"desktop"}`},
	} {
		w := call(t, svc, tc.method, tc.path, tc.body)
		if w.Code != http.StatusNotFound || !strings.Contains(w.Header().Get("Content-Type"), "problem+json") {
			t.Fatalf("%s %s: status %d, type %q", tc.method, tc.path, w.Code, w.Header().Get("Content-Type"))
		}
	}
}

func TestHistorySuggestions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &historyService{}
	r := gin.New()
	Register(r.Group("/api"), svc)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/browser/history?q=ex&profile=work&limit=5", nil))
	if w.Code != 200 || svc.asked != "work|ex|5" {
		t.Fatalf("status %d, asked %q", w.Code, svc.asked)
	}
	want := `{"data":[{"title":"Example","url":"https://example.com/","visitedAt":42,"visits":3}]}`
	if w.Body.String() != want {
		t.Fatalf("body = %s", w.Body)
	}
}

// annotateModeService records the annotate-mode calls and answers a
// status carrying the annotation field.
type annotateModeService struct {
	Service
	armed   []bool
	modeErr error
	result  *dservice.BrowserAnnotationResult
}

func (f *annotateModeService) SetAnnotateMode(_ context.Context, _ string, armed bool) (appbrowser.Result, error) {
	f.armed = append(f.armed, armed)
	return appbrowser.Result{}, f.modeErr
}

func (f *annotateModeService) Status(context.Context, string) (dservice.BrowserState, bool, error) {
	return dservice.BrowserState{
		Native: true,
		Annotation: &dservice.BrowserAnnotation{
			Armed:  len(f.armed) > 0 && f.armed[len(f.armed)-1],
			Result: f.result,
		},
	}, true, nil
}

// The mode route arms and disarms through the strict body and answers
// the status, annotation field included.
func TestAnnotateMode(t *testing.T) {
	svc := &annotateModeService{}
	for _, armed := range []bool{true, false} {
		body := `{"armed":` + strconv.FormatBool(armed) + `}`
		w := call(t, svc, http.MethodPut, "/api/conversations/c_1/browser/annotate/mode", body)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"annotation"`) {
			t.Fatalf("armed %v: status %d: %s", armed, w.Code, w.Body)
		}
	}
	if len(svc.armed) != 2 || !svc.armed[0] || svc.armed[1] {
		t.Fatalf("armed = %v", svc.armed)
	}
}

// armed must be a JSON boolean; anything else — including a missing
// key, null, a number, a string, or an unknown sibling field — is a
// 400 before the service runs.
func TestAnnotateModeRefusesBadBodies(t *testing.T) {
	for _, body := range []string{
		`{"armed":"yes"}`, `{"armed":1}`, `{"armed":null}`, `{}`,
		`{"armed":true,"extra":1}`, `{"armed":true} {"armed":false}`, `not-json`,
	} {
		svc := &annotateModeService{}
		w := call(t, svc, http.MethodPut, "/api/conversations/c_1/browser/annotate/mode", body)
		if w.Code != 400 || len(svc.armed) != 0 {
			t.Fatalf("%s: status %d, armed %v", body, w.Code, svc.armed)
		}
	}
}

// A service refusal — no live lease — is the problem response.
func TestAnnotateModeConflict(t *testing.T) {
	svc := &annotateModeService{modeErr: apperror.New(http.StatusConflict,
		"annotate mode is driven by the live view outside Desktop", nil)}
	w := call(t, svc, http.MethodPut, "/api/conversations/c_1/browser/annotate/mode", `{"armed":true}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "live view") {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

// The status DTO carries annotation.result verbatim — the page
// card's answer rides the same annotation object.
func TestStatusAnnotationResult(t *testing.T) {
	svc := &annotateModeService{result: &dservice.BrowserAnnotationResult{
		Seq: 3, Action: "add", Comment: "looks wrong", Screenshot: true,
	}}
	w := call(t, svc, http.MethodGet, "/api/conversations/c_1/browser", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(),
		`"result":{"seq":3,"action":"add","comment":"looks wrong","screenshot":true}`) {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

// The chromedp status shape is unchanged: no annotation key without a
// native lease.
func TestStatusWithoutAnnotationField(t *testing.T) {
	svc := &fakeService{open: true, state: dservice.BrowserState{
		Page: dservice.BrowserPage{URL: "https://example.com/"},
	}}
	w := call(t, svc, http.MethodGet, "/api/conversations/c_1/browser", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "annotation") {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

// recordingService records the four control routes' calls and answers a
// status carrying the live recording, like the App does once one runs.
type recordingService struct {
	Service
	started, paused, resumed, stopped int
	env                               string
	startErr, stepErr, stopErr        error
	state                             dservice.BrowserState
	meta                              drepo.RecordingMeta
	reader                            drepo.RecordingReader
	recErr                            error
}

func (f *recordingService) StartRecording(_ context.Context, _, env string) (drepo.RecordingMeta, error) {
	f.started++
	f.env = env
	return f.meta, f.startErr
}
func (f *recordingService) PauseRecording(string) error {
	f.paused++
	return f.stepErr
}
func (f *recordingService) ResumeRecording(string) error {
	f.resumed++
	return f.stepErr
}
func (f *recordingService) StopRecording(string) (drepo.RecordingMeta, error) {
	f.stopped++
	return f.meta, f.stopErr
}
func (f *recordingService) Status(context.Context, string) (dservice.BrowserState, bool, error) {
	return f.state, true, nil
}
func (f *recordingService) Recording(_, _ string) (drepo.RecordingReader, error) {
	return f.reader, f.recErr
}

func recordingState() dservice.BrowserState {
	return dservice.BrowserState{
		Page:      dservice.BrowserPage{URL: "https://example.com/"},
		Recording: &dservice.BrowserRecording{ID: "rec_1", Status: "recording"},
	}
}

// The four controls take no body, call one App method each, and answer
// the status — recording field included.
func TestRecordingControlsAnswerStatus(t *testing.T) {
	svc := &recordingService{state: recordingState(), meta: drepo.RecordingMeta{ID: "rec_1", Status: "recording"}}
	for _, tc := range []struct {
		path string
		want func(*recordingService) int
	}{
		{"/api/conversations/c_1/recording/start", func(s *recordingService) int { return s.started }},
		{"/api/conversations/c_1/recording/pause", func(s *recordingService) int { return s.paused }},
		{"/api/conversations/c_1/recording/resume", func(s *recordingService) int { return s.resumed }},
		{"/api/conversations/c_1/recording/stop", func(s *recordingService) int { return s.stopped }},
	} {
		w := call(t, svc, http.MethodPost, tc.path, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"open":true`) ||
			!strings.Contains(w.Body.String(), `"recording":{"id":"rec_1","status":"recording"}`) {
			t.Fatalf("%s: status %d: %s", tc.path, w.Code, w.Body)
		}
		if tc.want(svc) != 1 {
			t.Fatalf("%s: calls %+v", tc.path, svc)
		}
	}
	if svc.env != "" {
		t.Fatalf("env = %q", svc.env)
	}
}

// A stray body is refused before the service runs — the controls take
// no payload.
func TestRecordingRoutesRefuseBodies(t *testing.T) {
	for _, path := range []string{
		"/api/conversations/c_1/recording/start",
		"/api/conversations/c_1/recording/pause",
		"/api/conversations/c_1/recording/resume",
		"/api/conversations/c_1/recording/stop",
	} {
		svc := &recordingService{}
		w := call(t, svc, http.MethodPost, path, `{"env":"x"}`)
		if w.Code != 400 || !strings.Contains(w.Body.String(), "recording routes take no body") {
			t.Fatalf("%s: status %d: %s", path, w.Code, w.Body)
		}
		if svc.started+svc.paused+svc.resumed+svc.stopped != 0 {
			t.Fatalf("%s: service ran: %+v", path, svc)
		}
	}
}

// The service's problems pass through with their exact texts — the
// same codes the WS record frames answer.
func TestRecordingControlProblems(t *testing.T) {
	for _, tc := range []struct {
		name, path, body string
		err              error
		want             int
		text             string
	}{
		{"no browser", "/api/conversations/c_1/recording/start", "",
			apperror.NewCoded(apperror.StatusConflict, "conflict", "the thread has no browser open", nil), 409, "the thread has no browser open"},
		{"already running", "/api/conversations/c_1/recording/start", "",
			apperror.New(409, "a recording is already running in this thread", nil), 409, "a recording is already running in this thread"},
		{"native no tab", "/api/conversations/c_1/recording/start", "",
			apperror.New(http.StatusNotFound, "the desktop browser preview has no open tab", nil), 404, "the desktop browser preview has no open tab"},
		{"pause none", "/api/conversations/c_1/recording/pause", "",
			apperror.New(409, "no recording is running in this thread", nil), 409, "no recording is running in this thread"},
		{"pause paused", "/api/conversations/c_1/recording/pause", "",
			apperror.New(409, "the recording cannot do that now: recording is paused", nil), 409, "recording is paused"},
		{"resume running", "/api/conversations/c_1/recording/resume", "",
			apperror.New(409, "the recording cannot do that now: recording is recording", nil), 409, "recording is recording"},
		{"stop none", "/api/conversations/c_1/recording/stop", "",
			apperror.New(409, "no recording is running in this thread", nil), 409, "no recording is running in this thread"},
	} {
		svc := &recordingService{startErr: tc.err, stepErr: tc.err, stopErr: tc.err}
		w := call(t, svc, http.MethodPost, tc.path, tc.body)
		if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatalf("%s: status %d: %s", tc.name, w.Code, w.Body)
		}
	}
}

// The status read carries recording in both modes — the same {id,
// status} the websocket state frame sends — and omits it when none runs.
func TestStatusRecordingField(t *testing.T) {
	for _, native := range []bool{false, true} {
		svc := &fakeService{open: true, state: dservice.BrowserState{
			Native:    native,
			Recording: &dservice.BrowserRecording{ID: "rec_9", Status: "paused"},
		}}
		w := call(t, svc, http.MethodGet, "/api/conversations/c_1/browser", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"recording":{"id":"rec_9","status":"paused"}`) {
			t.Fatalf("native %v: status %d: %s", native, w.Code, w.Body)
		}
	}
	svc := &fakeService{open: true, state: recordingState()}
	svc.state.Recording = nil
	w := call(t, svc, http.MethodGet, "/api/conversations/c_1/browser", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "recording") {
		t.Fatalf("no recording: status %d: %s", w.Code, w.Body)
	}
}

// The network sidecar pages like the events route.
type networkReaderFake struct {
	drepo.RecordingReader
	lines []json.RawMessage
	next  int64
	done  bool
}

func (f *networkReaderFake) Network(int64, int) ([]json.RawMessage, int64, bool) {
	return f.lines, f.next, f.done
}

func TestRecordingNetwork(t *testing.T) {
	svc := &recordingService{reader: &networkReaderFake{
		lines: []json.RawMessage{json.RawMessage(`{"stage":"request","url":"https://x.test/"}`)},
		next:  7, done: true,
	}}
	w := call(t, svc, http.MethodGet, "/api/conversations/c_1/recordings/rec_1/network?after=3&limit=50", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"stage":"request"`) ||
		!strings.Contains(w.Body.String(), `"next":7`) || !strings.Contains(w.Body.String(), `"done":true`) {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

// loginService records the owner login routes' calls: the offer
// decision and the autofill pick.
type loginService struct {
	Service
	convID, offerID, loginID string
	save                     bool
	username, password       *string
	decideErr, autofillErr   error
	autofillFilled           bool
	state                    dservice.BrowserState
	open                     bool
}

func (f *loginService) DecideLogin(_ context.Context, convID, id string, save bool, u, p *string) error {
	f.convID, f.offerID, f.save, f.username, f.password = convID, id, save, u, p
	return f.decideErr
}

func (f *loginService) Autofill(_ context.Context, convID, id string) (bool, error) {
	f.convID, f.loginID = convID, id
	return f.autofillFilled, f.autofillErr
}

func (f *loginService) Status(context.Context, string) (dservice.BrowserState, bool, error) {
	return f.state, f.open, nil
}

// The offer decision takes the WS login frame's body, forwards it, and
// answers the status — the pane's save/dismiss in both modes.
func TestLoginOfferRoute(t *testing.T) {
	svc := &loginService{open: true, state: dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://x.test/"}}}
	w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/login-offer",
		`{"id":"offer_1","save":true,"username":"u2","password":"p2"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"open":true`) {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if svc.convID != "c_1" || svc.offerID != "offer_1" || !svc.save ||
		svc.username == nil || *svc.username != "u2" || svc.password == nil || *svc.password != "p2" {
		t.Fatalf("decide args = %+v", svc)
	}

	// A dismiss needs only id and save; the optional fields stay nil.
	svc = &loginService{open: true}
	w = call(t, svc, http.MethodPost, "/api/conversations/c_2/browser/login-offer", `{"id":"offer_2","save":false}`)
	if w.Code != 200 || svc.convID != "c_2" || svc.offerID != "offer_2" || svc.save ||
		svc.username != nil || svc.password != nil {
		t.Fatalf("dismiss = %d %+v", w.Code, svc)
	}
}

// Bad bodies and out-of-range fields are 400s before the service runs;
// the service's own problem passes through.
func TestLoginOfferRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, body, text string
	}{
		{"unknown field", `{"id":"o","save":true,"extra":1}`, "matching the schema"},
		{"missing id", `{"save":true}`, "id must be"},
		{"long id", `{"id":"` + strings.Repeat("x", 129) + `","save":true}`, "id must be"},
		{"long username", `{"id":"o","save":true,"username":"` + strings.Repeat("u", 257) + `"}`, "username must be"},
		{"long password", `{"id":"o","save":true,"password":"` + strings.Repeat("p", 1025) + `"}`, "password must be"},
	} {
		svc := &loginService{}
		w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/login-offer", tc.body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatalf("%s: status %d: %s", tc.name, w.Code, w.Body)
		}
	}

	svc := &loginService{decideErr: apperror.NewNotFoundError("login offer", nil)}
	w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/login-offer", `{"id":"offer_x","save":true}`)
	if w.Code != 404 || !strings.Contains(w.Body.String(), "login offer") {
		t.Fatalf("service problem: status %d: %s", w.Code, w.Body)
	}
}

// The autofill pick takes no body, answers the status when the form
// filled, and the chromedp 409 text when it did not.
func TestAutofillRoute(t *testing.T) {
	svc := &loginService{open: true, autofillFilled: true,
		state: dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://x.test/"}}}
	w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/logins/login_9/autofill", "")
	if w.Code != 200 || svc.convID != "c_1" || svc.loginID != "login_9" ||
		!strings.Contains(w.Body.String(), `"open":true`) {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}

	svc = &loginService{autofillFilled: false}
	w = call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/logins/login_9/autofill", "")
	if w.Code != 409 || !strings.Contains(w.Body.String(), "the page has no login form to fill") {
		t.Fatalf("unfilled = %d: %s", w.Code, w.Body)
	}

	// A stray body is refused.
	svc = &loginService{autofillFilled: true}
	w = call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/logins/login_9/autofill", `{"x":1}`)
	if w.Code != 400 || svc.loginID != "" {
		t.Fatalf("body = %d: %s", w.Code, w.Body)
	}

	svc = &loginService{autofillErr: apperror.NewNotFoundError("saved login login_9", nil)}
	w = call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/logins/login_9/autofill", "")
	if w.Code != 404 {
		t.Fatalf("unknown login = %d: %s", w.Code, w.Body)
	}
}

// The status read carries loginOffer in both modes — the same object
// the websocket state frame sends — and omits it when none waits.
func TestStatusLoginOfferField(t *testing.T) {
	offer := &dservice.BrowserLoginOffer{ID: "offer_1", Origin: "https://x.test", Username: "jane"}
	for _, native := range []bool{false, true} {
		svc := &fakeService{open: true, state: dservice.BrowserState{
			Native:     native,
			LoginOffer: offer,
		}}
		w := call(t, svc, http.MethodGet, "/api/conversations/c_1/browser", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(),
			`"loginOffer":{"id":"offer_1","origin":"https://x.test","username":"jane"}`) {
			t.Fatalf("native %v: status %d: %s", native, w.Code, w.Body)
		}
	}
	svc := &fakeService{open: true, state: dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://x.test/"}}}
	w := call(t, svc, http.MethodGet, "/api/conversations/c_1/browser", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "loginOffer") {
		t.Fatalf("no offer: status %d: %s", w.Code, w.Body)
	}
}

// securityService records the certificate-trust and auth-answer calls
// and answers the status read.
type securityService struct {
	Service
	convID, host string
	auth         appbrowser.AuthAnswer
	certErr      error
	authErr      error
	state        dservice.BrowserState
	open         bool
}

func (f *securityService) TrustCertificate(_ context.Context, convID, host string) (dservice.BrowserState, bool, error) {
	f.convID, f.host = convID, host
	return f.state, f.open, f.certErr
}

func (f *securityService) AnswerAuth(_ context.Context, convID string, in appbrowser.AuthAnswer) (dservice.BrowserState, bool, error) {
	f.convID, f.auth = convID, in
	return f.state, f.open, f.authErr
}

func (f *securityService) Status(context.Context, string) (dservice.BrowserState, bool, error) {
	return f.state, f.open, nil
}

// The certificate trust takes {host, trust}: trust must be true, unknown
// fields refuse, and the use case's own problem passes through. Either
// way the status answers.
func TestCertificateRoute(t *testing.T) {
	svc := &securityService{open: true, state: dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://x.test/"}}}
	w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/certificate", `{"host":"bad.test","trust":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"open":true`) {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if svc.convID != "c_1" || svc.host != "bad.test" {
		t.Fatalf("trust args = %+v", svc)
	}

	for _, tc := range []struct {
		name, body, text string
	}{
		{"trust false", `{"host":"bad.test","trust":false}`, "browser certificate trust must be true"},
		{"trust missing", `{"host":"bad.test"}`, "browser certificate trust must be true"},
		{"unknown field", `{"host":"bad.test","trust":true,"extra":1}`, "matching the schema"},
	} {
		svc := &securityService{}
		w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/certificate", tc.body)
		if w.Code != 400 || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatalf("%s: status %d: %s", tc.name, w.Code, w.Body)
		}
		if svc.host != "" {
			t.Fatalf("%s reached the service", tc.name)
		}
	}

	svc = &securityService{certErr: apperror.New(http.StatusConflict,
		"the desktop browser has no untrusted certificate for that host on this tab", nil)}
	w = call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/certificate", `{"host":"bad.test","trust":true}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "no untrusted certificate") {
		t.Fatalf("service problem: status %d: %s", w.Code, w.Body)
	}
}

// The auth answer decodes into the application's input unchanged — the
// use case owns every refusal, and its problem passes through.
func TestAuthRoute(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       appbrowser.AuthAnswer
	}{
		{"cancel", `{"id":"p1","cancel":true}`, appbrowser.AuthAnswer{ID: "p1", Cancel: true}},
		{"typed", `{"id":"p2","username":"u","password":"p"}`, appbrowser.AuthAnswer{ID: "p2", Username: "u", Password: "p"}},
		{"typed save", `{"id":"p3","username":"u","password":"p","save":true}`, appbrowser.AuthAnswer{ID: "p3", Username: "u", Password: "p", Save: true}},
		{"saved login", `{"id":"p4","loginId":"login_1"}`, appbrowser.AuthAnswer{ID: "p4", LoginID: "login_1"}},
	} {
		svc := &securityService{open: true, state: dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://x.test/"}}}
		w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/auth", tc.body)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"open":true`) {
			t.Fatalf("%s: status %d: %s", tc.name, w.Code, w.Body)
		}
		if svc.convID != "c_1" || svc.auth != tc.want {
			t.Fatalf("%s: auth = %+v", tc.name, svc.auth)
		}
	}

	// The use case's refusals answer with their own status and message —
	// delivery adds none of its own.
	for _, tc := range []struct {
		name, body string
		status     int
		text       string
		err        error
	}{
		{"save with cancel", `{"id":"p","cancel":true,"save":true}`, 400, "browser sign-in cancel takes no credentials",
			apperror.NewCoded(http.StatusBadRequest, "invalid_argument", "browser sign-in cancel takes no credentials", nil)},
		{"login id plus username", `{"id":"p","loginId":"l","username":"u"}`, 400, "browser sign-in takes a saved login or a typed login, not both",
			apperror.NewCoded(http.StatusBadRequest, "invalid_argument", "browser sign-in takes a saved login or a typed login, not both", nil)},
		{"no answer kind", `{"id":"p"}`, 400, "browser sign-in needs a username and a password",
			apperror.NewCoded(http.StatusBadRequest, "invalid_argument", "browser sign-in needs a username and a password", nil)},
		{"saved login missing", `{"id":"p","loginId":"login_x"}`, 404, "the saved login is not found",
			apperror.New(http.StatusNotFound, "the saved login is not found", nil)},
		{"no browser session", `{"id":"p","cancel":true}`, 404, "browser session not found",
			apperror.NewNotFoundError("browser session", nil)},
	} {
		svc := &securityService{authErr: tc.err}
		w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/auth", tc.body)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatalf("%s: status %d: %s", tc.name, w.Code, w.Body)
		}
	}

	// An unknown field refuses before the service runs.
	svc := &securityService{}
	w := call(t, svc, http.MethodPost, "/api/conversations/c_1/browser/auth", `{"id":"p","cancel":true,"extra":1}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "matching the schema") || svc.auth.ID != "" {
		t.Fatalf("unknown field: %d %s", w.Code, w.Body)
	}
}

// The status read carries certificate and authPrompt — the certificate
// is desktop-native only, the prompt waits in both modes; both absent
// when none waits.
func TestStatusSecurityFields(t *testing.T) {
	st := dservice.BrowserState{
		Certificate: &dservice.BrowserCertificate{Host: "bad.test", Code: "net::ERR_CERT_AUTHORITY_INVALID"},
		AuthPrompt:  &dservice.BrowserAuthPrompt{ID: "p1", Origin: "https://login.test", Realm: "Members"},
	}
	for _, native := range []bool{false, true} {
		svc := &fakeService{open: true, state: dservice.BrowserState{Native: native}}
		svc.state.Certificate = st.Certificate
		svc.state.AuthPrompt = st.AuthPrompt
		w := call(t, svc, http.MethodGet, "/api/conversations/c_1/browser", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(),
			`"certificate":{"host":"bad.test","code":"net::ERR_CERT_AUTHORITY_INVALID"}`) ||
			!strings.Contains(w.Body.String(),
				`"authPrompt":{"id":"p1","origin":"https://login.test","realm":"Members"}`) {
			t.Fatalf("native %v: status %d: %s", native, w.Code, w.Body)
		}
	}
	svc := &fakeService{open: true, state: dservice.BrowserState{Page: dservice.BrowserPage{URL: "https://x.test/"}}}
	w := call(t, svc, http.MethodGet, "/api/conversations/c_1/browser", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "certificate") || strings.Contains(w.Body.String(), "authPrompt") {
		t.Fatalf("none pending: status %d: %s", w.Code, w.Body)
	}
}
