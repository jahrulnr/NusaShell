package valueobject

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// OwnerMarker is the line a model reads above a message the channel
// recognized as the owner's. It is a hint for the model, not authentication:
// the channel strips the same line from anything a sender typed.
const OwnerMarker = "[This message comes from the owner]"

// chatQuoteRunes bounds the quoted message a reply carries.
const chatQuoteRunes = 120

// ChannelActor is server-asserted authorization input. It never renders in
// Head or public DTOs.
type ChannelActor struct {
	ChatID     string            `json:"chatId"`
	Thread     string            `json:"thread,omitempty"`
	Group      bool              `json:"group,omitempty"`
	Identities []ContactIdentity `json:"identities"`
}

// ChatSource is the provenance of a message a linked chat (WhatsApp, Telegram)
// delivered: which channel, who wrote it in a group, whether the channel
// recognized the owner, what it replies to, and how many attached files could
// not be passed on. It rides the message as its own record — the body is what
// the sender typed — so a surface draws the sender and quote from data and the
// head a model reads is rendered at request time, never stored.
type ChatSource struct {
	Channel string `json:"channel"`
	// Actor is the verified sender identity a channel asserted for this
	// line. The channel sets it; it is authorization input for the job,
	// never display data.
	Actor *ChannelActor `json:"actor,omitempty"`
	// Sender is the sender's display name in a group; empty in a private chat.
	Sender string `json:"sender,omitempty"`
	// Owner says the channel recognized the owner as the sender.
	Owner bool `json:"owner,omitempty"`
	// Quote is the message this one replies to, folded to one bounded line.
	Quote string `json:"quote,omitempty"`
	// Lost counts the files the sender attached that could not be passed on.
	Lost int `json:"lost,omitempty"`
	// SpeakerBrief is the owner's brief about this sender, in a group.
	// Request-time only: rendered into the replay beside the sender's name
	// on their first line of a window, never persisted and never sent to a
	// client — the `json:"-"` tag keeps it out of the stored record.
	SpeakerBrief string `json:"-"`
}

// NewChatSource normalizes a channel's facts: the sender and quote fold to one
// line and the quote is bounded. The channel has already stripped marker
// shapes from the sender's name.
func NewChatSource(channel, sender string, owner bool, quote string, lost int) ChatSource {
	q := strings.Join(strings.Fields(quote), " ")
	if utf8.RuneCountInString(q) > chatQuoteRunes {
		q = string([]rune(q)[:chatQuoteRunes-1]) + "…"
	}
	return ChatSource{
		Channel: strings.TrimSpace(channel),
		Sender:  strings.Join(strings.Fields(sender), " "),
		Owner:   owner,
		Quote:   q,
		Lost:    max(lost, 0),
	}
}

// Set reports whether the record names a chat at all.
func (c ChatSource) Set() bool { return c.Channel != "" }

// Head is the text a model reads ahead of the sender's words: the owner
// marker, the files that did not arrive, then the group sender's name and the
// message being answered — "Ana: [In reply to: shall we?]\n" — so a short
// answer such as "yes" still means something to the room.
func (c ChatSource) Head() string {
	var b strings.Builder
	if c.Owner {
		b.WriteString(OwnerMarker + "\n")
	}
	if c.Lost > 0 {
		fmt.Fprintf(&b, "[%d more file(s) the sender attached could not be passed on.]\n", c.Lost)
	}
	if c.Sender != "" {
		b.WriteString(c.Sender)
		// The brief folds to one line so it cannot break the
		// "name: message" frame the model reads.
		if brief := strings.Join(strings.Fields(c.SpeakerBrief), " "); brief != "" {
			b.WriteString(" [who they are, per the owner: " + brief + "]")
		}
		b.WriteString(": ")
	}
	if c.Quote != "" {
		b.WriteString("[In reply to: " + c.Quote + "]\n")
	}
	return b.String()
}
