package valueobject

import (
	"errors"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// AgentFileWriteApproval describes whether a client-mediated agent write
// still needs the owner's approval, apart from any request the agent made.
type AgentFileWriteApproval struct {
	InSessionFolders         bool
	AgentBypassesPermissions bool
}

// Required reports whether the client must ask its approver. The agent's
// bypass mode does not cover files outside its session folders.
func (w AgentFileWriteApproval) Required() bool {
	return !w.InSessionFolders || !w.AgentBypassesPermissions
}

// ApprovalOption is one answer an approval request offers. ID is the
// runtime's own token for the answer; Choice is its normalized meaning.
type ApprovalOption struct {
	ID     string
	Name   string
	Choice enum.ApprovalChoice
}

// ApprovalRequest is a permission question a running agent raised about
// one of its tool calls.
type ApprovalRequest struct {
	id      string
	callID  string
	title   string
	input   string
	action  enum.ToolAction
	options []ApprovalOption
	// paths are the actionable locations the request normalized from the
	// tool call — the files a read, write, or move would touch. A scoped
	// contact's policy answer reads them; nothing else does.
	paths []string
	// tool is the MCP tool name the agent reported in a structured field
	// — mcp__<server>__<tool> — never read from a title. "" means the
	// request named none.
	tool string
	// name is the name the owner's tool hooks judge the request under: the
	// agent's own name for the tool, or its ACP kind when it reports none.
	name string
}

// NewApprovalRequest validates the request: it needs an id and at least
// one option, and every option needs an id and a known choice.
func NewApprovalRequest(id, callID, title, input string, action enum.ToolAction, options []ApprovalOption) (ApprovalRequest, error) {
	if id == "" {
		return ApprovalRequest{}, errors.New("approval request id is required")
	}
	if len(options) == 0 {
		return ApprovalRequest{}, errors.New("approval request offers no options")
	}
	for _, o := range options {
		if o.ID == "" {
			return ApprovalRequest{}, errors.New("approval option id is required")
		}
		if _, ok := enum.ParseApprovalChoice(o.Choice.String()); !ok {
			return ApprovalRequest{}, errors.New("approval option has an unknown choice")
		}
	}
	return ApprovalRequest{
		id: id, callID: callID, title: title, input: input,
		action: enum.ParseToolAction(action.String()), options: slices.Clone(options),
	}, nil
}

func (r ApprovalRequest) ID() string                { return r.id }
func (r ApprovalRequest) CallID() string            { return r.callID }
func (r ApprovalRequest) Title() string             { return r.title }
func (r ApprovalRequest) Input() string             { return r.input }
func (r ApprovalRequest) Action() enum.ToolAction   { return r.action }
func (r ApprovalRequest) Options() []ApprovalOption { return slices.Clone(r.options) }
func (r ApprovalRequest) Paths() []string           { return slices.Clone(r.paths) }

// WithPaths returns the request carrying the actionable locations its
// tool call named. The request is immutable; callers build it once.
func (r ApprovalRequest) WithPaths(paths []string) ApprovalRequest {
	r.paths = slices.Clone(paths)
	return r
}

// WithTool returns the request carrying the MCP tool name its agent
// reported in a structured field. The request is immutable; callers build
// it once.
func (r ApprovalRequest) WithTool(name string) ApprovalRequest {
	r.tool = name
	return r
}

func (r ApprovalRequest) Tool() string { return r.tool }

// WithName returns the request carrying the name its tool hooks judge it
// under. The request is immutable; callers build it once.
func (r ApprovalRequest) WithName(name string) ApprovalRequest {
	r.name = name
	return r
}

// Name is the agent's own name for the tool, or its ACP kind when it reports
// none.
func (r ApprovalRequest) Name() string { return r.name }

// NamesMCPTool reports whether the request named an MCP tool — its tool
// string starts with mcp__. Only a structured name counts; a title never
// does.
func (r ApprovalRequest) NamesMCPTool() bool { return strings.HasPrefix(r.tool, "mcp__") }

// MCPAttachment is one MCP server a restricted turn was handed, under the
// per-turn alias the agent reports in its tool names: Alias is the
// session name (<server>_<nonce>), Server the real server it fronts, and
// Transport how that server is reached.
type MCPAttachment struct {
	Alias     string
	Server    string
	Transport enum.MCPTransport
}

// Bundled reports whether the attachment is a NusaShell-bundled server:
// a restricted turn is never handed an owner-configured local executable,
// so a non-remote attachment is always NusaShell's own — the relay judges
// each of its calls.
func (a MCPAttachment) Bundled() bool { return !a.Transport.Remote() }

// Attached finds the turn attachment the request's tool name belongs to:
// the entry whose mcp__<Alias>__ prefix the name continues with a
// non-empty tool. An entry with an empty Alias never matches.
func (r ApprovalRequest) Attached(attached []MCPAttachment) (MCPAttachment, bool) {
	for _, a := range attached {
		if a.Alias == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(r.tool, "mcp__"+a.Alias+"__"); ok && rest != "" {
			return a, true
		}
	}
	return MCPAttachment{}, false
}

// Option finds an offered option by id.
func (r ApprovalRequest) Option(id string) (ApprovalOption, bool) {
	for _, o := range r.options {
		if o.ID == id {
			return o, true
		}
	}
	return ApprovalOption{}, false
}

// AutoAnswer is the option a policy picks without asking: the first
// offered one-time allow, then any allow. ok is false when the policy
// must ask, or when the request offers no allow at all.
func (r ApprovalRequest) AutoAnswer(policy enum.ApprovalPolicy) (ApprovalOption, bool) {
	if !policy.AutoApproves(r.action) {
		return ApprovalOption{}, false
	}
	return r.AllowAnswer()
}

// AllowAnswer is the option that allows the request — once when offered,
// else always. ok is false when the request offers no allowing answer.
func (r ApprovalRequest) AllowAnswer() (ApprovalOption, bool) {
	for _, want := range []enum.ApprovalChoice{enum.ApprovalAllowOnce, enum.ApprovalAllowAlways} {
		for _, o := range r.options {
			if o.Choice == want {
				return o, true
			}
		}
	}
	return ApprovalOption{}, false
}

// RejectAnswer is the option that declines the request once, used when the
// owner cannot answer (the turn ended or was cancelled). ok is false when
// the request offers no rejection.
func (r ApprovalRequest) RejectAnswer() (ApprovalOption, bool) {
	for _, want := range []enum.ApprovalChoice{enum.ApprovalRejectOnce, enum.ApprovalRejectAlways} {
		for _, o := range r.options {
			if o.Choice == want {
				return o, true
			}
		}
	}
	return ApprovalOption{}, false
}
