package enum

// EventSeverity ranks a system event delivered to the resident assistant.
// Urgency controls delivery timing only — an urgent event steers a running
// turn or starts one at once — and never grants authority to act.
type EventSeverity string

const (
	// EventRoutine waits for the assistant to be idle; a heartbeat tick is
	// always routine.
	EventRoutine EventSeverity = "routine"
	// EventUrgent is set only by the producing harness source, from an
	// observable condition where waiting would increase impact or lose work.
	EventUrgent EventSeverity = "urgent"
)

func (s EventSeverity) String() string { return string(s) }

// ParseEventSeverity reads a stored or submitted severity. Missing or
// unrecognized severity is routine: nothing becomes urgent by accident.
func ParseEventSeverity(v string) EventSeverity {
	if EventSeverity(v) == EventUrgent {
		return EventUrgent
	}
	return EventRoutine
}
