package valueobject

import (
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ContinueWindow bounds how long after the cut an automatic continuation
// may still run — measured from the interruption's own stamp. It is the
// one definition every layer reads: the aggregate's verdict, the sweep's
// cheap pre-filter, and a listener asking whether a cut turn is still owed
// a resume.
const ContinueWindow = 60 * time.Minute

// TurnInterruption is the stored outcome of a turn the harness cut: why
// it was interrupted and when. It is room state beside the terminal word,
// like TurnFailure — and for the same reason a per-room record exists at
// all: a turn cut before its reply has no assistant line to carry the
// cause. Attempted marks that an automatic resume was already tried, so
// a later reader does not start the same recovery twice.
type TurnInterruption struct {
	Cause     enum.InterruptCause
	At        time.Time
	Attempted bool
}

// ContinuePending reports whether this record still owes the room an
// automatic continuation: a restart or transient cause, the one attempt
// unspent, inside the window. The room's auto-continue permission is the
// caller's half of the predicate — this answers only what the record
// itself carries.
func (i TurnInterruption) ContinuePending(now time.Time) bool {
	if i.Attempted {
		return false
	}
	if i.Cause != enum.InterruptCauseRestart && i.Cause != enum.InterruptCauseTransient {
		return false
	}
	return now.Sub(i.At) <= ContinueWindow
}
