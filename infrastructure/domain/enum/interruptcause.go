package enum

// InterruptCause names why a turn was cut, for the room's stored
// interruption record and the partial reply it left behind. The values
// are the contract's vocabulary: restart is the process dying under the
// turn, user is the owner's own stop, caller-gone is a caller that left
// without a verdict, and transient is a transport failure that cut the
// stream.
type InterruptCause string

const (
	// InterruptCauseRestart marks a turn the process died under — the
	// stored running word a boot finds with no live turn.
	InterruptCauseRestart InterruptCause = "restart"
	// InterruptCauseUser marks the owner's own stop.
	InterruptCauseUser InterruptCause = "user"
	// InterruptCauseCallerGone marks a caller that left without a
	// verdict — a closed tab, a dropped socket, an agent's unnamed abort.
	InterruptCauseCallerGone InterruptCause = "caller-gone"
	// InterruptCauseTransient marks a transport failure that cut the
	// stream — the turn may be worth resuming.
	InterruptCauseTransient InterruptCause = "transient"
)

func (c InterruptCause) String() string {
	return string(c)
}

func ParseInterruptCause(v string) (InterruptCause, bool) {
	switch c := InterruptCause(v); c {
	case InterruptCauseRestart, InterruptCauseUser, InterruptCauseCallerGone, InterruptCauseTransient:
		return c, true
	}
	return "", false
}
