// Outbound mentions: a group reply that names someone as "@<digits>" — the
// phone number or LID the contacts directory shows for that participant — goes
// out as an extended text message whose ContextInfo.MentionedJID names every
// participant the text marks, with the text marker rewritten to the form
// WhatsApp expects for that group's addressing mode: a LID user in a
// lid-addressed group, the phone number otherwise. A marker no participant
// answers to is left exactly as written, and a group whose participant list
// cannot be read sends the reply as plain text. Nothing here can fail a send:
// a mention is never worth losing or delaying a reply over.
package whatsapp

import (
	"context"
	"slices"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
)

// mentionCacheTTL is how long a group's participant lookup serves mentions
// before WhatsApp is asked again. A failed lookup is cached for the same
// span, so one unreadable group does not cost a request per reply.
const mentionCacheTTL = 2 * time.Minute

// mentionTarget is one participant a text marker may name: the JID WhatsApp
// expects in ContextInfo.MentionedJID and the digits its "@" marker carries.
type mentionTarget struct {
	jid    types.JID
	marker string
}

// mentionIndex is one group's cached participant lookup.
type mentionIndex struct {
	at      time.Time
	targets map[string]mentionTarget
}

// applyMentions rewrites every "@<digits>" marker a participant answers to
// into that participant's marker and returns the text with the MentionedJID
// list, in first-appearance order and without repeats. A marker no
// participant answers to stays as written; text that marks nobody comes back
// unchanged with no JIDs.
func applyMentions(text string, targets map[string]mentionTarget) (string, []string) {
	if len(targets) == 0 || !marksNumber(text) {
		return text, nil
	}
	var b strings.Builder
	b.Grow(len(text))
	var jids []types.JID
	for i := 0; i < len(text); {
		if text[i] != '@' {
			b.WriteByte(text[i])
			i++
			continue
		}
		j := i + 1
		for j < len(text) && text[j] >= '0' && text[j] <= '9' {
			j++
		}
		digits := text[i+1 : j]
		target, ok := targets[digits]
		if digits == "" || !ok {
			b.WriteString(text[i:j])
			i = j
			continue
		}
		b.WriteString("@")
		b.WriteString(target.marker)
		if !slices.Contains(jids, target.jid) {
			jids = append(jids, target.jid)
		}
		i = j
	}
	if len(jids) == 0 {
		return text, nil
	}
	out := make([]string, 0, len(jids))
	for _, jid := range jids {
		out = append(out, jid.String())
	}
	return b.String(), out
}

// mentionIndexes builds a group's participant lookup: every participant
// answers to their phone number and their LID, and what the mention becomes
// follows the group's addressing mode. skip holds the linked account's own
// addresses, which the account never mentions.
func mentionIndexes(info *types.GroupInfo, skip map[string]bool) map[string]mentionTarget {
	targets := map[string]mentionTarget{}
	if info == nil {
		return targets
	}
	lid := info.AddressingMode == types.AddressingModeLID
	for _, p := range info.Participants {
		jid, marker := mentionOf(p, lid)
		if jid.IsEmpty() || marker == "" {
			continue
		}
		for _, number := range []string{normalizeNumber(p.PhoneNumber.User), normalizeNumber(p.LID.User), normalizeNumber(p.JID.User)} {
			if number == "" || skip[number] {
				continue
			}
			if _, ok := targets[number]; !ok {
				targets[number] = mentionTarget{jid: jid, marker: marker}
			}
		}
	}
	return targets
}

// mentionOf is the mention JID and the marker digits of one participant: in a
// lid-addressed group the LID, and a participant without one cannot be
// mentioned there; otherwise the phone number.
func mentionOf(p types.GroupParticipant, lid bool) (types.JID, string) {
	if lid {
		j := p.LID.ToNonAD()
		if j.IsEmpty() && isLIDServer(p.JID) {
			j = p.JID.ToNonAD()
		}
		if j.IsEmpty() || j.User == "" {
			return types.EmptyJID, ""
		}
		return j, j.User
	}
	j := p.PhoneNumber.ToNonAD()
	if j.IsEmpty() && userServer(p.JID) {
		j = p.JID.ToNonAD()
	}
	if j.IsEmpty() || j.User == "" {
		return types.EmptyJID, ""
	}
	return j, j.User
}

// isLIDServer reports whether a JID is a LID address rather than a phone
// number.
func isLIDServer(jid types.JID) bool {
	return jid.Server == types.HiddenUserServer || jid.Server == types.HostedLIDServer
}

// marksNumber reports whether the text carries an "@<digits>" marker — the
// only form a mention can take. Anything else starting with "@", an email
// address included, costs no lookup.
func marksNumber(text string) bool {
	for i := 0; i+1 < len(text); i++ {
		if text[i] == '@' && text[i+1] >= '0' && text[i+1] <= '9' {
			return true
		}
	}
	return false
}

// replyMessage is what Send puts on the wire: an extended text message naming
// the participants the text marks, or plain text when the chat is not a group
// or nothing resolved.
func (c *Channel) replyMessage(ctx context.Context, lc lookupClient, jid types.JID, text string) *waE2E.Message {
	if mentioned, jids := c.mentions(ctx, lc, jid, text); len(jids) > 0 {
		return &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text:        &mentioned,
			ContextInfo: &waE2E.ContextInfo{MentionedJID: jids},
		}}
	}
	return &waE2E.Message{Conversation: &text}
}

// mentions is a reply's text and MentionedJID list for one chat: a direct
// chat and a text with no "@" need no lookup at all.
func (c *Channel) mentions(ctx context.Context, lc lookupClient, jid types.JID, text string) (string, []string) {
	if lc == nil || jid.Server != types.GroupServer || !marksNumber(text) {
		return text, nil
	}
	return applyMentions(text, c.mentionTargets(ctx, lc, jid))
}

// mentionTargets is the cached participant lookup for one group, fetched
// through the lookup client when the cache is cold. Every failure answers no
// targets rather than an error.
func (c *Channel) mentionTargets(ctx context.Context, lc lookupClient, jid types.JID) map[string]mentionTarget {
	key := jid.ToNonAD().String()
	c.mentionMu.Lock()
	if cached, ok := c.mentionIdx[key]; ok && time.Since(cached.at) < mentionCacheTTL {
		c.mentionMu.Unlock()
		return cached.targets
	}
	c.mentionMu.Unlock()
	var targets map[string]mentionTarget
	info, err := lc.GetGroupInfo(ctx, jid)
	switch {
	case err != nil:
		c.log.Warn("could not read the group's participants for a mention", "group", key, "error", err)
	case info != nil:
		targets = mentionIndexes(info, c.ownIDs())
	}
	c.mentionMu.Lock()
	if c.mentionIdx == nil {
		c.mentionIdx = map[string]mentionIndex{}
	}
	c.mentionIdx[key] = mentionIndex{at: time.Now(), targets: targets}
	c.mentionMu.Unlock()
	return targets
}
