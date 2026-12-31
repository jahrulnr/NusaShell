package enum

// InterruptCause names why a turn was cut, for the room's stored
// interruption record and the partial reply it left behind. The values
// are the contract's vocabulary: restart is a planned shutdown cutting
// the turn, died is the process dying without its teardown — power loss,
// a kill, a crash; their signature is one — user is the owner's own stop,
// caller-gone is a caller that left without a verdict, transient is a
// transport failure that cut the stream, and no-answer is a provider call
// that settled with no deliverable answer to show.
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
	// InterruptCauseNoAnswer marks a provider call that settled with no
	// deliverable answer — the reply contract refused it (an empty reply,
	// reasoning that never produced one, a blocked answer). Nothing cut
	// the stream, so it is not the transport failure transient names; the
	// reply is still owed, so it earns the automatic continuation the
	// other cuts do.
	InterruptCauseNoAnswer InterruptCause = "no-answer"
)

func (c InterruptCause) String() string {
	return string(c)
}

func ParseInterruptCause(v string) (InterruptCause, bool) {
	switch c := InterruptCause(v); c {
	case InterruptCauseRestart, InterruptCauseDied, InterruptCauseUser, InterruptCauseCallerGone, InterruptCauseTransient, InterruptCauseNoAnswer:
		return c, true
	}
	return "", false
}
