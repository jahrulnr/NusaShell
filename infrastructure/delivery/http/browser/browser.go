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
	Reload(ctx context.Context, convID string, hard bool) error
	StopLoading(ctx context.Context, convID string) error
	SetDevicePreset(ctx context.Context, convID, preset string) error
	SetZoom(ctx context.Context, convID string, percent int) error
	Find(ctx context.Context, convID, query string, step int) (dservice.BrowserFind, error)
	Profile(ctx context.Context, convID, profile string) (appbrowser.Result, error)
	Tabs(ctx context.Context, convID string) ([]dservice.BrowserTab, error)
	TabIcon(ctx context.Context, convID, tab, icon string) (dservice.BrowserIcon, error)
	// OpenTab opens a tab on url — or activates the one already holding it
	// when reuse says so — and reports whether a tab was opened.
	OpenTab(ctx context.Context, convID, url string, reuse bool) (bool, error)
	// OpenDocumentTab opens a local file's document tab for the owner —
	// the held one selected, else a new one — and reports whether a tab
	// was opened.
	OpenDocumentTab(ctx context.Context, convID, path string) (bool, error)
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
	Annotate(ctx context.Context, convID string, in appbrowser.AnnotateInput) (appbrowser.AnnotationPick, error)
	PreviewAnnotate(ctx context.Context, convID string, x, y float64) (dservice.BrowserMarkPreview, error)
	ClearAnnotate(ctx context.Context, convID string)
	SetAnnotateMode(ctx context.Context, convID string, armed bool, theme string) (appbrowser.Result, error)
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
	api.PUT("/conversations/:id/browser/zoom", s.setZoom)
	api.POST("/conversations/:id/browser/find", s.find)
	api.GET("/browser/profiles", s.profiles)
	api.PUT("/browser/profiles/:name", s.saveProfile)
	api.POST("/browser/profiles/:name/restart", s.restartProfile)
	api.DELETE("/browser/profiles/:name", s.deleteProfile)
	api.GET("/browser/import-sources", s.importSources)
	api.POST("/browser/imports", s.importProfile)
	api.PUT("/conversations/:id/browser/profile", s.switchProfile)
	api.GET("/conversations/:id/browser/tabs", s.tabs)
	api.POST("/conversations/:id/browser/tabs", s.newTab)
	api.GET("/conversations/:id/browser/tabs/:tab/icon/:icon", s.tabIcon)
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
	out := gin.H{"open": true, "native": st.Native, "page": st.Page, "device": st.Device, "lease": st.Lease, "profile": st.Profile, "tabs": st.Tabs, "agentOpened": st.AgentOpened}
	if st.Annotation != nil {
		out["annotation"] = st.Annotation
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

// reload reloads the current tab — hard bypasses the browser cache when
// the body's hard is true; an empty body reloads normally. It answers as
// status does.
func (s *server) reload(c *gin.Context) {
	var body struct {
		Hard bool `json:"hard"`
	}
	if c.Request.ContentLength != 0 && !transport.DecodeJSON(c, &body) {
		return
	}
	if err := s.svc.Reload(c.Request.Context(), c.Param("id"), body.Hard); err != nil {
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

// setZoom sets the page zoom and answers as status does.
func (s *server) setZoom(c *gin.Context) {
	var body struct {
		Percent int `json:"percent"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if err := s.svc.SetZoom(c.Request.Context(), c.Param("id"), body.Percent); err != nil {
		transport.RespondError(c, err)
		return
	}
	s.status(c)
}

// find marks a text's matches in the page and answers the count and the
// current one.
func (s *server) find(c *gin.Context) {
	var body struct {
		Query string `json:"query"`
		Step  int    `json:"step"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	found, err := s.svc.Find(c.Request.Context(), c.Param("id"), body.Query, body.Step)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, found)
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

// tabIcon answers a tab's site icon. The bytes come from the site, so they
// are served only as an image: a tab opened on this address runs nothing.
func (s *server) tabIcon(c *gin.Context) {
	icon, err := s.svc.TabIcon(c.Request.Context(), c.Param("id"), c.Param("tab"), c.Param("icon"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Data(http.StatusOK, icon.MediaType, icon.Data)
}

// newTab opens a tab, on the address or file given, and answers the
// state with it active. With reuse, a tab already holding the address
// becomes active instead, and the answer is 200 rather than 201. The
// load is not waited on, so a slow page answers at once; when the
// thread has no browser yet the tab becomes its first. The body names
// exactly one of url or path.
func (s *server) newTab(c *gin.Context) {
	var body struct {
		URL   string `json:"url"`
		Path  string `json:"path"`
		Reuse bool   `json:"reuse"`
	}
	if c.Request.ContentLength != 0 && !transport.DecodeJSON(c, &body) {
		return
	}
	if body.URL != "" && body.Path != "" {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument",
			"Send either a url or a path.")
		return
	}
	var opened bool
	var err error
	if body.Path != "" {
		opened, err = s.svc.OpenDocumentTab(c.Request.Context(), c.Param("id"), body.Path)
	} else {
		opened, err = s.svc.OpenTab(c.Request.Context(), c.Param("id"), body.URL, body.Reuse)
	}
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	status := http.StatusCreated
	if !opened {
		status = http.StatusOK
	}
	s.stateData(c, status)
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
		Armed *bool           `json:"armed"`
		Theme json.RawMessage `json:"theme"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if body.Armed == nil {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "armed must be a boolean")
		return
	}
	var theme string
	if *body.Armed {
		if err := json.Unmarshal(body.Theme, &theme); err != nil || (theme != "dark" && theme != "light") {
			transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", `theme must be "dark" or "light"`)
			return
		}
	} else if len(body.Theme) > 0 {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_argument", "theme goes only with armed: true")
		return
	}
	if _, err := s.svc.SetAnnotateMode(c.Request.Context(), c.Param("id"), *body.Armed, theme); err != nil {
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
