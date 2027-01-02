package acp

import (
	"encoding/json"
	"fmt"
	"strings"
)

const ProtocolVersion = 1

type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

type MCPCapabilities struct {
	HTTP bool `json:"http"`
	SSE  bool `json:"sse"`
}

type SessionCapabilities struct {
	List                  json.RawMessage `json:"list,omitempty"`
	Delete                json.RawMessage `json:"delete,omitempty"`
	Resume                json.RawMessage `json:"resume,omitempty"`
	Close                 json.RawMessage `json:"close,omitempty"`
	AdditionalDirectories json.RawMessage `json:"additionalDirectories,omitempty"`
	SystemPrompt          json.RawMessage `json:"systemPrompt,omitempty"`
}

type AuthCapabilities struct {
	Logout json.RawMessage `json:"logout,omitempty"`
	Status json.RawMessage `json:"status,omitempty"`
}

type AgentCapabilities struct {
	LoadSession         bool                `json:"loadSession"`
	PromptCapabilities  PromptCapabilities  `json:"promptCapabilities"`
	MCPCapabilities     MCPCapabilities     `json:"mcpCapabilities"`
	SessionCapabilities SessionCapabilities `json:"sessionCapabilities"`
	Auth                AuthCapabilities    `json:"auth"`
	Quota               json.RawMessage     `json:"quota,omitempty"`
	Meta                json.RawMessage     `json:"_meta,omitempty"`
}

type AuthMethod struct {
	Type        string            `json:"type,omitempty"`
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Args        []string          `json:"args,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	// Meta is the method's _meta object — codex-acp marks its api-key
	// method with {"api-key":{"provider":"openai"}}.
	Meta json.RawMessage `json:"_meta,omitempty"`
}

type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AuthMethods       []AuthMethod      `json:"authMethods"`
	AgentInfo         *Implementation   `json:"agentInfo,omitempty"`
	Meta              json.RawMessage   `json:"_meta,omitempty"`
}

// SupportsSystemPrompt requires the capability object, including an empty object.
func (r InitializeResult) SupportsSystemPrompt() bool {
	var capability map[string]json.RawMessage
	raw := r.AgentCapabilities.SessionCapabilities.SystemPrompt
	return len(raw) > 0 && json.Unmarshal(raw, &capability) == nil && capability != nil
}

func (r InitializeResult) SupportsLoad() bool { return r.AgentCapabilities.LoadSession }

// capabilityPresent is the ACP convention for a capability: an object, even
// an empty one, means supported; absent, null, and false mean it is not. An
// empty object is how an agent says "yes" to a capability with no options.
func capabilityPresent(v json.RawMessage) bool {
	return len(v) > 0 && string(v) != "null" && string(v) != "false"
}

func (r InitializeResult) SupportsList() bool {
	return capabilityPresent(r.AgentCapabilities.SessionCapabilities.List)
}
func (r InitializeResult) SupportsResume() bool {
	return capabilityPresent(r.AgentCapabilities.SessionCapabilities.Resume)
}
func (r InitializeResult) SupportsClose() bool {
	return capabilityPresent(r.AgentCapabilities.SessionCapabilities.Close)
}
func (r InitializeResult) SupportsDelete() bool {
	return capabilityPresent(r.AgentCapabilities.SessionCapabilities.Delete)
}
func (r InitializeResult) SupportsLogout() bool {
	return capabilityPresent(r.AgentCapabilities.Auth.Logout)
}
func (r InitializeResult) SupportsQuota() bool {
	return capabilityPresent(r.AgentCapabilities.Quota)
}
func (r InitializeResult) SupportsAuthStatus() bool {
	return capabilityPresent(r.AgentCapabilities.Auth.Status)
}

// SupportsAdditionalDirectories reports whether sessions take folders beyond
// their working directory, so a project's other folders reach the agent.
func (r InitializeResult) SupportsAdditionalDirectories() bool {
	return capabilityPresent(r.AgentCapabilities.SessionCapabilities.AdditionalDirectories)
}

// SupportsMidTurn reports Devin's cognition.ai/midTurnPrompts capability:
// a second session/prompt while a turn is running is injected into that turn.
func (r InitializeResult) SupportsMidTurn() bool {
	return metaBool(r.AgentCapabilities.Meta, "cognition.ai/midTurnPrompts")
}

// SupportsSteering reports the _session/steering extension, advertised either
// on agentCapabilities._meta or the initialize result's top-level _meta.
func (r InitializeResult) SupportsSteering() bool {
	return metaSupported(r.AgentCapabilities.Meta, "steering") || metaSupported(r.Meta, "steering")
}

func metaBool(raw json.RawMessage, key string) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

// SupportsSessionRead reports the _session/read extension of the Claude and
// Codex adapters, advertised the way steering is.
func (r InitializeResult) SupportsSessionRead() bool {
	return metaSupported(r.AgentCapabilities.Meta, "sessionRead") || metaSupported(r.Meta, "sessionRead")
}

// metaSupported reads an extension's flag in a _meta object: {"supported":true}
// under key, or a bare true.
func metaSupported(raw json.RawMessage, key string) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	body, ok := m[key]
	if !ok {
		return false
	}
	var flag struct {
		Supported bool `json:"supported"`
	}
	if json.Unmarshal(body, &flag) == nil && flag.Supported {
		return true
	}
	var on bool
	return json.Unmarshal(body, &on) == nil && on
}

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type MCPServerConfig struct {
	Type    string   `json:"type,omitempty"`
	Name    string   `json:"name"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Env     []EnvVar `json:"env,omitempty"`
	URL     string   `json:"url,omitempty"`
	Headers []EnvVar `json:"headers,omitempty"`
}

