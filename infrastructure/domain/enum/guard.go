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

// GuardVerdict is the guard's answer to one check. It is binary: a
// question the guard cannot judge is a deny (ADR-0015 §4).
type GuardVerdict string

const (
	// GuardAllow lets the action proceed.
	GuardAllow GuardVerdict = "allow"
	// GuardDeny refuses it.
	GuardDeny GuardVerdict = "deny"
)

// String returns the stored verdict value.
func (v GuardVerdict) String() string { return string(v) }

// ParseGuardVerdict validates a stored or model-supplied verdict.
func ParseGuardVerdict(v string) (GuardVerdict, bool) {
	switch r := GuardVerdict(v); r {
	case GuardAllow, GuardDeny:
		return r, true
	}
	return "", false
}
