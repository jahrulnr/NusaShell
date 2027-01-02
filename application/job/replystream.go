package job

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const (
	// streamFlushAfter is how long streamed text may wait in memory before it
	// is written: what a killed process can lose of what the owner watched.
	// Writing every token instead costs a disk write of several kilobytes for
	// a few characters, and one line each in the history forever.
	streamFlushAfter = time.Second
	// streamFlushBytes writes a fast stream earlier, so the wait never holds
	// much.
	streamFlushBytes = 64 << 10
)

// previewCutNote ends a recording that reached drepo.MaxCallPreview. Only an
// interrupted call shows it: a finished one has its whole result.
const previewCutNote = "\n[the rest of this output was not recorded]"

// replyStream writes one step's reply into the room's history while it streams
// (ADR-0031), under the id the finished message will have. The caller
// serializes record; the recorder's own lock covers its flush timer. It never
// touches the Conversation aggregate (ADR-0008), only the storage port.
//
// Streamed text is published at once and written within streamFlushAfter. What
// the owner decided or wrote, and media, which cannot be made again for free,
// is written before it may publish.
//
// Once a write fails the recorder latches: every later event is suppressed, the
// attempt is cut through onFail, and persist refuses the canonical message,
// because a reply with a hole in it must not pass for the whole.
type replyStream struct {
	store  drepo.Conversation
	convID string
	head   drepo.ReplyStreamHead
	// started says the client saw something of this reply, so the attempt can
	// no longer be thrown away and repeated.
	started bool

	mu      sync.Mutex
	onFail  func()
	err     error
	written bool // the stream has lines in the history
	done    bool // its message landed: nothing may follow
	waiting []waitingPiece
	size    int
	timer   *time.Timer
	// recorded counts each call's output against drepo.MaxCallPreview.
	recorded map[string]int
}

// waitingPiece is a piece not yet written; text is its growing end.
type waitingPiece struct {
	drepo.ReplyStreamPiece
	text []byte
}

func newReplyStream(store drepo.Conversation, convID string, author valueobject.Author) *replyStream {
	return &replyStream{store: store, convID: convID, head: drepo.ReplyStreamHead{Author: author}}
}

// newToolReplyStream records one pending call's live output beside the message
// that owns the call, so a crash mid-tool leaves evidence on that call. Its
// result is stored by the call's own patch.
func newToolReplyStream(store drepo.Conversation, convID string, owner entity.Message, callID string) *replyStream {
	return &replyStream{store: store, convID: convID, head: drepo.ReplyStreamHead{
		MessageID:  owner.ID(),
		Author:     owner.Author(),
		CreatedAt:  owner.CreatedAt(),
		ToolCallID: callID,
	}}
}

// cutWith names what to cancel when a write fails outside record.
func (s *replyStream) cutWith(cancel func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onFail = cancel
}

