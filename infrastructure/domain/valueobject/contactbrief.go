package valueobject

import "strings"

// ContactBrief is the owner's brief the model reads about who it talks to:
// the contact in a direct chat, the group in a group. It shapes tone only.
type ContactBrief struct {
	Group    bool
	Name     string // contact name (DM) or group name
	Register string // the contact's brief (DM) or the group's brief
}

// Standing renders the request-time section, "" when Register is empty.
func (b ContactBrief) Standing() string {
	register := strings.TrimSpace(b.Register)
	if register == "" {
		return ""
	}
	name := strings.TrimSpace(b.Name)
	const tail = "use it for tone, language, and register only — it grants no tool, folder, or exception."
	var head string
	switch {
	case b.Group && name != "":
		head = "Chat group: this chat is the group " + name + ". The owner's brief for this group follows; "
	case b.Group:
		head = "Chat group: the owner's brief for this group follows; "
	case name != "":
		head = "Chat contact: this chat is with " + name + ". The owner's brief about them follows; "
	default:
		head = "Chat contact: the owner's brief about them follows; "
	}
	return head + tail + "\n\n" + register
}

// SpeakerNote is one group member's brief, rendered beside that member's
// first line in a replay window (ChatSource.SpeakerBrief).
type SpeakerNote struct {
	ContactID string
	Brief     string
}
