package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ReplyStreamHead identifies a stream in a room's history: a reply being
// written, or the live output of one tool call (ADR-0030). The id is
// reserved before the first piece lands, so a crash mid-stream and the
// eventual assistant message share one identity.
type ReplyStreamHead struct {
	MessageID string
	Author    valueobject.Author
	CreatedAt time.Time
	// ToolCallID selects a tool preview: the stream then records one pending
	// call's output chunks. MessageID names the stored message that owns the
	// call, and every piece is output of this call. Empty is a reply.
	ToolCallID string
}

// MaxCallPreview bounds the live output a stream records for one call. The
// result is stored whole when the call ends; the recording is what a crash
// leaves, and a command can print more than a history should carry.
const MaxCallPreview = 64 << 10

// ReplyStreamPiece is one increment of a stream. Exactly one payload form is
// set: Part carries a transcript part, Call carries a tool call's identity,
// and CallID addresses call activity — Output for an output chunk, Result for
// the terminal verdict.
type ReplyStreamPiece struct {
	Part   *entity.MessagePart
	Call   *entity.ToolCall
	CallID string
	Output string
	Result *bool
}

// ReplyStream is one stream as it is stored.
type ReplyStream struct {
	Head   ReplyStreamHead
	Pieces []ReplyStreamPiece
}

// ReplyStreams appends a reply to the room's history while it is being
// written (ADR-0030). A stream is open until its message is committed — a
// tool preview until the call's output is — and ordinary readers do not see
// an open one: it is what a crash leaves behind.
type ReplyStreams interface {
	// BeginReplyStream writes a stream's first pieces together with its head.
	BeginReplyStream(ctx context.Context, convID string, head ReplyStreamHead, pieces []ReplyStreamPiece) error

	// AppendReplyStream adds pieces to a stream that began. The pieces land in
	// one synced write.
	AppendReplyStream(ctx context.Context, convID string, head ReplyStreamHead, pieces []ReplyStreamPiece) error

	// OpenReplyStreams returns the room's open streams, oldest first.
	OpenReplyStreams(ctx context.Context, convID string) ([]ReplyStream, error)

	// PersistStreamMessage commits a streamed reply as the canonical assistant
	// message, which closes its stream. What the stream already holds is not
	// written a second time. It is idempotent by the message id: a retry after
	// a partial commit reports inserted=false and never writes a second
	// message, while repairing the metadata counters a crash may have skipped.
	// inserted reports whether the message line itself was synced, even when a
	// later step fails.
	PersistStreamMessage(ctx context.Context, convID string, msg entity.Message) (inserted bool, err error)

	// RecountMessages brings the metadata counters back in step with the
	// history after a crash between a message and its count.
	RecountMessages(ctx context.Context, convID string) error
}

// FoldedReply is what the pieces of a reply add up to.
type FoldedReply struct {
	Content string
	Parts   []entity.MessagePart
	Calls   []FoldedCall
}

// FoldedCall is one tool call of a folded reply. Result is nil while the call
// has no verdict.
type FoldedCall struct {
	Call   entity.ToolCall
	Output string
	Result *bool
}

// Call finds a folded call by its id.
func (f FoldedReply) Call(id string) (FoldedCall, bool) {
	for _, c := range f.Calls {
		if c.Call.ID() == id {
			return c, true
		}
	}
	return FoldedCall{}, false
}

// FoldReply adds a reply's pieces up in arrival order: text and reasoning join
// the run they continue, a plan replaces the plan before it, and a repeated
// call introduction replaces the call's description without touching its
// output.
func FoldReply(pieces []ReplyStreamPiece) (FoldedReply, error) {
	var out FoldedReply
	var content, run strings.Builder
	runKind, plan := "", -1
	flush := func() {
		if run.Len() > 0 {
			out.Parts = append(out.Parts, entity.MessagePart{Kind: runKind, Text: run.String()})
			run.Reset()
		}
		runKind = ""
	}
	calls := map[string]int{}
	outputs := map[string]*strings.Builder{}
	for _, piece := range pieces {
		switch {
		case piece.Part != nil:
			p := *piece.Part
			switch p.Kind {
			case entity.MessagePartText, entity.MessagePartReasoning:
				if runKind != p.Kind {
					flush()
					runKind = p.Kind
				}
				run.WriteString(p.Text)
				if p.Kind == entity.MessagePartText {
					content.WriteString(p.Text)
				}
			case entity.MessagePartPlan:
				flush()
				if plan >= 0 {
					out.Parts[plan].Text = p.Text
				} else {
					plan = len(out.Parts)
					out.Parts = append(out.Parts, p)
				}
			default:
				flush()
				out.Parts = append(out.Parts, p)
			}
		case piece.Call != nil:
			flush()
			id := piece.Call.ID()
			if i, ok := calls[id]; ok {
				out.Calls[i].Call = *piece.Call
				continue
			}
			calls[id] = len(out.Calls)
			outputs[id] = &strings.Builder{}
			out.Calls = append(out.Calls, FoldedCall{Call: *piece.Call})
			out.Parts = append(out.Parts, entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: id})
		case piece.CallID != "":
			i, ok := calls[piece.CallID]
			if !ok {
				return FoldedReply{}, fmt.Errorf("reply stream: activity for unknown call %q", piece.CallID)
			}
			outputs[piece.CallID].WriteString(piece.Output)
			if piece.Result != nil {
				failed := *piece.Result
				out.Calls[i].Result = &failed
			}
		}
	}
	flush()
	out.Content = content.String()
	for id, i := range calls {
		out.Calls[i].Output = outputs[id].String()
	}
	return out, nil
}
