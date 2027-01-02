// Package httpplugin is the HTTP boundary for plugins and plugin marketplaces.
package httpplugin

import (
	"context"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	appplugin "github.com/jahrulnr/nusashell/application/plugin"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the plugin use case. *appplugin.App satisfies it.
type Service interface {
	List(ctx context.Context) ([]appplugin.View, error)
	Get(ctx context.Context, id valueobject.PluginID) (appplugin.View, error)
	Install(ctx context.Context, source valueobject.PluginSource, marketplace string) (appplugin.View, error)
	InstallFromMarketplace(ctx context.Context, market, plugin string, choice appplugin.InstallChoice) (appplugin.View, error)
	Enable(ctx context.Context, id valueobject.PluginID) (appplugin.EnableResult, error)
	Disable(ctx context.Context, id valueobject.PluginID) (appplugin.View, error)
	Update(ctx context.Context, id valueobject.PluginID) (appplugin.View, bool, error)
	Configure(ctx context.Context, id valueobject.PluginID, set map[string]string, unset []string) (appplugin.View, error)
	AllowHooks(ctx context.Context, id valueobject.PluginID, digest string) (appplugin.View, error)
	StopHooks(ctx context.Context, id valueobject.PluginID) (appplugin.View, error)
	ListAccounts(ctx context.Context, id valueobject.PluginID, query string, limit, offset int) (appplugin.AccountPage, error)
	SaveAccount(ctx context.Context, id valueobject.PluginID, alias string, input appplugin.AccountInput, create bool) (appplugin.AccountView, error)
	RemoveAccount(ctx context.Context, id valueobject.PluginID, alias string) error
	StartProgram(ctx context.Context, id valueobject.PluginID) (appplugin.View, error)
	Uninstall(ctx context.Context, id valueobject.PluginID, keepData bool) error
	Marketplaces(ctx context.Context) ([]appplugin.MarketplaceView, error)
	Suggested(ctx context.Context) ([]valueobject.SuggestedMarketplace, error)
	Entries(ctx context.Context, q appplugin.EntryQuery) (appplugin.EntryPage, error)
	Release(ctx context.Context, market, ref, version string) (appplugin.EntryRow, error)
	Tool(ctx context.Context, tool string) (dservice.ToolOffer, error)
	InstallTool(ctx context.Context, tool string) (dservice.ToolOffer, error)
	AddMarketplace(ctx context.Context, source valueobject.PluginSource) (appplugin.MarketplaceView, error)
	Marketplace(ctx context.Context, name string) (appplugin.MarketplaceView, error)
	RefreshMarketplace(ctx context.Context, name string) (appplugin.MarketplaceView, error)
	RemoveMarketplace(ctx context.Context, name string) error
}

// Register mounts /api/plugins and /api/plugin-marketplaces; nil leaves them unregistered.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.GET("/plugins", s.list)
	api.POST("/plugins", s.install)
	api.GET("/plugins/:id", s.get)
	api.POST("/plugins/:id/enable", s.enable)
	api.POST("/plugins/:id/disable", s.disable)
	api.POST("/plugins/:id/update", s.update)
	api.PATCH("/plugins/:id/config", s.configure)
	api.POST("/plugins/:id/hooks/allow", s.allowHooks)
	api.POST("/plugins/:id/hooks/block", s.blockHooks)
	api.GET("/plugins/:id/accounts", s.listAccounts)
	api.POST("/plugins/:id/accounts", s.createAccount)
	api.PATCH("/plugins/:id/accounts/:account", s.updateAccount)
	api.DELETE("/plugins/:id/accounts/:account", s.deleteAccount)
	api.POST("/plugins/:id/program", s.program)
	api.DELETE("/plugins/:id", s.remove)
	api.GET("/plugin-marketplaces", s.marketplaces)
	api.POST("/plugin-marketplaces", s.addMarketplace)
	api.GET("/plugin-marketplaces/:name", s.marketplace)
	api.GET("/plugin-entries", s.entries)
	api.GET("/plugin-releases", s.release)
	api.GET("/plugin-tools/:tool", s.tool)
	api.POST("/plugin-tools/:tool/install", s.installTool)
	api.POST("/plugin-marketplaces/:name/refresh", s.refreshMarketplace)
	api.DELETE("/plugin-marketplaces/:name", s.removeMarketplace)
}

