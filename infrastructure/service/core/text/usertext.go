package coretext

import (
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// UserText is the text a model reads for one user message: the frame its
// provenance record asks for — a relay's head naming who asked, a system
// event's head, a lead's handoff wrapped in its brief tags, a chat's sender
// and quote — rendered here at request build. The frame is never stored, so
// the body in history stays exactly what the sender wrote.
//
// It answers the message's own content for everything else — and callers use it
// for both the emptiness check and the body, so a relayed message whose body is
// empty is still a message with a head.
func UserText(m entity.Message) string {
	if d := m.Dispatch(); d.Set() {
		return d.Head() + m.Content()
	}
	if h := m.Handoff(); h.Set() {
		return h.Head() + m.Content() + h.Tail()
	}
	if m.UserType() == enum.LLMUserTypeRelay && m.Relay().ID == "" {
		return m.Relay().Head() + m.Content()
	}
	if r := m.Relay(); r.ID != "" {
		return r.Head() + m.Content()
	}
	if e := m.Event(); e.Set() {
		return e.Head() + m.Content()
	}
	if c := m.Chat(); c.Set() {
		return c.Head() + m.Content()
	}
	return m.Content()
}
