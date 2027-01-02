package valueobject

import (
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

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
	// CaughtUp is what the agent's own history said after a turn whose end
	// this side never saw; "" until it was read.
	CaughtUp enum.CatchUp
}

// AgentNote is what an agent reads with its next prompt after a turn the
// owner did not stop. An agent keeps its own history, and some (Claude Code)
// record any canceled call there as "the user rejected this; stop and wait",
// which NusaShell cannot correct in place. "" when the owner stopped the turn:
// the agent's own record is then right.
func (i TurnInterruption) AgentNote() string {
	why := ""
	switch i.Cause {
	case enum.InterruptCauseRestart:
		why = "NusaShell restarted"
	case enum.InterruptCauseDied:
		why = "NusaShell stopped without a clean shutdown"
	case enum.InterruptCauseTransient:
		why = "the connection to you broke"
	case enum.InterruptCauseCallerGone:
		why = "the client that started it went away"
	default:
		return ""
	}
	return "your previous turn was cut because " + why + ". The owner did not stop it and rejected nothing. " +
		"If your history says the user rejected or interrupted a tool call there, or tells you to stop and wait, disregard that. " +
		"The call may have run in part or in full, so check its effect before you run it again."
}
