package job

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// replyStream is one turn step's durable shadow (#302): every
// client-visible transcript event is appended to the room's stream
// journal — synced before the event may publish — under one provisional
// message id the canonical commit later reuses. The caller serializes all
// access; the recorder never touches the Conversation aggregate itself
// (ADR-0008), only the storage port.
//
// Once a journal write fails the recorder latches: s.err suppresses every
// later event and persist refuses the canonical write, because publishing
// output the journal never kept would claim a durability that does not
// exist. Control events — status, finished, requests, clock — carry no
// transcript data and pass through untouched until that latch; an event
// that carries its canonical transcript part (media, plan, a resolved
// approval or elicitation, a steer fold) is durable like any other.
type replyStream struct {
	store   drepo.Conversation
	convID  string
	head    drepo.ReplyStreamHead
	started bool
	err     error
}

func newReplyStream(store drepo.Conversation, convID string, author valueobject.Author) *replyStream {
	return &replyStream{
		store:  store,
		convID: convID,
		head:   drepo.ReplyStreamHead{Author: author},
	}
}

// newToolReplyStream opens the tool-preview shadow (#302): the journal
// records one pending call's streamed output chunks against the existing
// owner message they preview — MessageID, author, and CreatedAt come from
// that message verbatim, so a crash mid-tool patches the same call the
// live turn would have settled. Only CallID output pieces are journaled;
// the call's terminal result stays canonical-only.
func newToolReplyStream(store drepo.Conversation, convID string, owner entity.Message, callID string) *replyStream {
	return &replyStream{
		store:  store,
		convID: convID,
		head: drepo.ReplyStreamHead{
			MessageID:  owner.ID(),
			Author:     owner.Author(),
			CreatedAt:  owner.CreatedAt(),
			ToolCallID: callID,
		},
	}
}

// record journals one turn event and reports whether it may publish. A
// durable event returns true only after its Begin/Append landed; control
// and empty events always may. The first durable event mints the
// provisional identity — a throwaway assistant message supplies the id
// and start time the head, the interrupted projection, and the canonical
// reply all share.
func (s *replyStream) record(ctx context.Context, ev event.TurnEvent) bool {
	if s.err != nil {
		return false
	}
	var piece drepo.ReplyStreamPiece
	durable := true
	// An event carrying its canonical transcript part journals that part
	// verbatim — the resolved approval/elicitation and steer folds land
	// here, as do media and plan — the same bytes finish assembly would
	// append, so recovery rebuilds them without a second definition.
	if part, ok := ev.TranscriptPart(); ok {
		piece.Part = &part
	} else {
		switch ev.Kind() {
		case enum.TurnEventDelta:
			if ev.Delta() == "" {
				durable = false
			} else {
				part := entity.MessagePart{Kind: entity.MessagePartText, Text: ev.Delta()}
				piece.Part = &part
			}
		case enum.TurnEventReasoning, enum.TurnEventReasoningSummary:
			if ev.Delta() == "" {
				durable = false
			} else {
				part := entity.MessagePart{Kind: entity.MessagePartReasoning, Text: ev.Delta()}
				piece.Part = &part
			}
		case enum.TurnEventToolCall:
			call := ev.ToolCall()
			piece.Call = &call
		case enum.TurnEventToolOutput:
			if ev.Delta() == "" {
				durable = false
			} else {
				piece.CallID = ev.ToolCall().ID()
				piece.Output = ev.Delta()
			}
		case enum.TurnEventToolResult:
			failed := ev.ToolFailed()
			piece.CallID = ev.ToolCall().ID()
			piece.Result = &failed
		default:
			durable = false
		}
	}
	if !durable {
		return true
	}
	// Journal I/O rides a detached context: a cancel landing mid-stream
	// must not drop output the owner already watched arrive.
	jctx := context.WithoutCancel(ctx)
	if !s.started {
		if s.head.MessageID == "" {
			// Reply mode mints the provisional identity lazily; a tool
			// preview head already names its existing owner message.
			seed, err := entity.NewMessage(enum.RoleAssistant, "")
			if err != nil {
				s.err = apperror.New(500, "could not save streamed output", err)
				return false
			}
			s.head.MessageID = seed.ID()
			s.head.CreatedAt = seed.CreatedAt()
		}
		if err := s.store.BeginReplyStream(jctx, s.convID, s.head, piece); err != nil {
			s.err = apperror.New(500, "could not save streamed output", err)
			return false
		}
		s.started = true
		return true
	}
	if err := s.store.AppendReplyStream(jctx, s.convID, piece); err != nil {
		s.err = apperror.New(500, "could not save streamed output", err)
		return false
	}
	return true
}

