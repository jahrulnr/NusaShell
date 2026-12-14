// Package memory is the WebUI memory boundary: the owner lists, searches,
// writes, verifies, marks stale, forgets, restores, and deletes memories,
// and reviews the memories suggested from compacted threads.
package memory

import (
	"context"
	"net/url"

	"github.com/gin-gonic/gin"

	appmemory "github.com/jahrulnr/nusashell/application/memory"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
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
}

// Register mounts the routes under /api. A nil service registers nothing.
func Register(api *gin.RouterGroup, svc Service) {
	if svc == nil {
		return
	}
	s := &server{svc: svc}
	api.GET("/memories", s.list)
	api.POST("/memories", s.create)
	api.PUT("/memories/:id", s.update)
	api.POST("/memories/:id/actions", s.act)
	api.DELETE("/memories/:id", s.delete)
	api.DELETE("/memories", s.reset)
	api.GET("/memories/reset-summary", s.resetSummary)
	api.GET("/memory-suggestions", s.proposals)
	api.POST("/memory-suggestions/:id/actions", s.decide)
}

type server struct{ svc Service }

// list answers one page of the memories matching the filter, newest
// first — or most relevant first with q.
func (s *server) list(c *gin.Context) {
	offset, limit, ok := transport.ParsePageParams(c, 50, 200)
	if !ok {
		return
	}
	items, total, err := s.svc.List(c.Request.Context(), appmemory.Filter{
		Scope: c.Query("scope"), Type: c.Query("type"), Status: c.Query("status"), Query: c.Query("q"),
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
