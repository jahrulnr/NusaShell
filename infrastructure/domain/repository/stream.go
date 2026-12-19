package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ReplyStreamHead opens a room's reply-stream journal: the provisional
// message id the canonical commit will use, who wrote the reply, and when
// the stream began. The id is reserved before the first piece lands, so a
// crash mid-stream and the eventual assistant message share one identity.
type ReplyStreamHead struct {
	MessageID string
	Author    valueobject.Author
	CreatedAt time.Time
	// ToolCallID selects tool-preview mode (#302): the journal then
	// shadows one pending call's streamed output chunks on the existing
	// owner message — MessageID names that message, and every piece is
	// CallID activity for this call. Empty keeps the reply-stream shape.
	ToolCallID string
}

// ReplyStreamPiece is one durable increment of a streamed reply. Exactly
// one payload form is set: Part carries a transcript part, Call carries a
// tool call's identity, and CallID addresses call activity — Output for
// one output chunk, Result for the terminal verdict.
type ReplyStreamPiece struct {
	Part   *entity.MessagePart
	Call   *entity.ToolCall
	CallID string
	Output string
	Result *bool
}

// ReplyStreams is the per-room stream journal port (#302): an append-only
// record of one in-flight assistant reply or tool-output preview, fsynced
// before the caller may publish what it carries. Ordinary history readers
// never see it — the journal is the durability shadow of a reply until
// PersistStreamMessage commits the canonical message, after which the
// journal is cleared.
type ReplyStreams interface {
	// BeginReplyStream creates the room's journal with its head record and
	// first piece, exclusively: an existing journal is refused untouched.
	BeginReplyStream(ctx context.Context, convID string, head ReplyStreamHead, first ReplyStreamPiece) error

	// AppendReplyStream adds one piece to an existing journal. It never
	// recreates a missing journal.
	AppendReplyStream(ctx context.Context, convID string, piece ReplyStreamPiece) error

	// ReadReplyStream returns the journal's head and every piece in order.
	// An absent journal reads as an empty stream.
	ReadReplyStream(ctx context.Context, convID string) (ReplyStreamHead, []ReplyStreamPiece, error)

	// PersistStreamMessage commits the journal's provisional reply as the
	// canonical assistant message, idempotent by the message id: a retry
	// after a partial commit reports inserted=false and never writes a
	// second message, while repairing the metadata counters the crash may
	// have skipped. inserted reports whether the message line itself was
	// synced, even when a later step fails.
	PersistStreamMessage(ctx context.Context, convID string, msg entity.Message) (inserted bool, err error)

	// ClearStreamJournal removes the journal durably. Clearing an absent
	// journal succeeds.
	ClearStreamJournal(ctx context.Context, convID string) error
}