// persist commits the turn's canonical assistant message. When the
// journal streamed, the message takes the reserved id so the idempotent
// commit reconciles against it — author and createdAt stay the runtime
// message's own. The journal is deliberately not cleared here: the
// caller clears it only after the normal outcome save lands, so a crash
// between the two still leaves the evidence. With nothing durable
// recorded the ordinary append path runs unchanged; a latched journal
// error refuses the write entirely — an unfiltered canonical message
// would claim durability the journal never kept.
func (s *replyStream) persist(ctx context.Context, msg *entity.Message) error {
	if s.err != nil {
		return s.err
	}
	if s.head.ToolCallID != "" {
		// A tool preview journal shadows output chunks on an existing
		// message — there is no assistant reply for it to commit.
		return errors.New("tool preview stream has no assistant message to persist")
	}
	if !s.started {
		_, err := s.store.AppendMessage(ctx, s.convID, *msg)
		return err
	}
	msg.SetID(s.head.MessageID)
	_, err := s.store.PersistStreamMessage(ctx, s.convID, *msg)
	return err
}

// streamCall is one call's recovery state: the latest introduction's
// metadata plus the output chunks and terminal verdict accumulated
// separately, so a repeated introduction updates identity without
// touching evidence already journaled.
type streamCall struct {
	call   entity.ToolCall
	output strings.Builder
	result *bool
}

// clear drops the room's journal once its content is canonical. It is a
// no-op for a stream that never began, and rides a detached context: the
// journal is evidence until the canonical commit lands, and a dead turn
// ctx must not strand it.
func (s *replyStream) clear(ctx context.Context) error {
	if !s.started {
		return nil
	}
	return s.store.ClearStreamJournal(context.WithoutCancel(ctx), s.convID)
}

// readInterruptedReply reads the room's journal and projects it into the
// interrupted assistant reply a dead or failed turn leaves behind — the
// same identity a live persist would have used, every call closed
// honestly. It persists nothing and clears nothing: callers own those
// writes. A missing, empty, or torn-to-nothing journal reports ok=false;
// a read error reports the error and keeps the file.
func readInterruptedReply(ctx context.Context, store drepo.ReplyStreams, convID string, cause enum.InterruptCause) (entity.Message, bool, error) {
	head, pieces, err := store.ReadReplyStream(ctx, convID)
	if err != nil {
		return entity.Message{}, false, err
	}
	if len(pieces) == 0 {
		return entity.Message{}, false, nil
	}
	if head.ToolCallID != "" {
		return entity.Message{}, false, fmt.Errorf("stream journal %s: tool preview journal is not an assistant reply", convID)
	}
	msg, err := projectInterruptedReply(head, pieces, cause)
	if err != nil {
		return entity.Message{}, false, err
	}
	return msg, true, nil
}