// failure is the storage error that ended the recording, if one did.
func (s *replyStream) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// record takes one turn event and reports whether it may publish. Control
// events carry no transcript data and pass until a write has failed.
func (s *replyStream) record(ctx context.Context, ev event.TurnEvent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false
	}
	var piece drepo.ReplyStreamPiece
	first := false
	// An event carrying its canonical transcript part records that part
	// verbatim — the same value finish assembly would append, so recovery
	// rebuilds it without a second definition.
	if part, ok := ev.TranscriptPart(); ok {
		piece.Part = &part
		first = part.Kind != entity.MessagePartPlan
	} else {
		switch ev.Kind() {
		case enum.TurnEventDelta:
			piece.Part = &entity.MessagePart{Kind: entity.MessagePartText, Text: ev.Delta()}
		case enum.TurnEventReasoning, enum.TurnEventReasoningSummary:
			piece.Part = &entity.MessagePart{Kind: entity.MessagePartReasoning, Text: ev.Delta()}
		case enum.TurnEventToolCall:
			call := ev.ToolCall()
			piece.Call = &call
		case enum.TurnEventToolOutput:
			piece.CallID, piece.Output = ev.ToolCall().ID(), ev.Delta()
		case enum.TurnEventToolResult:
			failed := ev.ToolFailed()
			piece.CallID, piece.Result = ev.ToolCall().ID(), &failed
		default:
			return true
		}
		if piece.Call == nil && piece.Result == nil && ev.Delta() == "" {
			return true
		}
	}
	if s.head.MessageID == "" {
		// A throwaway message supplies the id and start time that the stream,
		// the interrupted projection, and the finished reply all share.
		seed, err := entity.NewMessage(enum.RoleAssistant, "")
		if err != nil {
			s.fail(err)
			return false
		}
		s.head.MessageID, s.head.CreatedAt = seed.ID(), seed.CreatedAt()
	}
	s.started = true
	s.wait(piece)
	if first || s.size >= streamFlushBytes {
		s.flush(ctx, false)
		return s.err == nil
	}
	if s.timer == nil && len(s.waiting) > 0 {
		ctx = context.WithoutCancel(ctx)
		s.timer = time.AfterFunc(streamFlushAfter, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.timer = nil
			if s.err != nil || s.done {
				return
			}
			s.flush(ctx, false)
			if s.err != nil && s.onFail != nil {
				s.onFail()
			}
		})
	}
	return true
}

// wait queues a piece, joining it to the one it continues.
func (s *replyStream) wait(p drepo.ReplyStreamPiece) {
	if p.Output != "" {
		had := s.recorded[p.CallID]
		if had >= drepo.MaxCallPreview {
			return
		}
		if s.recorded == nil {
			s.recorded = map[string]int{}
		}
		if room := drepo.MaxCallPreview - had; len(p.Output) > room {
			p.Output = strings.ToValidUTF8(p.Output[:room], "") + previewCutNote
			s.recorded[p.CallID] = drepo.MaxCallPreview
		} else {
			s.recorded[p.CallID] += len(p.Output)
		}
	}
	if p.Call != nil {
		// An agent describes a call again as it learns more; the newest
		// description is the one that counts.
		for i := range s.waiting {
			if c := s.waiting[i].Call; c != nil && c.ID() == p.Call.ID() {
				s.waiting[i].Call = p.Call
				return
			}
		}
	}
	w := waitingPiece{ReplyStreamPiece: p}
	runs := p.Part != nil && (p.Part.Kind == entity.MessagePartText || p.Part.Kind == entity.MessagePartReasoning)
	if runs {
		w.text = []byte(p.Part.Text)
	} else if p.Output != "" {
		w.text = []byte(p.Output)
	}
	s.size += len(w.text)
	if n := len(s.waiting); n > 0 && len(w.text) > 0 {
		last := &s.waiting[n-1]
		if runs && last.text != nil && last.Part != nil && last.Part.Kind == p.Part.Kind ||
			p.Output != "" && last.text != nil && last.Part == nil && last.CallID == p.CallID {
			last.text = append(last.text, w.text...)
			return
		}
	}
	s.waiting = append(s.waiting, w)
}

