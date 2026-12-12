package job

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// mcpInventoryTool is the injection record that carries the room's
// accessible external MCP refs — the message-level stand-in for the
// declarations the deferred catalog no longer sends on the wire.
const mcpInventoryTool = "mcp_inventory"

const mcpSearchDescription = "Search the external MCP tools this room can reach. They are not declared on the wire, so call this first when a task needs a capability the loaded tools lack. A keyword query returns matching refs with short descriptions; prefix the query with select: and comma-separated refs (select:<ref>[,<ref>]) to fetch the full argument schemas of specific tools. Run a tool with mcp_call using the ref it returns."

const mcpSearchParameters = `{
	"type": "object",
	"additionalProperties": false,
	"required": ["query"],
	"properties": {
		"query": {
			"type": "string",
			"minLength": 1,
			"description": "Keyword query matched against tool names and descriptions, or select:<ref>[,<ref>] to return full schemas for those refs."
		},
		"max_results": {
			"type": "integer",
			"description": "Maximum keyword matches to return (default 10)."
		}
	}
}`

const mcpCallDescription = "Run one external MCP tool by ref — the only way these tools execute in this room. Take the ref from mcp_search or the MCP inventory record, and pass arguments as a JSON object matching the tool's parameters schema ({} when it takes none). A ref that is unknown or was removed since discovery returns an error; search again for the current set."

const mcpCallParameters = `{
	"type": "object",
	"additionalProperties": false,
	"required": ["ref", "arguments"],
	"properties": {
		"ref": {
			"type": "string",
			"minLength": 1,
			"description": "Tool ref from mcp_search results or the MCP inventory record."
		},
		"arguments": {
			"type": "object",
			"description": "Arguments object matching the target tool's parameters schema; use {} when the tool takes none."
		}
	}
}`

var mcpSearchSchema = mustMCPSchema(dservice.ToolMCPSearch, mcpSearchDescription, mcpSearchParameters, valueobject.ReadOnly())
var mcpCallSchema = mustMCPSchema(dservice.ToolMCPCall, mcpCallDescription, mcpCallParameters)

func mustMCPSchema(name, description, parameters string, opts ...valueobject.ToolSchemaOption) valueobject.ToolSchema {
	s, err := valueobject.NewToolSchema(name, description, json.RawMessage(parameters), true, enum.ToolPermissionAgent, opts...)
	if err != nil {
		panic(fmt.Sprintf("%s schema: %v", name, err))
	}
	return s
}

// deferredToolsCtxKey carries the turn's accessible external MCP catalog —
// the policy-filtered deferred set roomToolSchemas computed once, so the
// inventory record, mcp_search, mcp_call, and the replay filter all read
// one consistent view.
type deferredToolsCtxKey struct{}

func withDeferredTools(ctx context.Context, schemas []valueobject.ToolSchema) context.Context {
	return context.WithValue(ctx, deferredToolsCtxKey{}, schemas)
}

func deferredToolsFrom(ctx context.Context) []valueobject.ToolSchema {
	schemas, _ := ctx.Value(deferredToolsCtxKey{}).([]valueobject.ToolSchema)
	return schemas
}

// deferredToolSchemas is the room's accessible external MCP catalog: the
// driver's reloadable Extra set, minus names the fixed catalog or the
// harness reservations already own, minus anything the turn's effective
// policy refuses. Sorted by name so every consumer sees one order.
func deferredToolSchemas(ctx context.Context, driver EnvironmentDriver, reserved map[string]bool) []valueobject.ToolSchema {
	out := []valueobject.ToolSchema{}
	seen := map[string]bool{}
	for _, tool := range driver.DeferredTools() {
		s := tool.Schema()
		if !s.CallableByAgent() || reserved[s.Name()] || seen[s.Name()] {
			continue
		}
		if !restrictedToolAllowed(ctx, s) {
			continue
		}
		seen[s.Name()] = true
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b valueobject.ToolSchema) int {
		return strings.Compare(a.Name(), b.Name())
	})
	return out
}

// deferredNameSet is the lookup form the replay filter and the handlers
// share: ref (the deferred schema's wire name) to schema.
func deferredNameSet(schemas []valueobject.ToolSchema) map[string]valueobject.ToolSchema {
	set := make(map[string]valueobject.ToolSchema, len(schemas))
	for _, s := range schemas {
		set[s.Name()] = s
	}
	return set
}

