package enum

// GuardCheckpoint is where the guard (ADR-0015 §4) judges a contact's
// behalf: the contact's incoming message, a tool call the assistant is
// about to run for them, or the reply about to be sent to them.
type GuardCheckpoint string

const (
	// GuardInput judges the contact's message before the assistant acts.
	GuardInput GuardCheckpoint = "input"
	// GuardTool judges one proposed tool call.
	GuardTool GuardCheckpoint = "tool"
	// GuardReply judges the outgoing reply.
	GuardReply GuardCheckpoint = "reply"
)

// String returns the stored checkpoint value.
func (c GuardCheckpoint) String() string { return string(c) }

// ParseGuardCheckpoint validates a stored or input checkpoint.
func ParseGuardCheckpoint(v string) (GuardCheckpoint, bool) {
	switch c := GuardCheckpoint(v); c {
	case GuardInput, GuardTool, GuardReply:
		return c, true
	}
	return "", false
}

// GuardVerdict is the guard's answer to one check.
type GuardVerdict string

const (
	// GuardAllow lets the action proceed.
	GuardAllow GuardVerdict = "allow"
	// GuardDeny refuses it.
	GuardDeny GuardVerdict = "deny"
	// GuardEscalate asks the owner to decide.
	GuardEscalate GuardVerdict = "escalate"
)

// String returns the stored verdict value.
func (v GuardVerdict) String() string { return string(v) }

// ParseGuardVerdict validates a stored or model-supplied verdict.
func ParseGuardVerdict(v string) (GuardVerdict, bool) {
	switch r := GuardVerdict(v); r {
	case GuardAllow, GuardDeny, GuardEscalate:
		return r, true
	}
	return "", false
}

// GuardResolution is the owner's answer to an escalation: the recorded
// decision is settled allowed or denied, or it lapses expired.
type GuardResolution string

const (
	// GuardAllowed records the owner allowed the escalated action.
	GuardAllowed GuardResolution = "allowed"
	// GuardDenied records the owner denied it.
	GuardDenied GuardResolution = "denied"
	// GuardExpired records that it lapsed without an answer.
	GuardExpired GuardResolution = "expired"
)

// String returns the stored resolution value.
func (r GuardResolution) String() string { return string(r) }

// ParseGuardResolution validates a stored or owner-supplied resolution.
func ParseGuardResolution(v string) (GuardResolution, bool) {
	switch r := GuardResolution(v); r {
	case GuardAllowed, GuardDenied, GuardExpired:
		return r, true
	}
	return "", false
}