// MarshalJSON emits the exact ACP union variant: stdio servers carry
// command/args/env, http/sse servers carry type/url/headers. Strict agents
// validate with discriminated schemas that require the array fields present —
// omitempty would drop empty args/env/headers and fail validation.
func (c MCPServerConfig) MarshalJSON() ([]byte, error) {
	m := map[string]any{"name": c.Name}
	if c.Type == "http" || c.Type == "sse" {
		m["type"] = c.Type
		m["url"] = c.URL
		headers := c.Headers
		if headers == nil {
			headers = []EnvVar{}
		}
		m["headers"] = headers
		return json.Marshal(m)
	}
	m["command"] = c.Command
	args := c.Args
	if args == nil {
		args = []string{}
	}
	env := c.Env
	if env == nil {
		env = []EnvVar{}
	}
	m["args"] = args
	m["env"] = env
	return json.Marshal(m)
}

type SystemPrompt struct {
	Mode    string         `json:"mode"`
	Content []ContentBlock `json:"content"`
}

type NewSessionRequest struct {
	Cwd                   string            `json:"cwd"`
	AdditionalDirectories []string          `json:"additionalDirectories,omitempty"`
	MCPServers            []MCPServerConfig `json:"mcpServers"`
	SystemPrompt          *SystemPrompt     `json:"systemPrompt,omitempty"`
}

type LoadSessionRequest struct {
	SessionID             string            `json:"sessionId"`
	Cwd                   string            `json:"cwd"`
	AdditionalDirectories []string          `json:"additionalDirectories,omitempty"`
	MCPServers            []MCPServerConfig `json:"mcpServers"`
	SystemPrompt          *SystemPrompt     `json:"systemPrompt,omitempty"`
}

type ResumeSessionRequest struct {
	SessionID             string            `json:"sessionId"`
	Cwd                   string            `json:"cwd"`
	AdditionalDirectories []string          `json:"additionalDirectories,omitempty"`
	MCPServers            []MCPServerConfig `json:"mcpServers"`
	SystemPrompt          *SystemPrompt     `json:"systemPrompt,omitempty"`
}

// SessionList is one page of session/list.
type SessionList struct {
	Sessions []struct {
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
		Title     string `json:"title"`
		UpdatedAt string `json:"updatedAt"`
	} `json:"sessions"`
	NextCursor string `json:"nextCursor"`
}

type SessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type SessionModeState struct {
	CurrentModeID  string        `json:"currentModeId"`
	AvailableModes []SessionMode `json:"availableModes"`
}

type SessionState struct {
	SessionID     string            `json:"sessionId,omitempty"`
	Modes         *SessionModeState `json:"modes,omitempty"`
	ConfigOptions json.RawMessage   `json:"configOptions,omitempty"`
	Models        *SessionModels    `json:"models,omitempty"`
	Meta          json.RawMessage   `json:"_meta,omitempty"`
	// WireSeq is the response's position on the agent's stream; state it
	// carries applies over earlier-wire notifications, never under them.
	WireSeq uint64 `json:"-"`
}

// SessionModels is the session's model block: the offered list and the
// current id verbatim — composite ids like "gpt-6-luna[high]" are wire
// syntax and are kept as sent, never parsed apart.
type SessionModels struct {
	AvailableModels []SessionModel `json:"availableModels"`
	CurrentModelID  string         `json:"currentModelId"`
}

