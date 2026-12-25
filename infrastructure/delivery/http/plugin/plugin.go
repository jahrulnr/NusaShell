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
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the plugin use case. *appplugin.App satisfies it.
type Service interface {
	List(ctx context.Context) ([]appplugin.View, error)
	Get(ctx context.Context, id valueobject.PluginID) (appplugin.View, error)
	Install(ctx context.Context, source valueobject.PluginSource, marketplace string) (appplugin.View, error)
	InstallFromMarketplace(ctx context.Context, market, plugin string) (appplugin.View, error)
	Enable(ctx context.Context, id valueobject.PluginID) (appplugin.EnableResult, error)
	Disable(ctx context.Context, id valueobject.PluginID) (appplugin.View, error)
	Update(ctx context.Context, id valueobject.PluginID) (appplugin.View, bool, error)
	Configure(ctx context.Context, id valueobject.PluginID, set map[string]string, unset []string) (appplugin.View, error)
	StartProgram(ctx context.Context, id valueobject.PluginID) (appplugin.View, error)
	Uninstall(ctx context.Context, id valueobject.PluginID, keepData bool) error
	Marketplaces(ctx context.Context) ([]appplugin.MarketplaceView, error)
	Suggested(ctx context.Context) ([]valueobject.SuggestedMarketplace, error)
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
	api.POST("/plugins/:id/program", s.program)
	api.DELETE("/plugins/:id", s.remove)
	api.GET("/plugin-marketplaces", s.marketplaces)
	api.POST("/plugin-marketplaces", s.addMarketplace)
	api.GET("/plugin-marketplaces/:name", s.marketplace)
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
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		transport.RespondError(c, apperror.New(400, "invalid body", err))
		return
	}
	var v appplugin.View
	var err error
	switch {
	case body.Source != nil && body.Marketplace == "" && body.Name == "":
		if body.Source.Kind == enum.PluginSourceBuiltin {
			err = apperror.New(400, "a builtin plugin is installed by marketplace and name", nil)
			break
		}
		if validateErr := body.Source.Validate(); validateErr != nil {
			err = apperror.New(400, "invalid plugin source: "+validateErr.Error(), validateErr)
			break
		}
		v, err = s.svc.Install(c.Request.Context(), *body.Source, "")
	case body.Source == nil && body.Marketplace != "" && body.Name != "":
		v, err = s.svc.InstallFromMarketplace(c.Request.Context(), body.Marketplace, body.Name)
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
