// Package deliverymcp serves NusaShell's own use cases as MCP tool servers:
// "conversation" (work with threads and projects), "browser" (drive this
// thread's browser), "memory" (remember the owner and their work across
// threads), "chat", "board", "skill" (read the builtin, learned, and
// plugin skill catalog), "media" (the media roles' generate, speak,
// transcribe, and check tools), "owner_mcp" (agents only: the owner's own MCP
// servers as they are now), and conditionally "fusion". A Catalog is a
// server's tools plus a
// call bound to the thread it serves. The same catalogs reach ACP agents through a relay
// child process and the model runtime through an in-process connection.
package deliverymcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// Catalog is one built-in tool server.
type Catalog struct {
	Name string
	// Purpose is a one-line description for whoever lists the servers.
	Purpose string
	Tools   []mcp.Tool
	// FilterTools, when set, narrows the tools one room may see. The HTTP
	// relay's list path applies it per caller; Tools itself stays the
	// full static catalog the in-process probe connection serves, which
	// is not model exposure. A call is never filtered here — the use
	// case's own gate decides.
	FilterTools func(ctx context.Context, self string, tools []mcp.Tool) ([]mcp.Tool, error)
	// Target, when set, names the tool a forwarding call really runs, with
	// that tool's arguments. The guard and the owner's hooks judge the
	// target, never the forwarding tool.
	Target func(ctx context.Context, tool string, args json.RawMessage) (server, target string, targetArgs json.RawMessage)
	// Call runs a tool for the thread convID.
	Call func(ctx context.Context, convID, tool string, args json.RawMessage) (mcp.Result, error)
}

// Server binds the catalog to one thread.
func (c Catalog) Server(convID string) mcp.Server {
	return mcp.Server{
		Name: c.Name, Version: "1", Tools: c.Tools,
		Call: func(ctx context.Context, name string, args json.RawMessage) (mcp.Result, error) {
			return c.CallWithHint(ctx, convID, name, args)
		},
	}
}

// CallWithHint runs one catalog tool and, only after a failed call, appends a
// schema-based hint when arguments are unknown or required arguments are
// absent. Both the in-process MCP server and the HTTP relay use this path.
func (c Catalog) CallWithHint(ctx context.Context, convID, tool string, args json.RawMessage) (mcp.Result, error) {
	res, err := c.Call(ctx, convID, tool, args)
	if err == nil && !res.IsError {
		return res, nil
	}
	hint := argumentHint(c, tool, args)
	if hint == "" {
		return res, err
	}
	if err != nil {
		return res, fmt.Errorf("%w (hint: %s)", err, hint)
	}
	if res.IsError {
		for i := len(res.Content) - 1; i >= 0; i-- {
			if res.Content[i].Type == "text" {
				res.Content[i].Text += " (hint: " + hint + ")"
				break
			}
		}
	}
	return res, nil
}

func argumentHint(c Catalog, tool string, args json.RawMessage) string {
	var inputSchema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	var spec *mcp.Tool
	for i := range c.Tools {
		if c.Tools[i].Name == tool {
			spec = &c.Tools[i]
			break
		}
	}
	if spec == nil || len(spec.InputSchema) == 0 || json.Unmarshal(spec.InputSchema, &inputSchema) != nil || inputSchema.Properties == nil {
		return ""
	}

	provided := map[string]json.RawMessage{}
	if len(args) > 0 && string(args) != "null" && json.Unmarshal(args, &provided) != nil {
		return ""
	}
	unknown := make([]string, 0)
	for key := range provided {
		if _, ok := inputSchema.Properties[key]; !ok {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	missing := make([]string, 0)
	required := make(map[string]bool, len(inputSchema.Required))
	for _, key := range inputSchema.Required {
		required[key] = true
		raw, ok := provided[key]
		if !ok {
			missing = append(missing, key)
			continue
		}
		var value string
		if json.Unmarshal(raw, &value) == nil && value == "" {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	if len(unknown) == 0 && len(missing) == 0 {
		return ""
	}

	propertyNames := make([]string, 0, len(inputSchema.Properties))
	for key := range inputSchema.Properties {
		propertyNames = append(propertyNames, key)
	}
	sort.Strings(propertyNames)
	takes := make([]string, 0, len(propertyNames))
	for _, key := range propertyNames {
		if required[key] {
			takes = append(takes, key+" (required)")
		}
	}
	for _, key := range propertyNames {
		if !required[key] {
			takes = append(takes, key)
		}
	}
	modelTool := c.Name + "_" + tool
	if strings.HasPrefix(tool, c.Name+"_") {
		modelTool = tool
	}
	parts := make([]string, 0, 2)
	if len(unknown) > 0 {
		noun := "argument"
		if len(unknown) > 1 {
			noun = "arguments"
		}
		quoted := make([]string, len(unknown))
		for i, key := range unknown {
			quoted[i] = fmt.Sprintf("%q", key)
		}
		parts = append(parts, fmt.Sprintf("unknown %s %s for %s", noun, strings.Join(quoted, ", "), modelTool))
	}
	if len(missing) > 0 {
		noun := "argument"
		if len(missing) > 1 {
			noun = "arguments"
		}
		quoted := make([]string, len(missing))
		for i, key := range missing {
			quoted[i] = fmt.Sprintf("%q", key)
		}
		parts = append(parts, fmt.Sprintf("missing required %s %s for %s", noun, strings.Join(quoted, ", "), modelTool))
	}
	parts[len(parts)-1] += " — it takes: " + strings.Join(takes, ", ")
	return strings.Join(parts, "; ")
}

// Has reports whether the catalog offers a tool.
func (c Catalog) Has(tool string) bool {
	for _, t := range c.Tools {
		if t.Name == tool {
			return true
		}
	}
	return false
}

// decode reads tool arguments into v; absent arguments are an empty object.
func decode(args json.RawMessage, v any) error {
	if len(args) == 0 || string(args) == "null" {
		return nil
	}
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("arguments: %v", err)
	}
	return nil
}

// jsonResult answers with v as indented JSON text.
func jsonResult(v any, err error) (mcp.Result, error) {
	if err != nil {
		return mcp.Result{}, err
	}
	raw, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return mcp.Result{}, err
	}
	return mcp.TextResult(string(raw)), nil
}

// schema builds an object input schema. props maps a name to its JSON
// schema; required names the mandatory ones.
func schema(props map[string]any, required ...string) json.RawMessage {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	raw, _ := json.Marshal(s)
	return raw
}

func str(desc string) map[string]any  { return map[string]any{"type": "string", "description": desc} }
func num(desc string) map[string]any  { return map[string]any{"type": "number", "description": desc} }
func flag(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
