package enum

// InputStatus is the lifecycle state of one durable accepted owner input
// (ADR-0006 §2-3). waiting is the state a committed acceptance creates;
// claimed belongs to the one worker that took it; persisted and recalled
// are terminal; held is an owner-decision barrier, never terminal.
type InputStatus string

const (
	// InputStatusWaiting marks an accepted input still in FIFO order,
	// eligible for the drain gate.
	InputStatusWaiting InputStatus = "waiting"
	// InputStatusClaimed marks an input one worker took for execution.
	InputStatusClaimed InputStatus = "claimed"
	// InputStatusPersisted marks an input whose canonical user line is
	// committed to room history under the same inputId. Terminal.
	InputStatusPersisted InputStatus = "persisted"
	// InputStatusRecalled marks an input the owner withdrew before claim.
	// Terminal.
	InputStatusRecalled InputStatus = "recalled"
	// InputStatusHeld marks an input aged past the hold rule: never
	// auto-run, never auto-deleted, waiting on resume or cancel.
	InputStatusHeld InputStatus = "held"
)

func (s InputStatus) String() string { return string(s) }

func ParseInputStatus(v string) (InputStatus, bool) {
	switch s := InputStatus(v); s {
	case InputStatusWaiting, InputStatusClaimed, InputStatusPersisted, InputStatusRecalled, InputStatusHeld:
		return s, true
	}
	return "", false
}
