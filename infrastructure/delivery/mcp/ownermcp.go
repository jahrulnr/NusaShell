package deliverymcp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	appmcp "github.com/jahrulnr/nusashell/application/mcp"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// OwnerMCPServer is the name of the agents' live window onto the owner's own
// MCP servers. Provider rooms have mcp_search and mcp_call for the same.
const OwnerMCPServer = "owner_mcp"

const ownerMCPCall = "call"

// OwnerMCPRuntime finds the owner's MCP tools as they are at the moment of
// the call.
type OwnerMCPRuntime interface {
	SearchLive(ctx context.Context, query string, limit int) appmcp.LiveCatalog
	LiveTool(ctx context.Context, ref string) (dservice.Tool, bool)
}

// OwnerMCP is the "owner_mcp" server. An agent reads its MCP servers when its
// session opens, and the protocol has no message that changes the list of a
// running one. This server is in that list from the start and never changes,
// so what the owner adds, turns on, or turns off later is reached through it
// without a new session, whatever the agent supports.
func OwnerMCP(runtime OwnerMCPRuntime) Catalog {
	type callInput struct {
		Ref       string          `json:"ref"`
		Arguments json.RawMessage `json:"arguments"`
	}
	return Catalog{
		Name:    OwnerMCPServer,
		Purpose: "Reach the owner's own MCP servers as they are right now",
		Tools: []mcp.Tool{
			{Name: "search", ReadOnly: true, Description: oneLine(`Find tools on the MCP servers the owner has connected to
				NusaShell, as they are right now. Use it when a server was added, installed, or turned on after this
				session started and its tools are not in your own tool list: no restart or reconnect is needed. The JSON
				answer has servers, each with its state (connected, starting, or failed with the error), and tools, each
				with the ref and the parameters schema that call takes. A server that is still starting answers a later
				search.`),
				InputSchema: schema(map[string]any{
					"query":       str("Words matched against server names, tool names, and descriptions. Leave it out to list only the servers and their state"),
					"max_results": num("Most tools to return (default 10, at most 50)"),
				})},
			{Name: ownerMCPCall, Description: oneLine(`Run one tool of the owner's MCP servers by the ref that search returned. When the
				same tool is in your own tool list, call it there instead. A server the owner turned off or removed answers
				as unknown.`),
				InputSchema: schema(map[string]any{
					"ref":       str("The tool's ref exactly as search returned it"),
					"arguments": map[string]any{"type": "object", "description": "Arguments matching the tool's parameters schema; {} when it takes none"},
				}, "ref", "arguments")},
		},
		Target: func(ctx context.Context, tool string, args json.RawMessage) (string, string, json.RawMessage) {
			var in callInput
			if tool == ownerMCPCall && decode(args, &in) == nil {
				if t, ok := runtime.LiveTool(ctx, strings.TrimSpace(in.Ref)); ok {
					return t.Schema().MCPServer(), t.Schema().MCPTool(), in.Arguments
				}
			}
			return OwnerMCPServer, tool, args
		},
		Call: func(ctx context.Context, self, tool string, args json.RawMessage) (mcp.Result, error) {
			switch tool {
			case "search":
				var in struct {
					Query string  `json:"query"`
					Max   float64 `json:"max_results"`
				}
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				return jsonResult(runtime.SearchLive(ctx, in.Query, int(in.Max)), nil)
			case ownerMCPCall:
				var in callInput
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				ref := strings.TrimSpace(in.Ref)
				if ref == "" {
					return mcp.Result{}, errors.New("ref is required: take one from search")
				}
				target, ok := runtime.LiveTool(ctx, ref)
				if !ok {
					return mcp.Result{}, fmt.Errorf("unknown tool ref %q: its server may be off, removed, or still starting; search lists what is there now", ref)
				}
				if err := target.Schema().ValidateArguments(in.Arguments); err != nil {
					return mcp.Result{}, fmt.Errorf("invalid arguments for %s: %w", ref, err)
				}
				input := strings.TrimSpace(string(in.Arguments))
				if input == "" || input == "null" {
					input = "{}"
				}
				call, err := entity.NewToolCall("call_"+rand.Text()[:12], ref, input, enum.TooltypeOrigin)
				if err != nil {
					return mcp.Result{}, err
				}
				res, err := target.Execute(dservice.WithConversationID(ctx, self), call, func(string) {})
				if err != nil {
					return mcp.Result{}, err
				}
				return toolResult(res), nil
			}
			return mcp.Result{}, fmt.Errorf("unknown tool %q", tool)
		},
	}
}