// appendMCPInventoryContext records the room's accessible external MCP
// refs as one injection call beside the workspace and origin pins. The
// snapshot is written only when the name set changes — a description-only
// refresh leaves tools[] and history untouched — and an empty snapshot
// lands when the last entry disappears, so the model never trusts a stale
// list. A room that never had external tools records nothing.
func (d Deps) appendMCPInventoryContext(ctx context.Context, convID string, conv *aggregate.Conversation) error {
	deferred := deferredToolsFrom(ctx)
	refs := make([]string, 0, len(deferred))
	for _, s := range deferred {
		refs = append(refs, s.Name())
	}
	input, err := json.Marshal(struct {
		Refs []string `json:"refs"`
	}{Refs: refs})
	if err != nil {
		return apperror.New(500, "mcp inventory marshal failed", err)
	}
	for _, v := range slices.Backward(conv.Messages()) {
		for _, tc := range v.ToolCalls() {
			if tc.Type() != enum.TooltypeInjection || tc.Name() != mcpInventoryTool {
				continue
			}
			if tc.Input() == string(input) {
				return nil // newest snapshot already cites this set
			}
			goto write
		}
	}
	if len(refs) == 0 {
		return nil // never any external tools — no record to keep honest
	}
write:
	output := "no external MCP tools are available to this room"
	if len(refs) > 0 {
		output = "external MCP tools reachable through mcp_search and mcp_call: " + strings.Join(refs, ", ")
	}
	msg, err := entity.NewMessage(enum.RoleSystem, "")
	if err != nil {
		return err
	}
	callID, err := valueobject.NewID("call", "")
	if err != nil {
		return err
	}
	call, err := entity.NewToolCall(callID.String(), mcpInventoryTool, string(input), enum.TooltypeInjection)
	if err != nil {
		return err
	}
	call.SetStoredOutput(output, "")
	if err := msg.AddToolCall(call); err != nil {
		return err
	}
	conv.Append(msg)
	_, err = d.Convs.AppendMessage(ctx, convID, msg)
	return err
}

