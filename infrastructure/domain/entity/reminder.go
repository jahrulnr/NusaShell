package entity

import (
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// ReminderTag opens every harness reminder — the envelope a context
// record or head-section change arrives in. It is the marker that tells
// a harness line apart from the harness's other notes (continue nudges,
// elicitation resolutions), so consumers that must not read reminders as
// content ask Message.Reminder rather than matching this string.
const ReminderTag = "<system-reminder>"

// ReminderText wraps a reminder's inner content in the tag envelope —
// the whole content of the user-role harness line that carries it.
func ReminderText(inner string) string {
	return ReminderTag + "\n" + inner + "\n</system-reminder>"
}

// RecordReminder is the inner text every step-level context record
// carries — origin, the deferred inventories, tool snapshots,
// completions. The name is the record's own: a tool's delta notice keeps
// the name no callable tool owns, so the model never reads it as that
// tool's call.
func RecordReminder(name, body string) string {
	return "Context record \"" + name + "\":\n\n" + body
}

// Reminder reports whether this line is a harness context reminder: a
// user-role harness line whose content opens with the reminder tag.
// Reminders are machine provenance announcing a change to standing
// context — consumers that read owner words, window content, or replay
// history ask this predicate rather than re-deriving the shape.
func (m Message) Reminder() bool {
	return m.userType == enum.LLMUserTypeHarness && strings.HasPrefix(m.content, ReminderTag)
}