// flush writes what waits as one synced append. A character cut in half by a
// chunk border stays behind for its other half, unless all is asked for.
// Callers hold the lock.
func (s *replyStream) flush(ctx context.Context, all bool) {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.err != nil || s.done || len(s.waiting) == 0 {
		return
	}
	pieces := make([]drepo.ReplyStreamPiece, 0, len(s.waiting))
	var left []waitingPiece
	for i, w := range s.waiting {
		p := w.ReplyStreamPiece
		if w.text != nil {
			text := w.text
			if cut := halfRune(text); cut < len(text) && i == len(s.waiting)-1 && !all {
				rest := w
				rest.text = bytes.Clone(text[cut:])
				left = []waitingPiece{rest}
				text = text[:cut]
			}
			if len(text) == 0 {
				continue
			}
			if p.Part != nil {
				part := *p.Part
				part.Text = string(text)
				p.Part = &part
			} else {
				p.Output = string(text)
			}
		}
		pieces = append(pieces, p)
	}
	if len(pieces) == 0 {
		return
	}
	// Storage rides a detached context: a cancel landing mid-stream must not
	// drop output the owner already watched arrive.
	ctx = context.WithoutCancel(ctx)
	var err error
	if s.written {
		err = s.store.AppendReplyStream(ctx, s.convID, s.head, pieces)
	} else {
		err = s.store.BeginReplyStream(ctx, s.convID, s.head, pieces)
	}
	if err != nil {
		s.fail(err)
		return
	}
	s.written = true
	s.waiting, s.size = left, 0
	for _, w := range left {
		s.size += len(w.text)
	}
}

// halfRune is where an unfinished character at the end of b starts, len(b)
// when there is none.
func halfRune(b []byte) int {
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		if c := b[len(b)-i]; utf8.RuneStart(c) {
			if !utf8.FullRune(b[len(b)-i:]) {
				return len(b) - i
			}
			break
		}
	}
	return len(b)
}

func (s *replyStream) fail(err error) {
	s.err = apperror.New(500, "could not save streamed output", err)
}

