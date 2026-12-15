package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// InboundMessage is one message an external chat sent that the channel let
// through its own gates (enabled and group policy).
type InboundMessage struct {
	Chat valueobject.ChatRef
	// MessageID is unique per channel; it deduplicates redeliveries.
	MessageID  string
	SenderID   string
	SenderName string
	// Sender are the identities the channel asserts are this sender,
	// preferred first (a WhatsApp phone-number JID before its LID).
	Sender []valueobject.ContactIdentity
	// FromOwner is set by the application from the sender's contact
	// (ADR-0015); a channel never sets it, and the application overwrites it.
	FromOwner bool
	// ChatName is the group's name, or the sender's for a direct chat.
	ChatName string
	// Text carries a bracketed note for media that could not be fetched,
	// so the room knows something was lost.
	Text string
	// Quote is what the message replies to: the quoted message's text, or a
	// label for what it was when it had none ("an image"). Empty when the
	// message replies to nothing.
	Quote string
	Group bool
	// Addressed reports the message was written to this account by the
	// chat's own rules: every direct-chat message, every group message under
	// the "all" policy, and under "mention" an @mention of the account, a
	// reply to a message this account's channel sent, a vote on a poll it
	// sent, or a pick through its inline mode. A group message that is not
	// addressed reaches a room only as one of the channel package's own
	// commands.
	Addressed bool
	// Files are the media the message carried, downloaded.
	Files []ChannelFile
	// Vote is a vote on a poll this channel sent; such a message carries
	// nothing else.
	Vote *PollVote
	// Inline marks a message written through the bot's inline mode: its
	// @tokens were picked from ChannelMentions.
	Inline bool
	At     time.Time
}

// ChannelFile is a file a chat sent or a reply sends to a chat.
type ChannelFile struct {
	Name      string
	MediaType string
	Data      []byte
}

// MaxChannelFile bounds one file a channel takes in or sends out.
const MaxChannelFile = 25 << 20

// PollVote is a vote on a poll the channel sent: the poll's id as SendPoll
// returned it, and the options now picked (empty when the voter took their
// vote back, nil when the vote could not be read).
type PollVote struct {
	PollID   string
	Selected []string
}

// ChannelMention is a thread or project a chat can name while it writes,
// for surfaces that suggest them (Telegram inline mode). Token is what
// the message gets: "@label".
type ChannelMention struct {
	Kind  string // conversation or project
	ID    string
	Token string
	Title string
}

// AdmitQuery is a sender a channel is about to take a message from.
type AdmitQuery struct {
	Channel    string
	Sender     []valueobject.ContactIdentity
	ChatID     string
	ChatName   string // the group's title as the channel knows it; "" in a direct chat or when unknown
	Group      bool
	SenderName string
}

// GroupName is one group's current title as its channel reports it.
type GroupName struct {
	ChatID string
	Name   string
}

// InboundHandler takes messages from channels. HandleInbound must return
// quickly; the work it starts runs on its own.
type InboundHandler interface {
	// Admit is an early gate: a channel asks it before downloading media or
	// doing other work for a message; HandleInbound still decides on its own.
	Admit(ctx context.Context, q AdmitQuery) bool
	HandleInbound(ctx context.Context, in InboundMessage)
	// Mentions are the threads and projects matching query, best first.
	Mentions(ctx context.Context, query string) []ChannelMention
	// HandleReceipt reports how far messages this app sent got: delivered
	// or read, by the ids Channel.Send returned.
	HandleReceipt(ctx context.Context, channel string, messageIDs []string, receipt valueobject.Receipt)
	// HandleGroupNames reports the channel's current titles for groups it
	// knows, whether or not any message from them is answered. The handler
	// renames groups the owner registered and ignores the rest — it never
	// creates or enables a record.
	HandleGroupNames(ctx context.Context, channel string, names []GroupName)
}

// FileSender is a channel that delivers files. Files are sent one by one
// after the reply's text.
type FileSender interface {
	SendFile(ctx context.Context, chat valueobject.ChatRef, f ChannelFile) error
}

// PollSender is a channel with native polls. maxSelectable 1 is a
// single-choice poll. The id it returns comes back on PollVote.
type PollSender interface {
	SendPoll(ctx context.Context, chat valueobject.ChatRef, question string, options []string, maxSelectable int) (string, error)
}

// CommandMenu is a channel with a per-chat "/" menu. SyncCommands puts the
// room's agent commands after the channel's own; none puts the chat back
// on the default menu. Failures are the adapter's to log: a menu is never
// worth failing a turn.
type CommandMenu interface {
	SyncCommands(ctx context.Context, chat valueobject.ChatRef, cmds []AgentCommand)
}