type server struct{ svc Service }

func pluginID(c *gin.Context) (valueobject.PluginID, bool) {
	id, err := valueobject.ParsePluginID(c.Param("id"))
	if err != nil {
		transport.RespondError(c, apperror.New(400, "plugin id is name@marketplace", err))
		return valueobject.PluginID{}, false
	}
	return id, true
}

func (s *server) list(c *gin.Context) {
	list, err := s.svc.List(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if list == nil {
		list = []appplugin.View{}
	}
	c.JSON(http.StatusOK, gin.H{"data": list})
}

func (s *server) get(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	v, err := s.svc.Get(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

func (s *server) install(c *gin.Context) {
	var body struct {
		Source      *valueobject.PluginSource `json:"source"`
		Marketplace string                    `json:"marketplace"`
		Name        string                    `json:"name"`
		Version     string                    `json:"version"`
		AcceptScan  bool                      `json:"acceptScan"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		transport.RespondError(c, apperror.New(400, "invalid body", err))
		return
	}
	var v appplugin.View
	var err error
	switch {
	case body.Source != nil && body.Marketplace == "" && body.Name == "":
		if body.Source.Kind == enum.PluginSourceBuiltin || body.Source.Kind.Registry() {
			err = apperror.New(400, "a "+body.Source.Kind.String()+" plugin is installed by marketplace and name", nil)
			break
		}
		if validateErr := body.Source.Validate(); validateErr != nil {
			err = apperror.New(400, "invalid plugin source: "+validateErr.Error(), validateErr)
			break
		}
		v, err = s.svc.Install(c.Request.Context(), *body.Source, "")
	case body.Source == nil && body.Marketplace != "" && body.Name != "":
		v, err = s.svc.InstallFromMarketplace(c.Request.Context(), body.Marketplace, body.Name, appplugin.InstallChoice{Version: body.Version, AcceptScan: body.AcceptScan})
	default:
		err = apperror.New(400, "body is either {source} or {marketplace, name}", nil)
	}
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusCreated, v)
}

func (s *server) enable(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	v, err := s.svc.Enable(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

func (s *server) disable(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	v, err := s.svc.Disable(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

func (s *server) update(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	v, upToDate, err := s.svc.Update(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"view": v, "upToDate": upToDate})
}

// allowHooks takes {"digest": "…"} — the content digest the owner read the
// plugin's commands for (ADR-0023 §9) — and answers the plugin view.
func (s *server) allowHooks(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	var body struct {
		Digest string `json:"digest"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	v, err := s.svc.AllowHooks(c.Request.Context(), id, body.Digest)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

// blockHooks withdraws the answer a plugin's hooks were allowed for and
// answers the plugin view; it is idempotent and takes no body.
func (s *server) blockHooks(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	v, err := s.svc.StopHooks(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

func (s *server) configure(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	var body struct {
		Set   map[string]string `json:"set"`
		Unset []string          `json:"unset"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		transport.RespondError(c, apperror.New(400, "invalid body", err))
		return
	}
	if body.Set == nil {
		body.Set = map[string]string{}
	}
	v, err := s.svc.Configure(c.Request.Context(), id, body.Set, body.Unset)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

// listAccounts pages an account-scoped plugin's accounts: q filters by
// account id or stored setting, limit defaults to 25 and caps at 100.
func (s *server) listAccounts(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	limit := 25
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			transport.RespondError(c, apperror.New(400, "limit is a non-negative integer", nil))
			return
		}
		if n > 100 {
			n = 100
		} else if n == 0 {
			n = 25
		}
		limit = n
	}
	offset := 0
	if raw := c.Query("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			transport.RespondError(c, apperror.New(400, "offset is a non-negative integer", nil))
			return
		}
		offset = n
	}
	page, err := s.svc.ListAccounts(c.Request.Context(), id, c.Query("q"), limit, offset)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}

func (s *server) createAccount(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	var input appplugin.AccountInput
	if err := c.ShouldBindJSON(&input); err != nil {
		transport.RespondError(c, apperror.New(400, "invalid body", err))
		return
	}
	if input.ID == "" {
		transport.RespondError(c, apperror.New(400, "account id is required", nil))
		return
	}
	view, err := s.svc.SaveAccount(c.Request.Context(), id, input.ID, input, true)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusCreated, view)
}

func (s *server) updateAccount(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	var input appplugin.AccountInput
	if err := c.ShouldBindJSON(&input); err != nil {
		transport.RespondError(c, apperror.New(400, "invalid body", err))
		return
	}
	if input.ID != "" {
		transport.RespondError(c, apperror.New(400, "account id cannot be changed", nil))
		return
	}
	view, err := s.svc.SaveAccount(c.Request.Context(), id, c.Param("account"), input, false)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

func (s *server) deleteAccount(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	if err := s.svc.RemoveAccount(c.Request.Context(), id, c.Param("account")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// program starts the pinned program's download; the answer is the view with
// program.state "installing" while it runs in the background.
func (s *server) program(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	v, err := s.svc.StartProgram(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, v)
}

func (s *server) remove(c *gin.Context) {
	id, ok := pluginID(c)
	if !ok {
		return
	}
	keepData := false
	if raw := c.Query("keepData"); raw != "" {
		var err error
		keepData, err = strconv.ParseBool(raw)
		if err != nil {
			transport.RespondError(c, apperror.New(400, "keepData is true or false", err))
			return
		}
	}
	if err := s.svc.Uninstall(c.Request.Context(), id, keepData); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) marketplaces(c *gin.Context) {
	list, err := s.svc.Marketplaces(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if list == nil {
		list = []appplugin.MarketplaceView{}
	}
	suggested, err := s.svc.Suggested(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if suggested == nil {
		suggested = []valueobject.SuggestedMarketplace{}
	}
	c.JSON(http.StatusOK, gin.H{"data": list, "suggested": suggested})
}

func (s *server) tool(c *gin.Context) {
	offer, err := s.svc.Tool(c.Request.Context(), c.Param("tool"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, offer)
}

func (s *server) installTool(c *gin.Context) {
	offer, err := s.svc.InstallTool(c.Request.Context(), c.Param("tool"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, offer)
}

// entries pages through the catalogs: limit defaults to 50 and caps at 100.
func (s *server) entries(c *gin.Context) {
	q := appplugin.EntryQuery{Marketplace: c.Query("marketplace"), Text: c.Query("q"), Category: c.Query("category"), Tier: c.Query("tier"), All: c.Query("all") == "true", Uninstalled: c.Query("uninstalled") == "true", Kind: c.Query("kind"), Cursor: c.Query("cursor"), Limit: 50}
	for name, value := range map[string]*int{"limit": &q.Limit, "offset": &q.Offset} {
		raw := c.Query(name)
		if raw == "" {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			transport.RespondError(c, apperror.New(400, name+" is a non-negative integer", nil))
			return
		}
		*value = n
	}
	if q.Limit == 0 {
		q.Limit = 50
	}
	q.Limit = min(q.Limit, 100)
	page, err := s.svc.Entries(c.Request.Context(), q)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}

// release answers one package of a registry as it is right now, for the owner to
// read before the install.
func (s *server) release(c *gin.Context) {
	if c.Query("marketplace") == "" || c.Query("ref") == "" {
		transport.RespondError(c, apperror.New(400, "marketplace and ref are required", nil))
		return
	}
	row, err := s.svc.Release(c.Request.Context(), c.Query("marketplace"), c.Query("ref"), c.Query("version"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, row)
}

func (s *server) addMarketplace(c *gin.Context) {
	var body struct {
		Source valueobject.PluginSource `json:"source"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		transport.RespondError(c, apperror.New(400, "invalid body", err))
		return
	}
	if body.Source.Kind == enum.PluginSourceBuiltin {
		transport.RespondError(c, apperror.New(400, "a builtin marketplace ships with NusaShell and cannot be added", nil))
		return
	}
	if err := body.Source.Validate(); err != nil {
		transport.RespondError(c, apperror.New(400, "invalid plugin source: "+err.Error(), err))
		return
	}
	v, err := s.svc.AddMarketplace(c.Request.Context(), body.Source)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusCreated, v)
}

func (s *server) marketplace(c *gin.Context) {
	v, err := s.svc.Marketplace(c.Request.Context(), c.Param("name"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

func (s *server) refreshMarketplace(c *gin.Context) {
	v, err := s.svc.RefreshMarketplace(c.Request.Context(), c.Param("name"))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

func (s *server) removeMarketplace(c *gin.Context) {
	if err := s.svc.RemoveMarketplace(c.Request.Context(), c.Param("name")); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
