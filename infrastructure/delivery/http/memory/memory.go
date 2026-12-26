// Package memory is the WebUI memory boundary: the owner lists, searches,
// writes, verifies, marks stale, forgets, restores, and deletes memories,
// and reviews the memories suggested from compacted threads.
package memory

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"

	appmemory "github.com/jahrulnr/nusashell/application/memory"
	appprofile "github.com/jahrulnr/nusashell/application/profile"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Service is the memory use case. *appmemory.App satisfies it.
type Service interface {
	List(ctx context.Context, f appmemory.Filter) ([]appmemory.View, int, error)
	Create(ctx context.Context, in appmemory.OwnerInput) (appmemory.View, error)
	Update(ctx context.Context, id string, in appmemory.OwnerInput) (appmemory.View, error)
	Act(ctx context.Context, id, action, reason string) (appmemory.View, error)
	Delete(ctx context.Context, id string) error
	Proposals(ctx context.Context, status string, offset, limit int) (appmemory.ProposalList, error)
	DecideProposal(ctx context.Context, id, action string, edit *appmemory.ProposalEdit) (appmemory.ProposalView, error)
	Reset(ctx context.Context, scope, project string) (appmemory.ResetResult, error)
	ResetSummary(ctx context.Context) (appmemory.ResetSummary, error)
	Maintenance(ctx context.Context, now time.Time) (appmemory.MaintenanceView, error)
	StartMaintenance(ctx context.Context, now time.Time) error
	ShortMemory(ctx context.Context) (*aggregate.ShortMemory, error)
	ForgetTopic(ctx context.Context, id string) (bool, error)
	Learned(ctx context.Context) (appmemory.LearnedView, error)
	ForgetLearned(ctx context.Context, id string) (bool, error)
	PromoteLearned(ctx context.Context, id string) (appprofile.View, error)
}

// Deps wires the use case; a nil Service leaves the routes unregistered.
// Jobs is the server-lifecycle context an accepted maintenance run
// borrows, so a client disconnect cannot cancel it; nil means Background.
type Deps struct {
	Service Service
	Jobs    context.Context
}

func Register(api *gin.RouterGroup, d Deps) {
	if d.Service == nil {
		return
	}
	jobs := d.Jobs
	if jobs == nil {
		jobs = context.Background()
	}
	s := &server{svc: d.Service, jobs: jobs}
	api.GET("/memories", s.list)
	api.POST("/memories", s.create)
	api.PUT("/memories/:id", s.update)
	api.POST("/memories/:id/actions", s.act)
	api.DELETE("/memories/:id", s.delete)
	api.DELETE("/memories", s.reset)
	api.GET("/memories/reset-summary", s.resetSummary)
	api.GET("/memory-suggestions", s.proposals)
	api.POST("/memory-suggestions/:id/actions", s.decide)
	api.GET("/memory/maintenance", s.maintenance)
	api.POST("/memory/maintenance/run", s.maintenanceRun)
	api.GET("/memory/short", s.short)
	api.DELETE("/memory/short/topics/:id", s.forgetTopic)
	api.GET("/memory/learned", s.learned)
	api.DELETE("/memory/learned/:id", s.forgetLearned)
	api.POST("/memory/learned/:id/promote", s.promoteLearned)
}

type server struct {
	svc  Service
	jobs context.Context
}

// list answers one page of the memories matching the filter, newest
// first — or most relevant first with q.
func (s *server) list(c *gin.Context) {
	offset, limit, ok := transport.ParsePageParams(c, 50, 200)
	if !ok {
		return
	}
	items, total, err := s.svc.List(c.Request.Context(), appmemory.Filter{
		Scope: c.Query("scope"), Machine: c.Query("machine"), Type: c.Query("type"), Status: c.Query("status"), Query: c.Query("q"), ID: c.Query("id"),
		Offset: offset, Limit: limit,
	})
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{
		"data": items,
		"page": transport.PageMeta{Offset: offset, Limit: limit, Total: total, HasMore: offset+len(items) < total},
	})
}

func (s *server) create(c *gin.Context) {
	var body appmemory.OwnerInput
	if !transport.DecodeJSON(c, &body) {
		return
	}
	v, err := s.svc.Create(c.Request.Context(), body)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(201, v)
}

func (s *server) update(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body appmemory.OwnerInput
	if !transport.DecodeJSON(c, &body) {
		return
	}
	v, err := s.svc.Update(c.Request.Context(), id, body)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, v)
}

func (s *server) act(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	v, err := s.svc.Act(c.Request.Context(), id, body.Action, body.Reason)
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

// reset clears one project's memories and suggestions, or every scope's.
// The query is parsed strictly at the edge: a malformed escape, a repeated
// scope or project, or "project" beside scope=all — even an empty
// project= — is a 400 here, because c.Query cannot tell an absent
// parameter from an empty one and would silently read the second as the
// first.
func (s *server) reset(c *gin.Context) {
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		transport.WriteProblem(c, 400, "invalid_argument", "the reset query could not be parsed")
		return
	}
	scopes, projects := q["scope"], q["project"]
	if len(scopes) > 1 || len(projects) > 1 {
		transport.WriteProblem(c, 400, "invalid_argument", "scope and project may each appear once")
		return
	}
	scope, project := "", ""
	if len(scopes) == 1 {
		scope = scopes[0]
	}
	projectSet := len(projects) == 1
	if projectSet {
		project = projects[0]
	}
	if scope == "all" && projectSet {
		transport.WriteProblem(c, 400, "invalid_argument", `scope "all" takes no project`)
		return
	}
	res, err := s.svc.Reset(c.Request.Context(), scope, project)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, res)
}