type SessionModel struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type PromptRequest struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// SteerResult is the _session/steering response. Outcome is injected,
// startedNewTurn, promptRequired, or failed.
type SteerResult struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

// QuotaStatus is a quota/status answer: the plan-usage pools the agent
// reports for its own sign-in. A meter's UsedPercent is a pointer so an
// answer that reports a balance instead of a percentage stays distinct
// from a real zero.
type QuotaStatus struct {
	Pools []QuotaPool `json:"pools"`
}

type QuotaPool struct {
	PoolID string       `json:"poolId"`
	Label  string       `json:"label,omitempty"`
	State  string       `json:"state,omitempty"`
	Meters []QuotaMeter `json:"meters"`
}

type QuotaMeter struct {
	MeterID     string   `json:"meterId"`
	Label       string   `json:"label,omitempty"`
	UsedPercent *float64 `json:"usedPercent,omitempty"`
	Window      string   `json:"window,omitempty"` // ISO 8601 duration
	ResetsAt    string   `json:"resetsAt,omitempty"`
}

// AuthStatus is an auth/status answer. Accounts carry provider metadata
// under _meta; NusaShell reads only the plan label Claude puts there and
// never logs the rest.
type AuthStatus struct {
	State    string        `json:"state"`
	Accounts []AuthAccount `json:"accounts,omitempty"`
}

type AuthAccount struct {
	Active bool            `json:"active"`
	Meta   json.RawMessage `json:"_meta,omitempty"`
}

func (r SteerResult) Accepted() bool {
	return r.Outcome == "injected" || r.Outcome == "startedNewTurn"
}

type PromptResult struct {
	StopReason string          `json:"stopReason"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
	Usage      json.RawMessage `json:"usage,omitempty"`
}

type ContentBlock struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	MIMEType string            `json:"mimeType,omitempty"`
	Data     string            `json:"data,omitempty"`
	URI      string            `json:"uri,omitempty"`
	Name     string            `json:"name,omitempty"`
	Title    string            `json:"title,omitempty"`
	Size     int64             `json:"size,omitempty"`
	Resource *EmbeddedResource `json:"resource,omitempty"`
}

type EmbeddedResource struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

type TextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func DecodeTextContent(raw json.RawMessage) string {
	var t TextContent
	if err := json.Unmarshal(raw, &t); err == nil {
		return t.Text
	}
	return ""
}

type ToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title,omitempty"`
	Name       string          `json:"name,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	Content    json.RawMessage `json:"content,omitempty"`
	Locations  json.RawMessage `json:"locations,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage `json:"rawOutput,omitempty"`
	Meta       json.RawMessage `json:"_meta,omitempty"`
}