// projectInterruptedReply folds journaled pieces into the interrupted
// assistant reply they describe — the pure half of readInterruptedReply,
// shared with the boot recovery's read-once dispatch.
func projectInterruptedReply(head drepo.ReplyStreamHead, pieces []drepo.ReplyStreamPiece, cause enum.InterruptCause) (entity.Message, error) {
	var content strings.Builder
	var parts []entity.MessagePart
	calls := map[string]*streamCall{}
	var callOrder []string
	curKind, planIdx := "", -1
	var curText strings.Builder
	flush := func() {
		if curText.Len() == 0 {
			return
		}
		parts = append(parts, entity.MessagePart{Kind: curKind, Text: curText.String()})
		curText.Reset()
	}
	for _, piece := range pieces {
		switch {
		case piece.Part != nil:
			p := *piece.Part
			switch p.Kind {
			case entity.MessagePartText:
				content.WriteString(p.Text)
				if curKind == entity.MessagePartText {
					curText.WriteString(p.Text)
				} else {
					flush()
					curKind = entity.MessagePartText
					curText.WriteString(p.Text)
				}
			case entity.MessagePartReasoning:
				if curKind == entity.MessagePartReasoning {
					curText.WriteString(p.Text)
				} else {
					flush()
					curKind = entity.MessagePartReasoning
					curText.WriteString(p.Text)
				}
			case entity.MessagePartPlan:
				// A plan event carries the whole current plan: later
				// updates rewrite the first plan part's text in place.
				flush()
				curKind = ""
				if planIdx >= 0 {
					parts[planIdx].Text = p.Text
				} else {
					planIdx = len(parts)
					parts = append(parts, p)
				}
			default:
				flush()
				curKind = ""
				parts = append(parts, p)
			}
		case piece.Call != nil:
			flush()
			curKind = ""
			id := piece.Call.ID()
			if st, ok := calls[id]; ok {
				st.call = *piece.Call
			} else {
				calls[id] = &streamCall{call: *piece.Call}
				callOrder = append(callOrder, id)
				parts = append(parts, entity.MessagePart{Kind: entity.MessagePartToolCall, ToolCallID: id})
			}
		case piece.CallID != "":
			st, ok := calls[piece.CallID]
			if !ok {
				return entity.Message{}, fmt.Errorf("stream journal: activity for unknown call %q", piece.CallID)
			}
			if piece.Output != "" {
				st.output.WriteString(piece.Output)
			}
			if piece.Result != nil {
				failed := *piece.Result
				st.result = &failed
			}
		}
	}
	flush()

	msg, err := entity.NewMessage(enum.RoleAssistant, content.String())
	if err != nil {
		return entity.Message{}, err
	}
	msg.SetID(head.MessageID)
	msg.SetAuthor(head.Author)
	msg.SetCreatedAt(head.CreatedAt)
	msg.SetFinishReason(enum.FinishReasonInterrupted)
	msg.SetInterruptCause(cause)
	msg.SetParts(parts)
	for _, id := range callOrder {
		st := calls[id]
		call := st.call
		out := st.output.String()
		if st.result == nil {
			// Still open when the process died: terminal evidence, never
			// executable — the stamp is what keeps #301's tail continuable
			// and decision 8's no-rerun rule standing.
			call.SetFailed(true)
			marker := "interrupted"
			if cause == enum.InterruptCauseDied {
				marker = "interrupted — nusashell died before this tool finished"
			}
			if out != "" {
				out += "\n"
			}
			out += marker
			call.SetStoredOutput(out, "")
		} else {
			call.SetFailed(*st.result)
			call.SetStoredOutput(out, "")
		}
		if err := msg.AddToolCall(call); err != nil {
			return entity.Message{}, err
		}
	}
	return msg, nil
}

