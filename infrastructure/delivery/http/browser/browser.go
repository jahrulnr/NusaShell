// Package httpbrowser serves a thread's browser state, the browser
// profiles, closing a session, and installing the browser itself. The
// live view is a WebSocket (see delivery/websocket).
package httpbrowser

import (
	"context"
	"encoding/json"
	"unicode/utf8"

	"strconv"
	"strings"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"net/http"

	"github.com/gin-gonic/gin"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Service is the browser use case. *appbrowser.App satisfies it.
type Service interface {
	Start(ctx context.Context, convID, url string) error
	Status(ctx context.Context, convID string) (dservice.BrowserState, bool, error)
	History(ctx context.Context, convID string, step int) (appbrowser.Result, error)
	Reload(ctx context.Context, convID string) error
	StopLoading(ctx context.Context, convID string) error
	SetDevicePreset(ctx context.Context, convID, preset string) error
	Profile(ctx context.Context, convID, profile string) (appbrowser.Result, error)
	Tabs(ctx context.Context, convID string) ([]dservice.BrowserTab, error)
	NewTab(ctx context.Context, convID, url string) (appbrowser.Result, error)
	SelectTab(ctx context.Context, convID, id string) (appbrowser.Result, error)
	CloseTab(ctx context.Context, convID, id string) error
	Profiles() []dservice.BrowserProfile
	SaveProfile(ctx context.Context, name string, s valueobject.BrowserProfileSettings) (dservice.BrowserProfile, error)
	RestartProfile(name string) error
	DeleteProfile(ctx context.Context, name string) error
	ImportSources() ([]valueobject.BrowserImportSource, error)
	Import(ctx context.Context, req dservice.BrowserImportRequest) (dservice.BrowserImportResult, error)
	Close(convID string)
	PageLogins(ctx context.Context, convID string) ([]appbrowser.LoginView, error)
	Logins(ctx context.Context, profile string) ([]appbrowser.LoginView, error)
	DeleteLogin(ctx context.Context, id string) error
	DecideLogin(ctx context.Context, convID, id string, save bool, username, password *string) error
	TrustCertificate(ctx context.Context, convID, host string) (dservice.BrowserState, bool, error)
	AnswerAuth(ctx context.Context, convID string, in appbrowser.AuthAnswer) (dservice.BrowserState, bool, error)
	Autofill(ctx context.Context, convID, id string) (bool, error)
	PageConsole(ctx context.Context, convID string) ([]appbrowser.ConsoleEntry, error)
	RunScript(ctx context.Context, convID, expression string) (json.RawMessage, error)
	Visited(ctx context.Context, profile, query string, limit int) ([]drepo.BrowserVisit, error)
	Recordings(convID string) []drepo.RecordingMeta
	Recording(convID, id string) (drepo.RecordingReader, error)
	StartRecording(ctx context.Context, convID, env string) (drepo.RecordingMeta, error)
	PauseRecording(convID string) error
	ResumeRecording(convID string) error
	StopRecording(convID string) (drepo.RecordingMeta, error)
	Annotate(ctx context.Context, convID string, in appbrowser.AnnotateInput) (appbrowser.AnnotationPick, error)
	PreviewAnnotate(ctx context.Context, convID string, x, y float64) (dservice.BrowserMarkPreview, error)
	ClearAnnotate(ctx context.Context, convID string)
	SetAnnotateMode(ctx context.Context, convID string, armed bool) (appbrowser.Result, error)
	InstallOffer() (dservice.BrowserInstallOffer, error)
	Install(ctx context.Context, method string) (appbrowser.InstallResult, error)
}

// Register mounts the routes; nil leaves them unregistered.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.GET("/conversations/:id/browser", s.status)
	api.POST("/conversations/:id/browser", s.start)
	api.POST("/conversations/:id/browser/history", s.historyStep)
	api.POST("/conversations/:id/browser/reload", s.reload)
	api.POST("/conversations/:id/browser/stop", s.stopLoading)
	api.PUT("/conversations/:id/browser/device", s.setDevice)
	api.GET("/browser/profiles", s.profiles)
	api.PUT("/browser/profiles/:name", s.saveProfile)
	api.POST("/browser/profiles/:name/restart", s.restartProfile)
	api.DELETE("/browser/profiles/:name", s.deleteProfile)
	api.GET("/browser/import-sources", s.importSources)
	api.POST("/browser/imports", s.importProfile)
	api.PUT("/conversations/:id/browser/profile", s.switchProfile)
	api.GET("/conversations/:id/browser/tabs", s.tabs)
	api.POST("/conversations/:id/browser/tabs", s.newTab)
	api.PUT("/conversations/:id/browser/tabs/:tab/active", s.selectTab)
	api.DELETE("/conversations/:id/browser/tabs/:tab", s.closeTab)
	api.GET("/browser/install", s.installOffer)
	api.POST("/browser/install", s.install)
	api.GET("/conversations/:id/browser/logins", s.pageLogins)
	api.POST("/conversations/:id/browser/login-offer", s.loginOffer)
	api.POST("/conversations/:id/browser/certificate", s.certificate)
	api.POST("/conversations/:id/browser/auth", s.authAnswer)
	api.POST("/conversations/:id/browser/logins/:login/autofill", s.autofill)
	api.GET("/browser/logins", s.logins)
	api.GET("/browser/history", s.history)
	api.GET("/conversations/:id/browser/console", s.console)
	api.POST("/conversations/:id/browser/eval", s.eval)
	api.DELETE("/browser/logins/:id", s.deleteLogin)
	api.POST("/conversations/:id/recording/start", s.recordingStart)
	api.POST("/conversations/:id/recording/pause", s.recordingPause)
	api.POST("/conversations/:id/recording/resume", s.recordingResume)
	api.POST("/conversations/:id/recording/stop", s.recordingStop)
	api.GET("/conversations/:id/recordings", s.recordings)
	api.GET("/conversations/:id/recordings/:rec/summary", s.summary)
	api.GET("/conversations/:id/recordings/:rec/events", s.events)
	api.GET("/conversations/:id/recordings/:rec/network", s.network)
	api.DELETE("/conversations/:id/browser", s.close)
	api.POST("/conversations/:id/browser/annotate", s.annotate)
	api.POST("/conversations/:id/browser/annotate/preview", s.previewAnnotate)
	api.POST("/conversations/:id/browser/annotate/clear", s.clearAnnotate)
	api.PUT("/conversations/:id/browser/annotate/mode", s.annotateMode)
}

