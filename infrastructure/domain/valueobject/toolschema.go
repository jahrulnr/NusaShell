package valueobject

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ToolSchema describes a tool the agent may call. Adapters translate it into
// each provider's tool definition wire format. enabled toggles the schema;
// permission restricts who may invoke it (see CallableByAgent /
// CallableBySystem).
type ToolSchema struct {
	name        string
	description string
	parameters  json.RawMessage
	enabled     bool
	permission  enum.ToolPermission
	// mcpServer names the MCP server an external tool belongs to; "" for
	// every other tool. Access policy classifies MCP tools by it, so it is
	// declared here rather than parsed back out of the name.
	mcpServer string
	// mcpTransport is how an external MCP server is reached; "" marks a
	// built-in server, whose transport the local relay owns.
	mcpTransport enum.MCPTransport
	// readOnly marks a tool that cannot mutate: it reads files, searches,
	// or reports state and never writes, executes, sends, or spawns. A
	// worker room's read envelope keeps exactly these; every undeclared
	// schema fails closed as mutating.
	readOnly bool
}

// ToolSchemaOption adjusts a declaration at construction.
type ToolSchemaOption func(*ToolSchema)

// ReadOnly declares the schema as a tool that cannot mutate state.
func ReadOnly() ToolSchemaOption {
	return func(s *ToolSchema) { s.readOnly = true }
}

// defaultParameters is the schema a declaration with no parameters
// resolves to — providers require an object shape on the wire.
var defaultParameters = json.RawMessage(`{"type":"object","properties":{}}`)

func NewToolSchema(name, description string, parameters json.RawMessage, enabled bool, permission enum.ToolPermission, opts ...ToolSchemaOption) (ToolSchema, error) {
	s := ToolSchema{
		name:        name,
		description: description,
		enabled:     enabled,
		permission:  permission,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&s)
		}
	}
	trimmed := bytes.TrimSpace(parameters)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		// A server omitting inputSchema declares no parameters — every
		// provider still wants an object on the wire.
		s.parameters = defaultParameters
	} else {
		var head struct {
			Type json.RawMessage `json:"type"`
		}
		if trimmed[0] != '{' || json.Unmarshal(trimmed, &head) != nil {
			return s, errors.New("parameters must be a JSON object")
		}
		if len(head.Type) > 0 && string(head.Type) != `"object"` {
			return s, errors.New("parameters must be an object schema")
		}
		s.parameters = trimmed
	}
	return s, s.validate()
}

func (s ToolSchema) validate() error {
	if s.name == "" {
		return errors.New("name is required")
	}
	return nil
}

// WithMCPServer marks the schema as served by the named MCP server and
// answers the copy — schemas are values, so the caller keeps its own.
func (s ToolSchema) WithMCPServer(name string) ToolSchema {
	s.mcpServer = name
	return s
}

// MCPServer is the MCP server this schema was declared under, "" when the
// tool is not an MCP tool.
func (s ToolSchema) MCPServer() string { return s.mcpServer }

// WithExternalMCPServer marks the schema as served by the named external
// MCP server over the given transport — both declared, so access policy
// never parses them back out of a name. An empty transport is stdio.
func (s ToolSchema) WithExternalMCPServer(name string, kind enum.MCPTransport) ToolSchema {
	s.mcpServer = name
	if kind == "" {
		kind = enum.MCPStdio
	}
	s.mcpTransport = kind
	return s
}

// MCPTransport is how the external MCP server this schema belongs to is
// reached; "" for built-in servers, which carry no transport of their own.
func (s ToolSchema) MCPTransport() enum.MCPTransport { return s.mcpTransport }

func (s ToolSchema) Name() string                { return s.name }
func (s ToolSchema) Description() string         { return s.description }
func (s ToolSchema) Parameters() json.RawMessage { return s.parameters }
func (s ToolSchema) Enabled() bool               { return s.enabled }
func (s ToolSchema) Permission() enum.ToolPermission {
	return s.permission
}

// ReadOnly reports whether the tool is declared incapable of mutation —
// the fact a worker room's read envelope filters on. Undeclared means
// mutating: a new tool is excluded from read envelopes until it opts in.
func (s ToolSchema) ReadOnly() bool { return s.readOnly }

// CallableByAgent reports whether the schema may be offered to or invoked by
// the model. Disabled or unknown permission fails closed.
func (s ToolSchema) CallableByAgent() bool {
	return s.enabled && (s.permission == enum.ToolPermissionAgent || s.permission == enum.ToolPermissionGeneral)
}

// CallableBySystem reports whether the application itself may invoke it.
// Disabled or unknown permission fails closed.
func (s ToolSchema) CallableBySystem() bool {
	return s.enabled && (s.permission == enum.ToolPermissionSystem || s.permission == enum.ToolPermissionGeneral)
}