// mcpSearch answers one mcp_search call against the turn's deferred
// catalog. select:<ref>[,<ref>] returns the full schemas as JSON text;
// any other query is a keyword match over name and description, capped
// by max_results. Both modes emit a JSON array of {ref, ...} objects.
func (d Deps) mcpSearch(ctx context.Context, call entity.ToolCall) (string, bool, error) {
	invalid := func(format string, args ...any) (string, bool, error) {
		return fmt.Sprintf("error: invalid mcp_search input: "+format, args...), true, nil
	}
	var in struct {
		Query      string `json:"query"`
		MaxResults int    `json:"max_results"`
	}
	dec := json.NewDecoder(strings.NewReader(call.Input()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return invalid("%v", err)
	}
	if strings.TrimSpace(in.Query) == "" {
		return invalid("query is required")
	}
	deferred := deferredToolsFrom(ctx)
	if refs, ok := strings.CutPrefix(in.Query, "select:"); ok {
		return mcpSelectSchemas(deferred, refs)
	}
	tokens := strings.Fields(strings.ToLower(in.Query))
	limit := in.MaxResults
	if limit <= 0 {
		limit = 10
	}
	items := []map[string]any{}
	for _, s := range deferred {
		hay := strings.ToLower(s.Name() + " " + s.Description())
		hit := false
		for _, tok := range tokens {
			if strings.Contains(hay, tok) {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		items = append(items, map[string]any{
			"ref":         s.Name(),
			"server":      s.MCPServer(),
			"description": shortMCPDescription(s.Description()),
		})
		if len(items) >= limit {
			break
		}
	}
	out, err := json.Marshal(items)
	if err != nil {
		return "", false, err
	}
	return string(out), false, nil
}

// mcpSelectSchemas resolves a select: query to the full schemas of the
// named refs — the only place deferred parameters are served.
func mcpSelectSchemas(deferred []valueobject.ToolSchema, list string) (string, bool, error) {
	byName := deferredNameSet(deferred)
	items := []map[string]any{}
	seen := map[string]bool{}
	for _, ref := range strings.Split(list, ",") {
		ref = strings.TrimSpace(ref)
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		s, ok := byName[ref]
		if !ok {
			return fmt.Sprintf("error: unknown MCP tool ref %q — run mcp_search with a keyword query to list the tools this room can reach", ref), true, nil
		}
		items = append(items, map[string]any{
			"ref":         s.Name(),
			"server":      s.MCPServer(),
			"description": s.Description(),
			"parameters":  json.RawMessage(s.Parameters()),
		})
	}
	if len(items) == 0 {
		return "error: select: needs at least one ref", true, nil
	}
	out, err := json.Marshal(items)
	if err != nil {
		return "", false, err
	}
	return string(out), false, nil
}

// shortMCPDescription caps a search hit's description — the full text and
// schema stay one select: away.
func shortMCPDescription(desc string) string {
	const max = 200
	if len(desc) <= max {
		return desc
	}
	return strings.TrimSpace(desc[:max]) + "…"
}

// mcpCall runs one external MCP tool by ref — the single execution route
// for the deferred catalog in a provider room. The ref resolves against
// the turn's filtered deferred set, the live driver resolves the current
// executor, and the call then walks the same permission recheck, contact
// guard, seam deadline, and result recording a declared tool gets.
func (d Deps) mcpCall(ctx context.Context, driver EnvironmentDriver, call entity.ToolCall, emit dservice.ToolEmitter) (string, []valueobject.Attachment, bool, error) {
	invalid := func(format string, args ...any) (string, []valueobject.Attachment, bool, error) {
		return fmt.Sprintf("error: invalid mcp_call input: "+format, args...), nil, true, nil
	}
	var in struct {
		Ref       string          `json:"ref"`
		Arguments json.RawMessage `json:"arguments"`
	}
	dec := json.NewDecoder(strings.NewReader(call.Input()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return invalid("%v", err)
	}
	ref := strings.TrimSpace(in.Ref)
	if ref == "" {
		return invalid("ref is required — take one from mcp_search or the MCP inventory record")
	}
	trimmed := bytes.TrimSpace(in.Arguments)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return invalid("arguments must be a JSON object matching the tool's parameters schema (use {} when it takes none)")
	}
	byName := deferredNameSet(deferredToolsFrom(ctx))
	if _, ok := byName[ref]; !ok {
		return fmt.Sprintf("error: unknown MCP tool ref %q — it may have been removed or is outside this room's access; run mcp_search to list the tools it can reach", ref), nil, true, nil
	}
	tool, registered := driver.Tool(ref)
	if !registered {
		return fmt.Sprintf("error: MCP tool ref %q is no longer available — the server may have been removed or reloaded; run mcp_search again", ref), nil, true, nil
	}
	live := tool.Schema()
	// The live schema is the last word, same as the declared path's
	// executor recheck: a server hot-swapped after the catalog was cut
	// still answers to its current grant.
	if !live.CallableByAgent() || !restrictedToolAllowed(ctx, live) {
		return "error: tool not permitted", nil, true, nil
	}
	// The guard's tool checkpoint classifies the TARGET schema — the
	// deferred wrapper's own name says nothing about what runs. A denied
	// input already refused the call before dispatch, so only the
	// sensitive-category check remains here.
	if scope := guardScopeFrom(ctx); scope != nil && scope.inputDenial() == nil {
		if category, sensitive := guardSensitive(ctx, live, scope.guardRules); sensitive {
			scope.markTouched()
			subject := "tool: " + call.Name() + " -> " + ref + " (" + category + ")\narguments: " + call.Input() + "\nrequest: " + scope.requestText()
			if feedback := d.guardDecide(ctx, scope, scope.query(enum.GuardTool, subject, "")); feedback != nil {
				return feedback.Text(), nil, true, nil
			}
		}
	}
	if err := validateMCPArguments(live.Parameters(), in.Arguments); err != nil {
		return fmt.Sprintf("error: invalid arguments for %s: %v", ref, err), nil, true, nil
	}
	target, err := entity.NewToolCall(call.ID(), ref, string(in.Arguments), call.Type())
	if err != nil {
		return "", nil, false, err
	}
	// The same seam deadline and panic boundary a declared call gets:
	// only the parent ctx dying cancels the turn.
	deadlineCtx, deadlineStop := ctx, context.CancelFunc(func() {})
	if !dservice.Unbounded(ref) {
		deadlineCtx, deadlineStop = context.WithTimeout(ctx, toolCallDeadline)
	}
	res, execErr := func() (res dservice.ToolResult, err error) {
		defer func() {
			if r := recover(); r != nil {
				log := d.Log
				if log == nil {
					log = slog.Default()
				}
				log.Error("tool panicked", "conversation", dservice.ConversationID(ctx), "tool", ref, "panic", r, "stack", string(debug.Stack()))
				err = apperror.New(500, "the tool hit an internal bug (panic); the stack trace is in the server log", fmt.Errorf("panic: %v", r))
			}
		}()
		return tool.Execute(deadlineCtx, target, emit)
	}()
	deadlineStop()
	switch {
	case execErr == nil:
		return res.Text, res.Attachments, false, nil
	case ctx.Err() != nil && res.Text != "":
		return res.Text, res.Attachments, false, nil
	case ctx.Err() != nil:
		return "", nil, false, apperror.New(408, "turn canceled", ctx.Err())
	case deadlineCtx.Err() == context.DeadlineExceeded:
		return dservice.ToolCallTimeoutText, nil, true, nil
	default:
		if d.Log != nil {
			d.Log.Warn("tool call failed", "tool", ref, "error", execErr)
		}
		return ToolFailureText(execErr), nil, true, nil
	}
}

// validateMCPArguments checks a call's arguments object against the
// target's JSON schema — the keywords MCP servers actually declare:
// type (including integer), required, properties, items, additionalProperties,
// enum, and const, recursing through nested objects and arrays. An
// unparseable schema validates nothing rather than blocking the call.
func validateMCPArguments(rawSchema, args json.RawMessage) error {
	var schema any
	if err := json.Unmarshal(rawSchema, &schema); err != nil {
		return nil
	}
	var doc any
	if err := json.Unmarshal(args, &doc); err != nil {
		return fmt.Errorf("arguments are not valid JSON: %v", err)
	}
	return validateSchemaNode(schema, doc, "arguments")
}

func validateSchemaNode(schema, value any, path string) error {
	m, ok := schema.(map[string]any)
	if !ok {
		return nil
	}
	if typ, ok := m["type"]; ok {
		if !schemaTypeMatches(typ, value) {
			return fmt.Errorf("%s: expected %s, got %s", path, describeType(typ), jsonKind(value))
		}
	}
	switch v := value.(type) {
	case map[string]any:
		if required, ok := m["required"].([]any); ok {
			for _, r := range required {
				name, _ := r.(string)
				if _, present := v[name]; !present {
					return fmt.Errorf("%s.%s: required property missing", path, name)
				}
			}
		}
		props, _ := m["properties"].(map[string]any)
		additional := m["additionalProperties"]
		for key, val := range v {
			if sub, ok := props[key]; ok {
				if err := validateSchemaNode(sub, val, path+"."+key); err != nil {
					return err
				}
				continue
			}
			switch a := additional.(type) {
			case bool:
				if !a {
					return fmt.Errorf("%s.%s: additional property not allowed", path, key)
				}
			case map[string]any:
				if err := validateSchemaNode(a, val, path+"."+key); err != nil {
					return err
				}
			}
		}
	case []any:
		if items, ok := m["items"]; ok {
			if tuple, isTuple := items.([]any); isTuple {
				for i, val := range v {
					if i < len(tuple) {
						if err := validateSchemaNode(tuple[i], val, fmt.Sprintf("%s[%d]", path, i)); err != nil {
							return err
						}
					}
				}
			} else {
				for i, val := range v {
					if err := validateSchemaNode(items, val, fmt.Sprintf("%s[%d]", path, i)); err != nil {
						return err
					}
				}
			}
		}
	}
	if enum, ok := m["enum"].([]any); ok {
		for _, option := range enum {
			if reflect.DeepEqual(option, value) {
				return nil
			}
		}
		return fmt.Errorf("%s: value not in enum", path)
	}
	if cnst, present := m["const"]; present && !reflect.DeepEqual(cnst, value) {
		return fmt.Errorf("%s: value does not match const", path)
	}
	return nil
}

func schemaTypeMatches(typ, value any) bool {
	if list, ok := typ.([]any); ok {
		for _, t := range list {
			if schemaTypeMatches(t, value) {
				return true
			}
		}
		return false
	}
	name, _ := typ.(string)
	switch name {
	case "integer":
		f, ok := value.(float64)
		return ok && math.Trunc(f) == f
	case "number":
		_, ok := value.(float64)
		return ok
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "object":
		_, ok := value.(map[string]any)
		return ok
	case "array":
		_, ok := value.([]any)
		return ok
	case "null":
		return value == nil
	default:
		return true // unknown type keyword — don't block
	}
}

func jsonKind(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return "unknown"
	}
}

func describeType(typ any) string {
	if list, ok := typ.([]any); ok {
		parts := make([]string, 0, len(list))
		for _, t := range list {
			parts = append(parts, fmt.Sprintf("%v", t))
		}
		return strings.Join(parts, "|")
	}
	return fmt.Sprintf("%v", typ)
}
