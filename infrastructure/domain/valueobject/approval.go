package valueobject

import (
	"errors"
	"slices"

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

// GuardEscalation marks an approval request that is the guard asking
// the owner to decide (ADR-0015 §4): which checkpoint escalated, who it
// concerns, and why. It rides the request so surfaces can show it and
// routes can keep it off the contact's chat.
type GuardEscalation struct {
	Checkpoint enum.GuardCheckpoint
	Contact    string
	Reason     string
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
	// guard, when set, marks this request as a guard escalation to the
	// owner rather than an agent permission question.
	guard *GuardEscalation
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

// WithGuardEscalation returns the request marked as a guard escalation
// for the owner. The request is immutable; callers build it once.
func (r ApprovalRequest) WithGuardEscalation(e GuardEscalation) ApprovalRequest {
	r.guard = &e
	return r
}

// GuardEscalation reports the guard escalation marker this request
// carries, if any.
func (r ApprovalRequest) GuardEscalation() (GuardEscalation, bool) {
	if r.guard == nil {
		return GuardEscalation{}, false
	}
	return *r.guard, true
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
