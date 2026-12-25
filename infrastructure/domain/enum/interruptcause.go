package enum

// InterruptCause names why a turn was cut, for the room's stored
// interruption record and the partial reply it left behind. The values
// are the contract's vocabulary: restart is a planned shutdown cutting
// the turn, died is the process dying without its teardown — power loss,
// a kill, a crash; their signature is one — user is the owner's own stop,
// caller-gone is a caller that left without a verdict, and transient is a
// transport failure that cut the stream.
type InterruptCause string

const (
	// InterruptCauseRestart marks a turn a planned shutdown cut — the
	// teardown ran and recorded it.
	InterruptCauseRestart InterruptCause = "restart"
	// InterruptCauseDied marks a turn the process died under without
	// teardown — the stored running word a boot finds with no live turn.
	// Power loss, a kill, and a crash share the one signature, so the
	// cause does not pretend to know which.
	InterruptCauseDied InterruptCause = "died"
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
	case InterruptCauseRestart, InterruptCauseDied, InterruptCauseUser, InterruptCauseCallerGone, InterruptCauseTransient:
		return c, true
	}
	return "", false
}