type server struct{ svc Service }

func (s *server) status(c *gin.Context) {
	st, open, err := s.svc.Status(c.Request.Context(), c.Param("id"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if !open {
		c.JSON(http.StatusOK, gin.H{"open": false})
		return
	}
	out := gin.H{"open": true, "native": st.Native, "page": st.Page, "device": st.Device, "lease": st.Lease, "profile": st.Profile}
	if st.Native {
		out["tabs"] = st.Tabs
	}
	if st.Annotation != nil {
		out["annotation"] = st.Annotation
	}
	if st.Recording != nil {
		out["recording"] = st.Recording
	}
	if st.LoginOffer != nil {
		out["loginOffer"] = st.LoginOffer
	}
	if st.Certificate != nil {
		out["certificate"] = st.Certificate
	}
	if st.AuthPrompt != nil {
		out["authPrompt"] = st.AuthPrompt
	}
	c.JSON(http.StatusOK, out)
}

// start opens the thread's browser, on the address given if any, and
// answers as status does.
func (s *server) start(c *gin.Context) {
	var body struct {
		URL string `json:"url"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if err := s.svc.Start(c.Request.Context(), c.Param("id"), body.URL); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// historyStep moves one entry back (-1) or forward (1) in the current
// tab's history and answers as status does.
func (s *server) historyStep(c *gin.Context) {
	var body struct {
		Delta int `json:"delta"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if body.Delta != -1 && body.Delta != 1 {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument",
			"browser history delta must be -1 or 1")
		return
	}
	if _, err := s.svc.History(c.Request.Context(), c.Param("id"), body.Delta); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// reload reloads the current tab and answers as status does.
func (s *server) reload(c *gin.Context) {
	if err := s.svc.Reload(c.Request.Context(), c.Param("id")); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// stopLoading stops the current tab's load and answers as status does.
func (s *server) stopLoading(c *gin.Context) {
	if err := s.svc.StopLoading(c.Request.Context(), c.Param("id")); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// setDevice applies one named device preset — the same set the live
// view's emulate frame accepts — and answers as status does.
func (s *server) setDevice(c *gin.Context) {
	var body struct {
		Preset string `json:"preset"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	_, known := appbrowser.Presets[body.Preset]
	if body.Preset != "responsive" && !known {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument",
			"browser device preset is not one of responsive, desktop, mobile, tablet")
		return
	}
	if err := s.svc.SetDevicePreset(c.Request.Context(), c.Param("id"), body.Preset); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

func (s *server) profiles(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"data": s.svc.Profiles()})
}

// saveProfile replaces a profile's settings and answers the profile as listed.
func (s *server) saveProfile(c *gin.Context) {
	var body valueobject.BrowserProfileSettings
	if !transport.DecodeJSON(c, &body) {
		return
	}
	p, err := s.svc.SaveProfile(c.Request.Context(), c.Param("name"), body)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": p})
}

func (s *server) restartProfile(c *gin.Context) {
	if err := s.svc.RestartProfile(c.Param("name")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) deleteProfile(c *gin.Context) {
	if err := s.svc.DeleteProfile(c.Request.Context(), c.Param("name")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) importSources(c *gin.Context) {
	sources, err := s.svc.ImportSources()
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": sources})
}

// importProfile creates or replaces a profile from a browser on this host.
func (s *server) importProfile(c *gin.Context) {
	var req dservice.BrowserImportRequest
	if !transport.DecodeJSON(c, &req) {
		return
	}
	res, err := s.svc.Import(c.Request.Context(), req)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// tabs lists the thread's tabs in open order.
func (s *server) tabs(c *gin.Context) {
	list, err := s.svc.Tabs(c.Request.Context(), c.Param("id"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if list == nil {
		list = []dservice.BrowserTab{}
	}
	c.JSON(http.StatusOK, gin.H{"data": list})
}

// newTab opens a tab, on the address given if any, and answers the state with
// it active. The body is optional.
func (s *server) newTab(c *gin.Context) {
	var body struct {
		URL string `json:"url"`
	}
	if c.Request.ContentLength != 0 && !transport.DecodeJSON(c, &body) {
		return
	}
	if _, err := s.svc.NewTab(c.Request.Context(), c.Param("id"), body.URL); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.stateData(c, http.StatusCreated)
}

// selectTab makes a tab active and answers the state.
func (s *server) selectTab(c *gin.Context) {
	if _, err := s.svc.SelectTab(c.Request.Context(), c.Param("id"), c.Param("tab")); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.stateData(c, http.StatusOK)
}

func (s *server) closeTab(c *gin.Context) {
	if err := s.svc.CloseTab(c.Request.Context(), c.Param("id"), c.Param("tab")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// stateData answers the thread's browser state, as {data}.
func (s *server) stateData(c *gin.Context, status int) {
	st, _, err := s.svc.Status(c.Request.Context(), c.Param("id"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(status, gin.H{"data": st})
}

// switchProfile moves the thread's tab to another profile and answers the
// thread's browser state.
func (s *server) switchProfile(c *gin.Context) {
	var body struct {
		Profile string `json:"profile"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if _, err := s.svc.Profile(c.Request.Context(), c.Param("id"), body.Profile); err != nil {
		transport.RespondError(c, err)
		return
	}
	st, _, err := s.svc.Status(c.Request.Context(), c.Param("id"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": st})
}

// pageLogins lists the saved logins for the page the thread's tab is on.
func (s *server) pageLogins(c *gin.Context) {
	list, err := s.svc.PageLogins(c.Request.Context(), c.Param("id"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": list})
}

func (s *server) logins(c *gin.Context) {
	list, err := s.svc.Logins(c.Request.Context(), c.Query("profile"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": list})
}

// console answers what the open page logged.
func (s *server) console(c *gin.Context) {
	list, err := s.svc.PageConsole(c.Request.Context(), c.Param("id"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": list})
}

// eval runs the owner's JavaScript in the open page.
func (s *server) eval(c *gin.Context) {
	var body struct {
		Expression string `json:"expression"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	v, err := s.svc.RunScript(c.Request.Context(), c.Param("id"), body.Expression)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"value": v})
}

// history suggests pages a profile visited, for the address bar.
func (s *server) history(c *gin.Context) {
	limit, _ := strconv.Atoi(c.Query("limit"))
	list, err := s.svc.Visited(c.Request.Context(), c.Query("profile"), c.Query("q"), limit)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	out := make([]gin.H, 0, len(list))
	for _, v := range list {
		out = append(out, gin.H{"url": v.URL, "title": v.Title, "visits": v.Visits, "visitedAt": v.VisitedAt.UnixMilli()})
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (s *server) deleteLogin(c *gin.Context) {
	if err := s.svc.DeleteLogin(c.Request.Context(), c.Param("id")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// loginOffer answers the save-login question the status's loginOffer
// carries — the live view's "login" frame over REST, for the pane in
// both modes. save with edited fields stores the login; save false
// dismisses; either way the status answers.
func (s *server) loginOffer(c *gin.Context) {
	var body struct {
		ID       string  `json:"id"`
		Save     *bool   `json:"save"`
		Username *string `json:"username"`
		Password *string `json:"password"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if n := utf8.RuneCountInString(body.ID); n < 1 || n > 128 {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "id must be 1 to 128 characters")
		return
	}
	if body.Save == nil {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "save must be a boolean")
		return
	}
	if body.Username != nil && utf8.RuneCountInString(*body.Username) > 256 {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "username must be at most 256 characters")
		return
	}
	if body.Password != nil && utf8.RuneCountInString(*body.Password) > 1024 {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "password must be at most 1024 characters")
		return
	}
	if err := s.svc.DecideLogin(c.Request.Context(), c.Param("id"), body.ID, *body.Save, body.Username, body.Password); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// certificate trusts the untrusted certificate the status's certificate
// field reports — the live view's trust frame over REST. trust must be
// true; the host check and the pending-certificate rule live in the use
// case. Either way the status answers.
func (s *server) certificate(c *gin.Context) {
	var body struct {
		Host  string `json:"host"`
		Trust bool   `json:"trust"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if !body.Trust {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument",
			"browser certificate trust must be true")
		return
	}
	if _, _, err := s.svc.TrustCertificate(c.Request.Context(), c.Param("id"), body.Host); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// authAnswer answers the sign-in prompt the status's authPrompt field
// reports — cancel, a saved loginId, or typed credentials with an
// optional save. Validation lives in the use case; either way the
// status answers.
func (s *server) authAnswer(c *gin.Context) {
	var body appbrowser.AuthAnswer
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if _, _, err := s.svc.AnswerAuth(c.Request.Context(), c.Param("id"), body); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// autofill fills the picked saved login into the page — the live
// view's "autofill" frame over REST. It takes no body; a form the
// login does not fit answers the frame path's 409 text.
func (s *server) autofill(c *gin.Context) {
	if c.Request.ContentLength != 0 {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "the autofill route takes no body")
		return
	}
	filled, err := s.svc.Autofill(c.Request.Context(), c.Param("id"), c.Param("login"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if !filled {
		transport.RespondError(c, apperror.New(http.StatusConflict, "the page has no login form to fill", nil))
		return
	}
	s.status(c)
}

func (s *server) close(c *gin.Context) {
	s.svc.Close(c.Param("id"))
	c.Status(http.StatusNoContent)
}

// noBody refuses a request that carries one — the recording controls
// take no payload, and a stray body is a 400 rather than silently
// ignored. The other no-body routes ignore bodies; these do not.
func noBody(c *gin.Context) bool {
	if c.Request.ContentLength == 0 {
		return true
	}
	transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "recording routes take no body")
	return false
}

// recordingStart begins the thread's recording and answers as status does.
func (s *server) recordingStart(c *gin.Context) {
	if !noBody(c) {
		return
	}
	if _, err := s.svc.StartRecording(c.Request.Context(), c.Param("id"), ""); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// recordingPause holds the live recording and answers as status does.
func (s *server) recordingPause(c *gin.Context) {
	if !noBody(c) {
		return
	}
	if err := s.svc.PauseRecording(c.Param("id")); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// recordingResume continues a paused recording and answers as status does.
func (s *server) recordingResume(c *gin.Context) {
	if !noBody(c) {
		return
	}
	if err := s.svc.ResumeRecording(c.Param("id")); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// recordingStop finalizes the live recording and answers as status does.
func (s *server) recordingStop(c *gin.Context) {
	if !noBody(c) {
		return
	}
	if _, err := s.svc.StopRecording(c.Param("id")); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

func (s *server) recordings(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"data": s.svc.Recordings(c.Param("id"))})
}

// summary is the finished recording's summary as plain text.
func (s *server) summary(c *gin.Context) {
	r, err := s.svc.Recording(c.Param("id"), c.Param("rec"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	text, err := r.Summary()
	if err != nil {
		text = "The summary is written when the recording stops."
	}
	c.Header("Cache-Control", "no-store")
	c.String(http.StatusOK, text)
}

// events pages the recording's timeline: ?after=&limit=&types=a,b.
func (s *server) events(c *gin.Context) {
	r, err := s.svc.Recording(c.Param("id"), c.Param("rec"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	after, _ := strconv.ParseInt(c.Query("after"), 10, 64)
	limit, _ := strconv.Atoi(c.Query("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	var types []string
	if t := c.Query("types"); t != "" {
		types = strings.Split(t, ",")
	}
	events, next, done := r.Events(after, limit, types)
	if events == nil {
		events = []drepo.RecordingEvent{}
	}
	c.JSON(http.StatusOK, gin.H{"events": events, "next": next, "done": done})
}

// network pages the recording's network.jsonl sidecar — the request
// metadata the timeline's events do not carry.
func (s *server) network(c *gin.Context) {
	r, err := s.svc.Recording(c.Param("id"), c.Param("rec"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	after, _ := strconv.ParseInt(c.Query("after"), 10, 64)
	limit, _ := strconv.Atoi(c.Query("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	lines, next, done := r.Network(after, limit)
	if lines == nil {
		lines = []json.RawMessage{}
	}
	c.JSON(http.StatusOK, gin.H{"lines": lines, "next": next, "done": done})
}

// annotate marks an element (x, y), a drawn region (x, y, width,
// height), or the whole page on the live view.
func (s *server) annotate(c *gin.Context) {
	var in appbrowser.AnnotateInput
	if err := c.ShouldBindJSON(&in); err != nil {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "invalid annotate payload")
		return
	}
	pick, err := s.svc.Annotate(c.Request.Context(), c.Param("id"), in)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusCreated, pick)
}

func (s *server) previewAnnotate(c *gin.Context) {
	var in struct{ X, Y float64 }
	if err := c.ShouldBindJSON(&in); err != nil {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "invalid preview payload")
		return
	}
	pv, err := s.svc.PreviewAnnotate(c.Request.Context(), c.Param("id"), in.X, in.Y)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, pv)
}

func (s *server) clearAnnotate(c *gin.Context) {
	s.svc.ClearAnnotate(c.Request.Context(), c.Param("id"))
	c.Status(http.StatusNoContent)
}

// annotateMode arms or disarms the native in-page pick listener and
// answers as status does — the annotation field rides the same body.
func (s *server) annotateMode(c *gin.Context) {
	var body struct {
		Armed *bool `json:"armed"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if body.Armed == nil {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "armed must be a boolean")
		return
	}
	if _, err := s.svc.SetAnnotateMode(c.Request.Context(), c.Param("id"), *body.Armed); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// installOffer reports the browser executable, or the ways to get one.
func (s *server) installOffer(c *gin.Context) {
	offer, err := s.svc.InstallOffer()
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, offer)
}

// install runs one offered method and answers when it is done; the method
// id picks from a fixed list, never a command.
func (s *server) install(c *gin.Context) {
	var body struct {
		Method string `json:"method"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	res, err := s.svc.Install(c.Request.Context(), strings.TrimSpace(body.Method))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}
