package entity

import "slices"

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// HandoffWindow is how many of a thread's newest messages are read to find a
// handoff and its report.
const HandoffWindow = 100

// HandoffStart is the index after the last input someone wrote into the
// thread: everything from there on is the work done on it. Server payloads
// (reminders, nudges, checkpoints) are user-role lines too, but nobody's
// input. It is 0 when the messages hold no input.
func HandoffStart(msgs []Message) int {
	for i, m := range slices.Backward(msgs) {

		if m.Role() == enum.RoleUser && !m.UserType().SystemPayload() {
			return i + 1
		}
	}
	return 0
}

// HandoffReport is the index of the message that reports the latest handoff:
// the last assistant message since HandoffStart that closes with text. A turn
// that broke off reports with the last text it wrote. ok is false when the
// work left no text.
func HandoffReport(msgs []Message) (index int, ok bool) {
	start := HandoffStart(msgs)
	for i := len(msgs) - 1; i >= start; i-- {
		m := msgs[i]
		if m.Role() == enum.RoleAssistant && m.Closing() != "" {
			return i, true
		}
	}
	return 0, false
}