// finish runs the write that closes the stream. What still waits is part of
// it, so nothing is written twice; only when it fails is the rest kept as the
// evidence it then is.
func (s *replyStream) finish(ctx context.Context, commit func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if err := commit(); err != nil {
		s.flush(ctx, true)
		return err
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.done, s.waiting, s.size = true, nil, 0
	return nil
}

// persist commits the turn's canonical assistant message under the stream's
// id — author and createdAt stay the message's own. A reply short enough to
// have left no line is one ordinary append.
func (s *replyStream) persist(ctx context.Context, msg *entity.Message) error {
	if s.head.ToolCallID != "" {
		// A tool recording belongs to a message that is already stored.
		return errors.New("tool preview stream has no assistant message to persist")
	}
	return s.finish(ctx, func() error {
		if s.head.MessageID != "" {
			msg.SetID(s.head.MessageID)
		}
		if !s.written {
			_, err := s.store.AppendMessage(ctx, s.convID, *msg)
			return err
		}
		_, err := s.store.PersistStreamMessage(ctx, s.convID, *msg)
		return err
	})
}

// stored writes everything recorded so far and reads the stream back, ok=false
// when it holds nothing.
func (s *replyStream) stored(ctx context.Context) (drepo.ReplyStream, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flush(ctx, true)
	if s.err != nil {
		return drepo.ReplyStream{}, false, s.err
	}
	open, err := s.store.OpenReplyStreams(ctx, s.convID)
	if err != nil {
		return drepo.ReplyStream{}, false, err
	}
	for _, o := range open {
		if o.Head.MessageID == s.head.MessageID && o.Head.ToolCallID == s.head.ToolCallID {
			return o, true, nil
		}
	}
	return drepo.ReplyStream{}, false, nil
}

// interrupted projects what was recorded into the interrupted assistant reply
// a dead or failed turn leaves behind. It commits nothing: callers own that.
func (s *replyStream) interrupted(ctx context.Context, cause enum.InterruptCause) (entity.Message, bool, error) {
	o, ok, err := s.stored(ctx)
	if err != nil || !ok {
		return entity.Message{}, false, err
	}
	msg, err := projectInterruptedReply(o, cause)
	if err != nil {
		return entity.Message{}, false, err
	}
	return msg, true, nil
}

// projectInterruptedReply folds a stream into the interrupted reply it
// describes, every call closed honestly.
func projectInterruptedReply(o drepo.ReplyStream, cause enum.InterruptCause) (entity.Message, error) {
	folded, err := drepo.FoldReply(o.Pieces)
	if err != nil {
		return entity.Message{}, err
	}
	msg, err := entity.NewMessage(enum.RoleAssistant, folded.Content)
	if err != nil {
		return entity.Message{}, err
	}
	msg.SetID(o.Head.MessageID)
	msg.SetAuthor(o.Head.Author)
	msg.SetCreatedAt(o.Head.CreatedAt)
	msg.SetFinishReason(enum.FinishReasonInterrupted)
	msg.SetInterruptCause(cause)
	msg.SetParts(folded.Parts)
	for _, c := range folded.Calls {
		call, out := c.Call, c.Output
		if c.Result == nil {
			// Still open when the process died: terminal evidence, never
			// executable — the stamp is what keeps #301's tail continuable
			// and decision 8's no-rerun rule standing.
			call.SetFailed(true)
			if out != "" {
				out += "\n"
			}
			out += interruptedMarker(cause)
		} else {
			call.SetFailed(*c.Result)
		}
		call.SetStoredOutput(out, "")
		if err := msg.AddToolCall(call); err != nil {
			return entity.Message{}, err
		}
	}
	return msg, nil
}

func interruptedMarker(cause enum.InterruptCause) string {
	if cause == enum.InterruptCauseDied {
		return "interrupted — nusashell died before this tool finished"
	}
	return "interrupted"
}

// RecoverReplyStream turns the streams a room was left with into history: an
// open reply becomes an interrupted assistant message, and a call's recording
// becomes its failed output. It runs before anything reads the room's tail —
// at boot for rooms the process died under, and when a turn starts, for a room
// whose storage failed it earlier. Each write closes its stream, so a crash
// between two of them leaves only the rest for the next run.
func RecoverReplyStream(ctx context.Context, store drepo.Conversation, convID string, cause enum.InterruptCause) (bool, error) {
	open, err := store.OpenReplyStreams(ctx, convID)
	if err != nil {
		return false, err
	}
	for i, o := range open {
		if o.Head.ToolCallID != "" {
			_, err = recoverToolStream(ctx, store, convID, o, cause)
		} else {
			var msg entity.Message
			if msg, err = projectInterruptedReply(o, cause); err == nil {
				_, err = store.PersistStreamMessage(ctx, convID, msg)
			}
		}
		if err != nil {
			return i > 0, err
		}
	}
	return len(open) > 0, nil
}

// recoverStreams clears what an earlier turn could not save, before this one
// reads the room. A room that does not exist yet has nothing.
func (d Deps) recoverStreams(ctx context.Context, convID string) error {
	_, err := RecoverReplyStream(ctx, d.Convs, convID, enum.InterruptCauseTransient)
	if err != nil && apperror.As(err).StatusCode() == apperror.StatusNotFound {
		return nil
	}
	return err
}

// recoverToolStream stores a call's recorded output as its failed result.
func recoverToolStream(ctx context.Context, store drepo.Conversation, convID string, o drepo.ReplyStream, cause enum.InterruptCause) (entity.ToolCall, error) {
	conv, err := store.Load(ctx, convID)
	if err != nil {
		return entity.ToolCall{}, err
	}
	var out strings.Builder
	for _, p := range o.Pieces {
		out.WriteString(p.Output)
	}
	out.WriteString("\n" + interruptedMarker(cause))
	for _, m := range conv.Messages() {
		if m.ID() != o.Head.MessageID {
			continue
		}
		for _, call := range m.ToolCalls() {
			if call.ID() != o.Head.ToolCallID {
				continue
			}
			if !call.HasOutput() {
				call.SetFailed(true)
				call.SetStoredOutput(out.String(), call.OutputLatency())
			}
			return call, store.UpdateToolCallOutput(context.WithoutCancel(ctx), convID, call)
		}
	}
	return entity.ToolCall{}, errors.New("tool stream: message " + o.Head.MessageID + " has no call " + o.Head.ToolCallID)
}
