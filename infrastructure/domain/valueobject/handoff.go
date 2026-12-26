package valueobject

import (
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// Handoff is the provenance of a brief a fusion lead handed its sidekick. Like
// a relay it rides the message as its own record: the body is the brief the
// lead wrote, and the frame a model reads around it — what kind of handoff
// this is and how to answer — is rendered at request time, never stored.
type Handoff struct {
	Kind  enum.HandoffKind `json:"kind"`
	ID    string           `json:"id,omitempty"`
	Label string           `json:"label,omitempty"`
	Title string           `json:"title,omitempty"`
}

// NewHandoff records the lead that handed the brief over. The name is
// cleaned the way a relay title is. An empty id leaves the lead unnamed.
func NewHandoff(kind enum.HandoffKind, id, label, title string) Handoff {
	return Handoff{Kind: kind, ID: strings.TrimSpace(id), Label: strings.TrimSpace(label), Title: cleanRelayTitle(title)}
}

// Set reports whether the record names a handoff at all.
func (h Handoff) Set() bool { return h.Kind != "" }

// Head is the text a model reads ahead of the brief. A stored lead id
// puts one line ahead of the kind's own text; a handoff without one
// keeps today's text byte for byte.
func (h Handoff) Head() string {
	lead := ""
	if h.ID != "" {
		lead = "[From lead thread " + Relay{ID: h.ID, Label: h.Label, Title: h.Title}.Display() + " (" + h.ID + ")]\n"
	}
	switch h.Kind {
	case enum.HandoffFirst:
		return lead + "This is your first handoff from the lead. Work it to completion, then end your final message with a concise report of what you did, the evidence (diffs, test output, paths), and anything you need from the lead.\n\n<lead_handoff>\n"
	case enum.HandoffNext:
		return lead + "This is your next handoff from the lead. You continue from your previous context.\n\n<lead_handoff>\n"
	case enum.HandoffUpdate:
		return lead + "The lead sent an update for the handoff you are working on. Fold it in and continue (or wind down, if that is what it asks):\n\n<lead_update>\n"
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
