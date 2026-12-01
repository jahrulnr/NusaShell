package valueobject

import "github.com/jahrulnr/nusashell/infrastructure/domain/enum"

// Handoff is the provenance of a brief a fusion lead handed its sidekick. Like
// a relay it rides the message as its own record: the body is the brief the
// lead wrote, and the frame a model reads around it — what kind of handoff
// this is and how to answer — is rendered at request time, never stored.
type Handoff struct {
	Kind enum.HandoffKind `json:"kind"`
}

// Set reports whether the record names a handoff at all.
func (h Handoff) Set() bool { return h.Kind != "" }

// Head is the text a model reads ahead of the brief.
func (h Handoff) Head() string {
	switch h.Kind {
	case enum.HandoffFirst:
		return "This is your first handoff from the lead. Work it to completion, then end your final message with a concise report of what you did, the evidence (diffs, test output, paths), and anything you need from the lead.\n\n<lead_handoff>\n"
	case enum.HandoffNext:
		return "This is your next handoff from the lead. You continue from your previous context.\n\n<lead_handoff>\n"
	case enum.HandoffUpdate:
		return "The lead sent an update for the handoff you are working on. Fold it in and continue (or wind down, if that is what it asks):\n\n<lead_update>\n"
	}
	return ""
}

// Tail closes what Head opened.
func (h Handoff) Tail() string {
	switch h.Kind {
	case enum.HandoffFirst, enum.HandoffNext:
		return "\n</lead_handoff>"
	case enum.HandoffUpdate:
		return "\n</lead_update>"
	}
	return ""
}
