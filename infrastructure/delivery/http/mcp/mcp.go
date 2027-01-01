// Package httpmcp is the HTTP side of the agents' MCP relay: an agent's
// `nusashell mcp run <server>` child lists and calls a built-in server's
// tools here, authorized by its thread's token instead of a login.
package httpmcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// Deps are the grants, the servers on offer, and the per-call guard a
// contact-scoped turn's bundled call passes through.
type Deps struct {
	Grants   *deliverymcp.Grants
	Catalogs []deliverymcp.Catalog
	// Guard judges one scoped call before it runs: ctx is the bound
	// request context, turn the grant's scope (the turn's context), and
	// server/tool/args the real call's. "" runs the call; anything else
	// is the refusal text the agent reads as the call's failed result.
	Guard func(ctx, turn context.Context, server, tool string, args json.RawMessage) string
	// Hooks runs the owner's tool hooks around one relayed call (ADR-0023 §8).
	// A non-empty refusal is the call's failed result and nothing runs. after
	// is called once with the call's output and answers what the hooks add to
	// that same result, "" for nothing. Nil runs no hooks.
	Hooks func(ctx, turn context.Context, convID, server, tool string, args json.RawMessage) (refusal string, after func(output string, failed bool) string)
}

// Register mounts GET and POST /api/mcp/:server. Nil grants leave them
// unregistered.
func Register(api *gin.RouterGroup, d Deps) {
	if d.Grants == nil {
		return
	}
	s := &server{d: d}
	api.GET("/mcp/:server", s.list)
	api.POST("/mcp/:server", s.call)
}

type server struct{ d Deps }

// resolve finds the caller's grant and the server it asks for. A
// contact-scoped grant may name only the servers its rules delegate —
// the same decision the turn's tool gate makes, checked per request.
func (s *server) resolve(c *gin.Context) (deliverymcp.Grant, deliverymcp.Catalog, bool) {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	grant, known := s.d.Grants.Resolve(strings.TrimSpace(token))
	if !ok || !known {
		transport.WriteProblem(c, http.StatusUnauthorized, "unauthenticated", "unknown thread token")
		return deliverymcp.Grant{}, deliverymcp.Catalog{}, false
	}
	for _, cat := range s.d.Catalogs {
		if cat.Name != c.Param("server") {
			continue
		}
		if grant.Scope != nil {
			rules, scoped := dservice.ContactAccessFrom(grant.Scope)
			if !scoped || !rules.AllowsMCPServer(cat.Name, true, "") {
				transport.WriteProblem(c, http.StatusForbidden, "mcp_access", "this contact cannot use "+cat.Name)
				return deliverymcp.Grant{}, deliverymcp.Catalog{}, false
			}
		}
		return grant, cat, true
	}
	transport.WriteProblem(c, http.StatusNotFound, "not_found", "no MCP server "+c.Param("server"))
	return deliverymcp.Grant{}, deliverymcp.Catalog{}, false
}

func (s *server) list(c *gin.Context) {
	grant, cat, ok := s.resolve(c)
	if !ok {
		return
	}
	ctx, release := grant.Bind(c.Request.Context())
	defer release()
	tools := cat.Tools
	if cat.FilterTools != nil {
		filtered, err := cat.FilterTools(ctx, grant.ConversationID, cat.Tools)
		if err != nil {
			transport.WriteProblem(c, http.StatusInternalServerError, "internal", "could not list tools")
			return
		}
		tools = filtered
	}
	c.JSON(http.StatusOK, gin.H{"name": cat.Name, "tools": tools})
}

// call runs one tool. A failed tool is a 200 with an error result, so the
// agent reads why.
func (s *server) call(c *gin.Context) {
	grant, cat, ok := s.resolve(c)
	if !ok {
		return
	}
	ctx, release := grant.Bind(c.Request.Context())
	defer release()
	var body struct {
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
		KeepAlive bool            `json:"keepAlive"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Tool == "" {
		transport.WriteProblem(c, http.StatusBadRequest, "invalid_request", "body needs tool and arguments")
		return
	}
	if body.KeepAlive {
		ctx = mcp.WithKeepAlive(ctx)
	}
	// A known tool is judged before it runs: the turn's guard first (a
	// contact-scoped grant only), then the owner's tool hooks around the call
	// itself (ADR-0023 §8). An unknown tool spends neither — CallWithHint
	// answers it as before.
	var after func(output string, failed bool) string
	if cat.Has(body.Tool) {
		server, tool, args := cat.Name, body.Tool, body.Arguments
		if cat.Target != nil {
			server, tool, args = cat.Target(ctx, body.Tool, body.Arguments)
		}
		if grant.Scope != nil {
			denied := "error: tool not permitted"
			if s.d.Guard != nil {
				denied = s.d.Guard(ctx, grant.Scope, server, tool, args)
			}
			if denied != "" {
				c.JSON(http.StatusOK, mcp.ErrorResult(denied))
				return
			}
		}
		if s.d.Hooks != nil {
			var refusal string
			refusal, after = s.d.Hooks(ctx, grant.Scope, grant.ConversationID, server, tool, args)
			if refusal != "" {
				c.JSON(http.StatusOK, mcp.ErrorResult(refusal))
				return
			}
			if ctx.Err() != nil {
				// The request ended while the pre hooks ran: the tool never
				// runs.
				c.JSON(http.StatusOK, mcp.ErrorResult("the call was canceled"))
				return
			}
		}
	}
	res, err := cat.CallWithHint(ctx, grant.ConversationID, body.Tool, body.Arguments)
	if err != nil {
		res = mcp.ErrorResult(err.Error())
	}
	if res.Content == nil {
		res.Content = []mcp.Content{}
	}
	// What the post hooks add rides the same result as one more text content;
	// the content the tool produced is not changed.
	if after != nil {
		if added := after(res.Text(), res.IsError); added != "" {
			res.Content = append(res.Content, mcp.Content{Type: "text", Text: added})
		}
	}
	c.JSON(http.StatusOK, res)
}