// resetSummary answers what a reset would remove, for the confirm dialog.
func (s *server) resetSummary(c *gin.Context) {
	sum, err := s.svc.ResetSummary(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, sum)
}

// proposals answers one page of suggestions — "pending" (the default) or
// "decided" — how many match the status, and how many wait for the owner.
func (s *server) proposals(c *gin.Context) {
	offset, limit, ok := transport.ParsePageParams(c, 50, 200)
	if !ok {
		return
	}
	list, err := s.svc.Proposals(c.Request.Context(), c.Query("status"), offset, limit)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, gin.H{
		"data":    list.Items,
		"page":    transport.PageMeta{Offset: offset, Limit: limit, Total: list.Total, HasMore: offset+len(list.Items) < list.Total},
		"pending": list.Pending,
	})
}

// decide accepts or dismisses a suggestion; an accept may carry the
// owner's edit.
func (s *server) decide(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	var body struct {
		Action string                  `json:"action"`
		Edit   *appmemory.ProposalEdit `json:"edit"`
	}
	if !transport.DecodeJSON(c, &body) {
		return
	}
	v, err := s.svc.DecideProposal(c.Request.Context(), id, body.Action, body.Edit)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, v)
}

// maintenanceDTO is the nightly pass's state: times in Unix ms, 0 when
// never.
type maintenanceDTO struct {
	At            string `json:"at"`
	LastRunAt     int64  `json:"lastRunAt"`
	LastRunStatus string `json:"lastRunStatus"`
	LastRunError  string `json:"lastRunError"`
	NextRunAt     int64  `json:"nextRunAt"`
}

func unixMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// maintenance answers the pass's schedule and last outcome; the time is
// read once per request.
func (s *server) maintenance(c *gin.Context) {
	v, err := s.svc.Maintenance(c.Request.Context(), time.Now())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, maintenanceDTO{
		At:            v.At,
		LastRunAt:     unixMs(v.LastRunAt),
		LastRunStatus: v.LastRunStatus.String(),
		LastRunError:  v.LastRunError,
		NextRunAt:     unixMs(v.NextRunAt),
	})
}

// maintenanceRun starts the pass in the background on the server's
// lifecycle context: 202 when it started, 409 while one runs. Memory-off
// or a missing utility model is a skipped run, not an error.
func (s *server) maintenanceRun(c *gin.Context) {
	err := s.svc.StartMaintenance(s.jobs, time.Now())
	switch {
	case err == nil:
		c.Status(http.StatusAccepted)
	case errors.Is(err, appmemory.ErrMaintenanceRunning):
		transport.RespondError(c, apperror.New(http.StatusConflict, appmemory.ErrMaintenanceRunning.Error(), err))
	default:
		transport.RespondError(c, err)
	}
}

// shortTopicDTO is one short-memory topic as the owner reads it: the
// weight is the raw number the pass keeps, no rounding on the wire.
type shortTopicDTO struct {
	ID       string  `json:"id"`
	Label    string  `json:"label"`
	Summary  string  `json:"summary"`
	Weight   float64 `json:"weight"`
	DaysSeen int     `json:"daysSeen"`
	LastSeen string  `json:"lastSeen"`
}

// short answers the owner's whole short memory in Top order — the set is
// capped at ShortMemoryMaxTopics, so there is no paging and an empty set
// is an empty array, never null.
func (s *server) short(c *gin.Context) {
	sm, err := s.svc.ShortMemory(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	topics := sm.Top(aggregate.ShortMemoryMaxTopics)
	out := make([]shortTopicDTO, len(topics))
	for i, t := range topics {
		out[i] = shortTopicDTO{
			ID: t.ID(), Label: t.Label(), Summary: t.Summary(),
			Weight: t.Weight(), DaysSeen: t.DaysSeen(), LastSeen: t.LastSeen(),
		}
	}
	c.JSON(200, gin.H{"topics": out})
}

// forgetTopic deletes one short-memory topic. ForgetTopic waits out a
// running pass, so the pass cannot save the topic back; a gone id is a
// 404, a malformed one the path check's 400.
func (s *server) forgetTopic(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	removed, err := s.svc.ForgetTopic(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if !removed {
		transport.RespondError(c, apperror.New(http.StatusNotFound, "no such short-memory topic", nil))
		return
	}
	c.Status(http.StatusNoContent)
}

// learned answers the owner's learned lines split by kind, with whether
// learning is on; the stored lists answer either way.
func (s *server) learned(c *gin.Context) {
	v, err := s.svc.Learned(c.Request.Context())
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, v)
}

// forgetLearned deletes one learned line; a gone id is a 404.
func (s *server) forgetLearned(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	removed, err := s.svc.ForgetLearned(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	if !removed {
		transport.RespondError(c, apperror.New(http.StatusNotFound, "no such learned line", nil))
		return
	}
	c.Status(http.StatusNoContent)
}

// promoteLearned moves one learned line into the owner profile — user.md
// for about, soul.md for style — and answers the updated profile view.
// The use case owns the 413/409/404 mapping.
func (s *server) promoteLearned(c *gin.Context) {
	id, ok := transport.PathID(c)
	if !ok {
		return
	}
	v, err := s.svc.PromoteLearned(c.Request.Context(), id)
	if err != nil {
		transport.RespondError(c, err)
		return
	}
	c.JSON(200, v)
}
