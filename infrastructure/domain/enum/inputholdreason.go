package enum

// InputHoldReason is why a durable accepted input is held (ADR-0006 §5 as
// amended 2026-12-08): aged means it waited past the hold window; failed
// means the room's last turn ended failed or owner-stopped, so the queue
// waits for the owner's decision rather than firing into a room the owner
// is still watching.
type InputHoldReason string

const (
	// InputHoldReasonAged marks a record the 12-hour hold evaluation held.
	InputHoldReasonAged InputHoldReason = "aged"
	// InputHoldReasonFailed marks records a failed or owner-stopped turn held.
	InputHoldReasonFailed InputHoldReason = "failed"
)

func (r InputHoldReason) String() string { return string(r) }

func ParseInputHoldReason(v string) (InputHoldReason, bool) {
	switch r := InputHoldReason(v); r {
	case InputHoldReasonAged, InputHoldReasonFailed:
		return r, true
	}
	return "", false
}
