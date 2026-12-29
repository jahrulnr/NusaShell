package enum

// TurnStatus names a harness-side wait a running turn reports while no
// provider output is moving, so the owner can tell a pause from a stall.
type TurnStatus string

const (
	// TurnStatusRetryWait marks a pause before the harness retries a
	// transient provider failure (rate limit or upstream 5xx). The pause
	// length rides in the event.
	TurnStatusRetryWait TurnStatus = "retry_wait"
	// TurnStatusCompacting marks the harness summarizing history to fit the
	// context window before the model is called.
	TurnStatusCompacting TurnStatus = "compacting"
	// TurnStatusOffline marks that the provider could not be reached and
	// neither could the network; the turn waits for the connection to return.
	TurnStatusOffline TurnStatus = "offline"
	// TurnStatusSlowDown marks the pause the owner asked for before a model
	// call (conversation.slow_down). The pause length rides in the event.
	TurnStatusSlowDown TurnStatus = "slow_down"
	// TurnStatusRunningHooks marks a wait on the owner's lifecycle hooks
	// (ADR-0023): the turn reported it once hooks outlasted a second.
	TurnStatusRunningHooks TurnStatus = "hooks"
)

func (s TurnStatus) String() string {
	return string(s)
}
