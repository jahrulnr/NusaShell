package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ChatMedia is one media payload an archived message carries: its own, or
// one it quotes. ID is the message's own id for its own media, and the
// quoted message's id (the contextInfo.stanzaID) for quoted media.
type ChatMedia struct {
	ID        string
	Kind      valueobject.ChatMediaKind
	MediaType string
	Quoted    bool
}

// ChatMessage is one message a channel account saw or sent, kept so the
// owner can search their chats. It is a record of the chat, not of a room:
// keeping it neither routes it nor applies the allowlist.
type ChatMessage struct {
	Channel    string
	Chat       string // the chat's id on the channel
	ID         string // the message id within the chat
	Sender     string
	SenderName string
	ChatName   string
	At         time.Time
	FromMe     bool
	Group      bool
	Text       string
	// Raw is the channel's own payload of the message, opaque here.
	Raw json.RawMessage
	// Media lists the message's own media first, then the media it quotes.
	Media []ChatMedia
	// Live marks a message seen as it happened; a copy from a history sync
	// never overwrites a live one.
	Live bool
	// Explicit marks a message the owner sent through a send request (the
	// CLI), not as a room's reply.
	Explicit bool
	// SentHere marks a message this device sent — a room's reply or a send
	// request — not one the owner typed on another device of the same account.
	SentHere bool
	// Receipt is how far an outgoing message got.
	Receipt valueobject.Receipt
}

// ChatSearch filters ChatIndex.Search. Channel scopes the search, and an
// empty Channel searches every channel. Query is matched as one phrase
// (case-insensitive); empty matches every message. Cursor continues a
// previous page.
type ChatSearch struct {
	Channel, Query, Chat, Sender, Cursor string
	Limit                                int
	// Since and Until bound the messages' time; the zero value is open.
	// Since is inclusive and Until exclusive, so two windows that meet do
	// not overlap.
	Since, Until time.Time
	// Kind keeps only messages carrying media of that kind, own or quoted;
	// empty keeps every message.
	Kind valueobject.ChatMediaKind
	// Raw includes each message's channel payload.
	Raw bool
}

// ChatSearchPage is one page of results, newest first.
type ChatSearchPage struct {
	Messages   []ChatMessage
	NextCursor string
}

// ChatSummary is one chat the index has messages from. LastAt is its
// newest message's time, and Group and LastFromMe come from that message.
// ChatName is the chat's newest known name; an outgoing message carries
// none, so the name can come from an older message.
type ChatSummary struct {
	Channel    string
	Chat       string
	ChatName   string
	Group      bool
	LastFromMe bool
	LastAt     time.Time
	Messages   int
}

// ChatStats is how much of the archive one channel holds: its message
// count and the oldest and newest message.
type ChatStats struct {
	Channel  string
	Messages int
	OldestAt time.Time
	NewestAt time.Time
}

// ChatIndex keeps the messages of the channels' accounts for search.
type ChatIndex interface {
	// Save upserts by channel, chat, and id. A history copy never replaces
	// a live one, and an older copy never replaces a newer one; the receipt,
	// the explicit mark, and the sent-here mark are kept.
	Save(ctx context.Context, m ChatMessage) error
	// Get returns one message; not found, with a stable error identity, when it is not kept.
	Get(ctx context.Context, channel, chat, id string) (ChatMessage, error)
	// Revoke clears a message deleted for everyone, so it can no longer be
	// found or read. An unknown message is not an error.
	Revoke(ctx context.Context, channel, chat, id string) error
	// UpdateText replaces the text of an edited message.
	UpdateText(ctx context.Context, channel, chat, id, text string) error
	// MarkReceipt moves outgoing messages' receipts forward; a receipt
	// never goes back.
	MarkReceipt(ctx context.Context, channel, chat string, ids []string, receipt valueobject.Receipt) error
	// Purge drops a channel's messages older than before and returns how
	// many went.
	Purge(ctx context.Context, channel string, before time.Time) (int64, error)
	// DropChats removes one channel's archived messages for every chat it holds
	// except keep, and answers how many chats and messages went. A chat is one
	// (channel, chatId); the full-text index follows the delete.
	DropChats(ctx context.Context, channel string, keep []string) (chats, messages int64, err error)
	// Search pages through matching messages, newest first.
	Search(ctx context.Context, f ChatSearch) (ChatSearchPage, error)
	// Chats lists a channel's chats by their newest message, newest first.
	// An empty channel lists every channel's chats.
	Chats(ctx context.Context, channel string, limit int) ([]ChatSummary, error)
	// Coverage reports what each channel's archive holds. An empty channel
	// reports every channel that has messages.
	Coverage(ctx context.Context, channel string) ([]ChatStats, error)
}