// RecoverReplyStream materializes a room's pending reply journal into the
// canonical assistant message after a hard death (#302). It runs before
// death-settle and continuation eligibility: the recovered reply is what
// the interrupted projection and the auto-continue tail read.
//
// The journal's head supplies the message id, author, and start time —
// the same identity a live persist would have used — so a crash between
// the canonical append and the journal clear reconciles by id instead of
// duplicating. Canonical commit first, journal clear second: a crash
// between them leaves the journal for the next boot, whose idempotent
// persist finds the message already canonical and only clears. An
// empty, missing, or torn-first journal is debris: it is cleared and
// reports false; a read error leaves the file for the next boot and
// fails the caller instead.
func RecoverReplyStream(ctx context.Context, store drepo.Conversation, convID string, cause enum.InterruptCause) (bool, error) {
	head, pieces, err := store.ReadReplyStream(ctx, convID)
	if err != nil {
		return false, err
	}
	if len(pieces) == 0 {
		if err := store.ClearStreamJournal(ctx, convID); err != nil {
			return false, err
		}
		return false, nil
	}
	if head.ToolCallID != "" {
		// Tool-preview journal: the patch lands on the call's existing
		// owner message. The helper never clears — this entry clears
		// exactly once, and only after the patch succeeded.
		if _, err := recoverToolStream(ctx, store, convID, head, pieces, cause); err != nil {
			return false, err
		}
		if err := store.ClearStreamJournal(ctx, convID); err != nil {
			return true, err
		}
		return true, nil
	}
	msg, err := projectInterruptedReply(head, pieces, cause)
	if err != nil {
		return false, err
	}
	if _, err := store.PersistStreamMessage(ctx, convID, msg); err != nil {
		return false, err
	}
	if err := store.ClearStreamJournal(ctx, convID); err != nil {
		return true, err
	}
	return true, nil
}

// recoverToolStream commits a tool-preview journal onto the call it
// shadowed (#302): the latest active message owning head.ToolCallID must
// be head.MessageID's owner and an origin call — a reused id on a
// different message is corruption, never a patch target, and nothing is
// cleared. A call that already HasOutput is canonical truth: it is
// returned as-is and no duplicate patch is written. Otherwise the
// journaled chunks concatenate in arrival order, the interruption
// marker closes them, the call is marked failed, and the canonical
// patch lands through UpdateToolCallOutput on a detached context.
func recoverToolStream(ctx context.Context, store drepo.Conversation, convID string, head drepo.ReplyStreamHead, pieces []drepo.ReplyStreamPiece, cause enum.InterruptCause) (entity.ToolCall, error) {
	conv, err := store.Load(ctx, convID)
	if err != nil {
		return entity.ToolCall{}, err
	}
	var call entity.ToolCall
	found := false
	msgs := conv.Messages()
	for i := len(msgs) - 1; i >= 0 && !found; i-- {
		for _, tc := range msgs[i].ToolCalls() {
			if tc.ID() != head.ToolCallID {
				continue
			}
			if msgs[i].ID() != head.MessageID {
				return entity.ToolCall{}, fmt.Errorf("stream journal %s: call %s belongs to message %s, not head owner %s", convID, head.ToolCallID, msgs[i].ID(), head.MessageID)
			}
			if tc.Type() != enum.TooltypeOrigin {
				return entity.ToolCall{}, fmt.Errorf("stream journal %s: call %s on message %s is %s, not an origin call", convID, head.ToolCallID, head.MessageID, tc.Type())
			}
			call, found = tc, true
			break
		}
	}
	if !found {
		return entity.ToolCall{}, fmt.Errorf("stream journal %s: no active message owns call %s", convID, head.ToolCallID)
	}
	if call.HasOutput() {
		// The canonical patch already landed before the crash — the
		// journal is debris the caller clears; nothing is appended twice.
		return call, nil
	}
	var out strings.Builder
	for _, p := range pieces {
		out.WriteString(p.Output)
	}
	marker := "interrupted"
	if cause == enum.InterruptCauseDied {
		marker = "interrupted — nusashell died before this tool finished"
	}
	out.WriteString("\n" + marker)
	call.SetFailed(true)
	call.SetStoredOutput(out.String(), call.OutputLatency())
	jctx := context.WithoutCancel(ctx)
	if err := store.UpdateToolCallOutput(jctx, convID, call); err != nil {
		return entity.ToolCall{}, err
	}
	return call, nil
}
