package enum

// LLMUserType marks the provenance of a user-role message: origin is real
// end-user input, system is a system-generated payload carried by a user
// message (e.g. the instruction a fold is written with), compaction is the
// checkpoint that fold leaves behind (a system payload too, but one the UI
// draws as the boundary between sealed history and the live tail), relay is a
// prompt another thread sent into this room — user content the owner did not
// type here, so the room never offers to edit it — event is an operational
// event the harness delivered to the resident assistant (a heartbeat tick or a
// monitoring source), a system payload the UI draws as its own card — and
// harness is a line the harness itself wrote into the room (an auto-continue
// nudge, a resume prompt): server payload like system, but never the owner's
// words, so no title, edit, or memory may quote it — and dispatch is a prompt
// NusaShell itself sent into a room for an automation or the project board.
type LLMUserType string

const (
	// origin for real user message
	LLMUserTypeOrigin LLMUserType = "origin"
	// system for system message (example: compaction need placed at user message)
	LLMUserTypeSystem LLMUserType = "system"
	// compaction marks the checkpoint a fold writes: the head of the live tail,
	// holding the handoff for everything sealed before it.
	LLMUserTypeCompaction LLMUserType = "compaction"
	// relay for a prompt delivered by another thread through the conversation
	// tool: it reads as owner input to the model, but the owner cannot rewrite
	// another room's words from this room.
	LLMUserTypeRelay LLMUserType = "relay"
	// event for a system event the harness delivered to the resident
	// assistant; the message carries its SystemEvent record.
	LLMUserTypeEvent LLMUserType = "event"
	// harness for a line the harness wrote into the room itself — an
	// auto-continue nudge or a resume prompt. It prompts the model like
	// owner input but is never the owner's words.
	LLMUserTypeHarness LLMUserType = "harness"
	// dispatch for a prompt an automation or the project board sent into
	// this room. It prompts the model like a relay; it is never owner
	// input, never editable, and never a title or a memory quote.
	LLMUserTypeDispatch LLMUserType = "dispatch"
)

func (t LLMUserType) String() string {
	return string(t)
}

// SystemPayload reports whether the type is a payload the server wrote into a
// user-role message rather than words the owner typed. Every such message is
// handled alike — counted as no owner turn, never editable — and the types
// differ only on the wire, where a checkpoint's boundary is drawn and a plain
// note's is not.
func (t LLMUserType) SystemPayload() bool {
	return t == LLMUserTypeSystem || t == LLMUserTypeCompaction || t == LLMUserTypeEvent || t == LLMUserTypeHarness
}

// OwnerInput reports whether the line is the owner's own words in this room —
// the only text an edit, a title, or a memory may quote. The empty type is an
// old record's owner line; "origin" is the explicit mark. A relayed prompt is
// input the model answers but not the owner's words here, so it is not owner
// input either.
func (t LLMUserType) OwnerInput() bool {
	return t == "" || t == LLMUserTypeOrigin
}

// OwnerSide reports whether the line started a turn on the owner's side:
// the owner's own words, or a prompt an automation or the board sent on
// the owner's behalf. A relay, an event, and a harness line did not.
func (t LLMUserType) OwnerSide() bool {
	return t.OwnerInput() || t == LLMUserTypeDispatch
}

// AnswersPrompt reports whether the line is a prompt the room owes an
// answer to: the owner's words, a relay, an event, or a dispatch.
func (t LLMUserType) AnswersPrompt() bool {
	return t.OwnerInput() || t == LLMUserTypeRelay || t == LLMUserTypeEvent || t == LLMUserTypeDispatch
}

func ParseLLMUserType(v string) (LLMUserType, bool) {
	switch t := LLMUserType(v); t {
	case LLMUserTypeOrigin, LLMUserTypeSystem, LLMUserTypeCompaction, LLMUserTypeRelay, LLMUserTypeEvent, LLMUserTypeHarness, LLMUserTypeDispatch:
		return t, true
	}
	return "", false
}
