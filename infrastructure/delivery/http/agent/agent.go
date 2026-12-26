// Package agent is the WebUI boundary for external agents: list, read,
// full-replace PUT, delete, host discovery, and the model list the picker
// shows under each agent. Environment values never cross outward — views
// carry each variable's name and stored reference only.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/gin-gonic/gin"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Service is the agent management surface. *appagent.AgentApp satisfies it.
type Service interface {
	List(ctx context.Context) ([]appagent.View, error)
	Get(ctx context.Context, id string) (appagent.View, error)
	Upsert(ctx context.Context, in appagent.Input) (appagent.View, error)
	// Catalog is the wizard's offer for this host: the curated harnesses and
	// the platform whose install step applies.
	Catalog() appagent.Catalog
	// Probe proves a candidate definition without storing it — the wizard's
	// gate before Upsert.
	Probe(ctx context.Context, in appagent.ProbeInput) (appagent.ProbeResult, error)
	Delete(ctx context.Context, id string) error
	Detect(ctx context.Context) ([]appagent.Candidate, error)
	ImportDetected(ctx context.Context) ([]appagent.View, error)
	Models(ctx context.Context, id string) ([]appagent.Model, error)
	// ModelList is the stored catalog. It does not start the agent.
	ModelList(ctx context.Context, id string) (appagent.ModelList, error)
	// Options reports the session options the agent offers — its modes and
	// config options — before any room exists.
	Options(ctx context.Context, id, modelID string) ([]dservice.AgentOption, dservice.OptionsState, dservice.OptionsSource, error)
	Status(ctx context.Context, id string) (appagent.Status, error)
	Authenticate(ctx context.Context, id, methodID string) error
	Logout(ctx context.Context, id string) error
	Restart(ctx context.Context, id string) error
	// UpdateStatus is the agent's installation standing against the
	// published version; the first read starts a background check.
	UpdateStatus(ctx context.Context, id string) (appagent.UpdateStatus, error)
	// StartUpdate accepts an explicit install of the available update.
	StartUpdate(ctx context.Context, id string) (appagent.UpdateStatus, error)
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.GET("/agents", s.list)
	api.GET("/agents/detect", s.detect)
	api.GET("/agents/catalog", s.catalog)
	api.POST("/agents/import", s.importDetected)
	api.POST("/agents/probe", s.probe)
	api.GET("/agents/:id", s.get)
	api.GET("/agents/:id/models", s.models)
	api.GET("/agents/:id/options", s.options)
	api.GET("/agents/:id/status", s.status)
	api.GET("/agents/:id/update", s.updateStatus)
	api.POST("/agents/:id/update", s.startUpdate)
	api.POST("/agents/:id/authenticate", s.authenticate)
	api.POST("/agents/:id/logout", s.act((Service).Logout))
	api.POST("/agents/:id/restart", s.act((Service).Restart))
	api.PUT("/agents/:id", s.put)
	api.DELETE("/agents/:id", s.delete)
}

type server struct{ svc Service }

type listBody[T any] struct {
	Data []T `json:"data"`
}

func (s *server) list(c *gin.Context) {
	views, err := s.svc.List(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, listBody[appagent.View]{Data: views})
}

func (s *server) get(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	v, err := s.svc.Get(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, v)
}

// putBody is the full agent document. Env maps names to a new secret value
// or the stored ref to keep; a name left out is removed.
type putBody struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	Policy  string            `json:"policy"`
	// AutoStart keeps the agent's process running; Defaults are the session
	// options its rooms start with, as an ordered list of {id, value} picks.
	AutoStart bool            `json:"autoStart"`
	Defaults  json.RawMessage `json:"defaults"`
}

func (s *server) put(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body putBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	var defaults valueobject.ConfigSelections
	if body.Defaults != nil {
		dec := json.NewDecoder(bytes.NewReader(body.Defaults))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&defaults); err != nil {
			transport.WriteProblem(c, 400, "invalid_argument", "defaults must be an array of {id,value} entries")
			return
		}
	}
	v, err := s.svc.Upsert(c.Request.Context(), appagent.Input{
		ID: id, Name: body.Name, Command: body.Command, Args: body.Args, Env: body.Env, Policy: body.Policy,
		AutoStart: body.AutoStart, Defaults: defaults,
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, v)
}

func (s *server) delete(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	if err := s.svc.Delete(c.Request.Context(), id); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}

// catalogInstallStepView is one platform's install step: kind says whether
// text is a shell command the owner copies ("command") or a page they open
// ("download"); an empty text means the vendor publishes none for that
// platform and the wizard shows DocsURL.
type catalogInstallStepView struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// catalogInstallView is the vendor's install step per platform.
type catalogInstallView struct {
	Darwin  catalogInstallStepView `json:"darwin"`
	Linux   catalogInstallStepView `json:"linux"`
	Windows catalogInstallStepView `json:"windows"`
}

// catalogView is the wire shape of one curated harness entry.
type catalogView struct {
	ID         string             `json:"id"`
	Label      string             `json:"label"`
	Binaries   []string           `json:"binaries"`
	Install    catalogInstallView `json:"install"`
	Login      string             `json:"login"`
	ACPArgs    []string           `json:"acpArgs"`
	FreeLabel  string             `json:"freeLabel"`
	QuotaNote  string             `json:"quotaNote"`
	TermsNote  string             `json:"termsNote"`
	DocsURL    string             `json:"docsUrl"`
	VerifiedAt string             `json:"verifiedAt"`
}