// DirectoryPerson is one person a channel can name without a message.
type DirectoryPerson struct {
	ExternalID string // the channel's address (JID / user id)
	Name       string // the owner's own name for them (address book / full name), "" if none
	PushName   string // the name they gave themselves, "" if none
	Alias      string // the same person's other address on this channel when the channel knows it (PN for a LID, LID for a PN), "" if none
}

// DirectoryGroup is one group the account is in.
type DirectoryGroup struct {
	ChatID       string
	Name         string
	Participants int
}

// ChannelDirectory is what a channel can list on its own. An error string per
// half says that half is unavailable now (e.g. "WhatsApp is not connected");
// the other half may still be there.
type ChannelDirectory struct {
	People      []DirectoryPerson
	PeopleError string
	Groups      []DirectoryGroup
	GroupsError string
}

// DirectorySource is the optional capability of a channel that can list
// people and groups. A channel that cannot enumerate them (a Telegram bot)
// simply does not implement it, and the directory says so honestly.
type DirectorySource interface {
	Directory(ctx context.Context) ChannelDirectory
}

// ChannelPairing is the server-owned projection of a live pairing attempt:
// method "qr" while a QR code is offered, "phone" while an 8-character
// code waits to be entered on the phone (Code is empty for the moment the
// request is still in flight). It is transient — it never survives into
// channel settings, and it clears on success, cancel, disconnect, logout,
// or timeout.
type ChannelPairing struct {
	Method string `json:"method"`
	Code   string `json:"code,omitempty"`
}

// PhonePairer is the optional capability of a channel that pairs by phone
// number instead of, or besides, a QR code. PairPhone starts one attempt
// and returns once the channel shows its code in Status; only one attempt
// is active at a time. CancelPhonePairing abandons it and hands the view
// back to the channel's other pairing method when one is still live.
// Neither persists the submitted number: the attempt is transient.
type PhonePairer interface {
	PairPhone(ctx context.Context, phone string) error
	CancelPhonePairing(ctx context.Context) error
}

// PictureSource is the optional capability of a channel that fetches a
// chat's profile picture on demand — a user, a LID, or a group — through
// its live connection, without any archived message behind it. full asks
// for the full image instead of the preview. The answer is an ordinary
// channel file; the channel keeps no copy of the picture or of the URL it
// was fetched from.
type PictureSource interface {
	PictureFile(ctx context.Context, chat string, full bool) (ChannelFile, error)
}

// MediaSource is a channel that can download the media of an archived message.
type MediaSource interface {
	MediaFile(ctx context.Context, chat, id string) (ChannelFile, error)
}

// ChannelStatus is what the owner sees about a channel.
type ChannelStatus struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
	// IngestOnly keeps inbound messages for search and never lets them
	// become a turn.
	IngestOnly bool `json:"ingestOnly,omitempty"`
	Connected  bool `json:"connected"`
	// State is the channel's own word: unpaired, pairing, connecting,
	// connected, disconnected, error, …
	State   string `json:"state"`
	Detail  string `json:"detail,omitempty"`
	Account string `json:"account,omitempty"`
	HasQR   bool   `json:"hasQr,omitempty"`
	// PairPhone reports the channel offers phone-number pairing.
	PairPhone bool `json:"pairPhone,omitempty"`
	// Pairing is the live pairing attempt, when one is.
	Pairing   *ChannelPairing `json:"pairing,omitempty"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

// Channel is an external chat surface the owner can reach their rooms from.
// Adapters own their wire, text format, and the identities they report for
// a sender; who may talk is the contacts' decision, asked through
// InboundHandler.Admit. Send takes Markdown and renders it for the surface.
type Channel interface {
	Name() string
	// Start begins work in the background and returns at once; messages
	// that pass the channel's gates go to handler.
	Start(ctx context.Context, handler InboundHandler) error
	Stop() error
	Status() ChannelStatus
	// Send delivers one message to a chat, split when the chat caps its
	// length, and returns the chat's ids of what it sent.
	Send(ctx context.Context, chat valueobject.ChatRef, markdown string) ([]string, error)
	// Typing shows that a reply is being prepared until stop is called.
	Typing(ctx context.Context, chat valueobject.ChatRef) (stop func())

	// Connect, Disconnect, and Logout control the channel's session; QR
	// returns a pairing image when the channel pairs by QR code.
	Connect(ctx context.Context) error
	Disconnect() error
	Logout(ctx context.Context) error
	QR(ctx context.Context) ([]byte, error)
	// Settings and UpdateSettings read and write the channel's own
	// settings document; secret fields are write-only.
	Settings(ctx context.Context) (json.RawMessage, error)
	UpdateSettings(ctx context.Context, doc json.RawMessage) error
}

// TransientError is a channel failure a retry may fix: the server refused
// the request without taking it (rate limit, overload). A transport error is
// not one — the message may already have been accepted, and a duplicate
// reply is worse than a reported loss.
type TransientError interface {
	error
	Transient() bool
}