type PermissionRequest struct {
	SessionID string             `json:"sessionId"`
	ToolCall  json.RawMessage    `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
	Meta      json.RawMessage    `json:"_meta,omitempty"`
}

type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type PermissionResponse struct {
	Outcome PermissionOutcome `json:"outcome"`
}

type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type SetModeRequest struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

type SetConfigResult struct {
	ConfigOptions json.RawMessage `json:"configOptions"`
}

type SessionUpdate struct {
	SessionUpdate     string          `json:"sessionUpdate"`
	MessageID         string          `json:"messageId,omitempty"`
	Content           json.RawMessage `json:"content,omitempty"`
	ToolCallID        string          `json:"toolCallId,omitempty"`
	Title             string          `json:"title,omitempty"`
	Name              string          `json:"name,omitempty"`
	Kind              string          `json:"kind,omitempty"`
	Status            string          `json:"status,omitempty"`
	Locations         json.RawMessage `json:"locations,omitempty"`
	RawInput          json.RawMessage `json:"rawInput,omitempty"`
	RawOutput         json.RawMessage `json:"rawOutput,omitempty"`
	Entries           json.RawMessage `json:"entries,omitempty"`
	Plan              json.RawMessage `json:"plan,omitempty"`
	AvailableCommands json.RawMessage `json:"availableCommands,omitempty"`
	CurrentModeID     string          `json:"currentModeId,omitempty"`
	ConfigOptions     json.RawMessage `json:"configOptions,omitempty"`
	Used              int64           `json:"used,omitempty"`
	Size              int64           `json:"size,omitempty"`
	Cost              *Cost           `json:"cost,omitempty"`
	Severity          string          `json:"severity,omitempty"`
	Description       string          `json:"description,omitempty"`
	CompactionID      string          `json:"compactionId,omitempty"`
	Meta              json.RawMessage `json:"_meta,omitempty"`
	Raw               json.RawMessage `json:"-"`
}

type Cost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Data) > 0 {
		return fmt.Sprintf("ACP error %d: %s (%s)", e.Code, e.Message, truncate(string(e.Data), 300))
	}
	return fmt.Sprintf("ACP error %d: %s", e.Code, e.Message)
}

func (e *RPCError) ErrorCode() int {
	if e == nil {
		return 0
	}
	return e.Code
}

const (
	CodeAuthRequired     = -32000
	CodeResourceNotFound = -32002
	CodeInvalidParams    = -32602
	CodeInternalError    = -32603
	CodeMethodNotFound   = -32601
)

func IsAuthRequired(err error) bool {
	re, ok := err.(*RPCError)
	return ok && re != nil && re.Code == CodeAuthRequired
}

func IsInvalidParams(err error) bool {
	re, ok := err.(*RPCError)
	return ok && re != nil && re.Code == CodeInvalidParams
}

func IsUnknownSession(err error) bool {
	re, ok := err.(*RPCError)
	if !ok || re == nil {
		return false
	}
	if re.Code == CodeResourceNotFound || re.Code == CodeInvalidParams {
		return true
	}
	// Agents that keep a session on disk but refuse to resume it once archived
	// (Codex answers -32603 with "session ... is archived") leave the client an
	// unresumable session — recover exactly like a missing one.
	return re.Code == CodeInternalError &&
		strings.Contains(strings.ToLower(re.Message+" "+string(re.Data)), "archived")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

type ClientCapabilities struct {
	FS          FileSystemCapabilities    `json:"fs"`
	Terminal    bool                      `json:"terminal"`
	Session     ClientSessionCapabilities `json:"session"`
	Auth        AuthClientCapabilities    `json:"auth"`
	Elicitation any                       `json:"elicitation,omitempty"`
	Meta        json.RawMessage           `json:"_meta,omitempty"`
}

type FileSystemCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type ClientSessionCapabilities struct {
	ConfigOptions *SessionConfigOptionsCapabilities `json:"configOptions,omitempty"`
	// Compaction is the agent's own compaction report; an empty object is
	// the capability, so a non-nil pointer means yes.
	Compaction *struct{}       `json:"compaction,omitempty"`
	Notices    json.RawMessage `json:"notices,omitempty"`
}

// SessionConfigOptionsCapabilities flags the session config-option shapes the
// client understands; today only boolean exists — an empty object is the
// capability, so a non-nil pointer means yes.
type SessionConfigOptionsCapabilities struct {
	Boolean *struct{} `json:"boolean,omitempty"`
}

type AuthClientCapabilities struct {
	Terminal bool `json:"terminal"`
}

func DefaultClientCapabilities() ClientCapabilities {
	caps := ClientCapabilities{
		FS:          FileSystemCapabilities{ReadTextFile: true, WriteTextFile: true},
		Terminal:    true,
		Auth:        AuthClientCapabilities{Terminal: true},
		Elicitation: map[string]any{"form": map[string]any{}, "url": map[string]any{}},
		// Cursor only exposes model parameters (effort, fast, context, ...) to
		// clients opting into its parameterized picker. These use the same
		// config-option updates and setters as our existing dynamic picker.
		Meta: json.RawMessage(`{"parameterizedModelPicker":true}`),
	}
	caps.Session.ConfigOptions = &SessionConfigOptionsCapabilities{Boolean: &struct{}{}}
	return caps
}

type TerminalCreateRequest struct {
	SessionID       string   `json:"sessionId"`
	Command         string   `json:"command"`
	Args            []string `json:"args,omitempty"`
	Env             []EnvVar `json:"env,omitempty"`
	Cwd             string   `json:"cwd,omitempty"`
	OutputByteLimit *int64   `json:"outputByteLimit,omitempty"`
}

type TerminalCreateResponse struct {
	TerminalID string `json:"terminalId"`
}

type TerminalRef struct {
	SessionID  string `json:"sessionId"`
	TerminalID string `json:"terminalId"`
}

type TerminalOutputResponse struct {
	Output     string              `json:"output"`
	Truncated  bool                `json:"truncated"`
	ExitStatus *TerminalExitStatus `json:"exitStatus,omitempty"`
}

type TerminalExitStatus struct {
	ExitCode *int    `json:"exitCode,omitempty"`
	Signal   *string `json:"signal,omitempty"`
}

func ParsePermissionToolCall(raw json.RawMessage) ToolCall {
	var tc ToolCall
	_ = json.Unmarshal(raw, &tc)
	if tc.ToolCallID == "" {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		if v, ok := m["toolCallId"].(string); ok {
			tc.ToolCallID = v
		}
	}
	return tc
}