// catalogBody is the catalog with the platform it was answered for. The
// wizard renders the install step for that platform, not for the browser's.
type catalogBody struct {
	HostPlatform string        `json:"hostPlatform"`
	Data         []catalogView `json:"data"`
}

// catalog answers the harnesses the first-run wizard may offer. They are
// app knowledge, not owner state: nothing here reads a record, starts an
// agent, or installs anything.
func (s *server) catalog(c *gin.Context) {
	cat := s.svc.Catalog()
	data := make([]catalogView, 0, len(cat.Entries))
	for _, e := range cat.Entries {
		data = append(data, catalogView{
			ID: e.ID, Label: e.Label, Binaries: e.Binaries,
			Install: catalogInstallView{
				Darwin:  catalogInstallStepView{Kind: e.Install.Darwin.Kind, Text: e.Install.Darwin.Text},
				Linux:   catalogInstallStepView{Kind: e.Install.Linux.Kind, Text: e.Install.Linux.Text},
				Windows: catalogInstallStepView{Kind: e.Install.Windows.Kind, Text: e.Install.Windows.Text},
			},
			Login: e.Login, ACPArgs: e.ACPArgs, FreeLabel: e.FreeLabel,
			QuotaNote: e.QuotaNote, TermsNote: e.TermsNote, DocsURL: e.DocsURL, VerifiedAt: e.VerifiedAt,
		})
	}
	c.JSON(200, catalogBody{HostPlatform: cat.HostPlatform, Data: data})
}

func (s *server) detect(c *gin.Context) {
	out, err := s.svc.Detect(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, listBody[appagent.Candidate]{Data: out})
}

// probeBody is the definition the wizard or CLI wants proven before it is
// registered — a stored agent id, or the candidate command, args, and
// environment a PUT would store. The use case owns the exactly-one rule.
type probeBody struct {
	ID      string            `json:"id"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

func (s *server) probe(c *gin.Context) {
	var body probeBody
	if !transport.DecodeJSON(c, &body) {
		return
	}
	out, err := s.svc.Probe(c.Request.Context(), appagent.ProbeInput{
		ID: body.ID, Command: body.Command, Args: body.Args, Env: body.Env,
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, out)
}

func (s *server) importDetected(c *gin.Context) {
	out, err := s.svc.ImportDetected(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, listBody[appagent.View]{Data: out})
}

func (s *server) models(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	out, err := s.svc.ModelList(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, toModelCatalog(out))
}

// catalogDefaultWire is the model a turn uses when the catalog is unknown.
type catalogDefaultWire struct {
	ID string `json:"id"`
	By string `json:"by"`
}

// modelCatalogWire is the ModelCatalog document. Data is present only for
// a known catalog, and an empty slice there means the runtime offers no
// models. Unknown omits data; an empty list is not that answer.
type modelCatalogWire struct {
	Status  string              `json:"status"`
	Source  string              `json:"source"`
	Data    *[]appagent.Model   `json:"data,omitempty"`
	Default *catalogDefaultWire `json:"default,omitempty"`
	Reason  string              `json:"reason,omitempty"`
}

func toModelCatalog(in appagent.ModelList) modelCatalogWire {
	w := modelCatalogWire{Status: in.Status, Source: in.Source, Reason: in.Reason}
	if in.Status == "known" {
		rows := in.Models
		if rows == nil {
			rows = []appagent.Model{}
		}
		w.Data = &rows
		return w
	}
	w.Default = &catalogDefaultWire{ID: in.DefaultID, By: in.DefaultBy}
	w.Reason = in.Reason
	return w
}

// options answers the agent's own session options — modes and config —
// so the picker can show them before a thread exists. Values are the
// agent's; a room's overrides are read from the conversation instead.
func (s *server) options(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	out, state, source, err := s.svc.Options(c.Request.Context(), id, strings.TrimSpace(c.Query("modelId")))
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{"data": out, "status": state, "source": source})
}

func (s *server) status(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	out, err := s.svc.Status(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, out)
}

// updateStatus answers the agent's installation standing; the first read
// starts a background check and later reads poll it.
func (s *server) updateStatus(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	out, err := s.svc.UpdateStatus(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, out)
}

// startUpdate accepts an explicit install; it takes no body and answers
// 202 with the same shape once the operation is claimed.
func (s *server) startUpdate(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	out, err := s.svc.StartUpdate(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(202, out)
}

func (s *server) authenticate(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body struct {
		MethodID string `json:"methodId"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	if err := s.svc.Authenticate(c.Request.Context(), id, body.MethodID); err != nil {
		transport.RespondError(c, err)
		return
	}
	c.Status(204)
}

// act serves a bodiless POST that runs one action on the agent.
func (s *server) act(do func(Service, context.Context, string) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := transport.PathID(c)
		if !ok {
			return
		}
		if err := do(s.svc, c.Request.Context(), id); err != nil {
			transport.RespondError(c, err)
			return
		}
		c.Status(204)
	}
}
