package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// replyStreamRecord is one stream.jsonl line under the typed contract:
// the first record carries the head plus the first piece; every later
// record carries exactly one piece. The piece fields stay flat so a call
// activity record is just {"callId":...,"output":...} — no wrapper.
type replyStreamRecord struct {
	Head   *replyStreamHeadRecord `json:"head,omitempty"`
	Part   *messagePartRecord     `json:"part,omitempty"`
	Call   *toolCallRecord        `json:"call,omitempty"`
	CallID string                 `json:"callId,omitempty"`
	Output string                 `json:"output,omitempty"`
	Result *bool                  `json:"result,omitempty"`
}

// replyStreamHeadRecord is the journal's opening identity: the provisional
// message id shared with the interrupted projection and the final
// assistant reply, plus who wrote it and when the stream began.
type replyStreamHeadRecord struct {
	MessageID  string       `json:"messageId"`
	Author     authorRecord `json:"author"`
	CreatedAt  time.Time    `json:"createdAt"`
	ToolCallID string       `json:"toolCallId,omitempty"`
}

// BeginReplyStream opens the room's reply journal: head and first piece
// land in the first record, exclusively — an existing journal is refused
// untouched, same rule the raw Begin keeps.
func (r *ConversationRepository) BeginReplyStream(ctx context.Context, convID string, head drepo.ReplyStreamHead, first drepo.ReplyStreamPiece) error {
	if err := validID(convID); err != nil {
		return err
	}
	headRec, err := encodeStreamHead(head)
	if err != nil {
		return err
	}
	pieceRec, err := encodeStreamPiece(first)
	if err != nil {
		return err
	}
	if head.ToolCallID != "" && !validToolStreamPiece(head.ToolCallID, first) {
		return errors.New("stream head: tool preview requires callId matching toolCallId with output and no result")
	}
	pieceRec.Head = headRec
	raw, err := json.Marshal(pieceRec)
	if err != nil {
		return err
	}
	return r.BeginStreamJournal(ctx, convID, raw)
}

// AppendReplyStream adds one piece to the room's journal — never
// recreates a missing one, and a piece that fails validation writes
// nothing.
func (r *ConversationRepository) AppendReplyStream(ctx context.Context, convID string, piece drepo.ReplyStreamPiece) error {
	if err := validID(convID); err != nil {
		return err
	}
	rec, err := encodeStreamPiece(piece)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return r.AppendStreamJournal(ctx, convID, raw)
}

// ReadReplyStream folds the journal back into its typed shape: the head
// and every piece in order. An absent or empty journal reads as an empty
// stream; a journal whose records are syntactically fine but violate the
// contract — a second head, a headless first record, an empty piece, a
// piece mixing payloads — is corruption, not something to skip.
func (r *ConversationRepository) ReadReplyStream(ctx context.Context, convID string) (drepo.ReplyStreamHead, []drepo.ReplyStreamPiece, error) {
	raw, err := r.ReadStreamJournal(ctx, convID)
	if err != nil {
		return drepo.ReplyStreamHead{}, nil, err
	}
	if len(raw) == 0 {
		return drepo.ReplyStreamHead{}, nil, nil
	}
	var head drepo.ReplyStreamHead
	pieces := make([]drepo.ReplyStreamPiece, 0, len(raw))
	for i, line := range raw {
		var rec replyStreamRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return drepo.ReplyStreamHead{}, nil, fmt.Errorf("stream journal %s: record %d: %w", convID, i+1, err)
		}
		hasPiece := rec.Part != nil || rec.Call != nil || rec.CallID != "" || rec.Output != "" || rec.Result != nil
		if i == 0 {
			if rec.Head == nil || !hasPiece {
				return drepo.ReplyStreamHead{}, nil, fmt.Errorf("stream journal %s: first record must carry the head and the first piece", convID)
			}
			h, err := decodeStreamHead(*rec.Head)
			if err != nil {
				return drepo.ReplyStreamHead{}, nil, fmt.Errorf("stream journal %s: %w", convID, err)
			}
			p, err := decodeStreamPiece(rec)
			if err != nil {
				return drepo.ReplyStreamHead{}, nil, fmt.Errorf("stream journal %s: %w", convID, err)
			}
			head, pieces = h, []drepo.ReplyStreamPiece{p}
			continue
		}
		if rec.Head != nil {
			return drepo.ReplyStreamHead{}, nil, fmt.Errorf("stream journal %s: record %d carries a second head", convID, i+1)
		}
		if !hasPiece {
			return drepo.ReplyStreamHead{}, nil, fmt.Errorf("stream journal %s: record %d carries no piece", convID, i+1)
		}
		p, err := decodeStreamPiece(rec)
		if err != nil {
			return drepo.ReplyStreamHead{}, nil, fmt.Errorf("stream journal %s: %w", convID, err)
		}
		pieces = append(pieces, p)
	}
	if head.ToolCallID != "" {
		for i, p := range pieces {
			if !validToolStreamPiece(head.ToolCallID, p) {
				return drepo.ReplyStreamHead{}, nil, fmt.Errorf("stream journal %s: tool preview piece %d is not output for call %s", convID, i+1, head.ToolCallID)
			}
		}
	}
	return head, pieces, nil
}

// PersistStreamMessage commits the journal's provisional reply as the
// canonical assistant message — the idempotent half of the #302 contract.
// The message id is the dedupe key: the line is appended only when no
// active message already carries it, so a retry after a crash between the
// history append and the metadata write repairs the counters instead of
// writing a second message. The journal itself is never touched here —
// clearing it is the caller's step after this commit lands, and recovery
// runs before edit/compact or new jobs so the lookup never needs sealed
// segments.
func (r *ConversationRepository) PersistStreamMessage(ctx context.Context, convID string, msg entity.Message) (inserted bool, err error) {
	if err := validID(convID); err != nil {
		return false, err
	}
	if msg.Role() != enum.RoleAssistant {
		return false, fmt.Errorf("stream message %s: role %q is not assistant", msg.ID(), msg.Role())
	}
	if err := validID(msg.ID()); err != nil {
		return false, fmt.Errorf("stream message id: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return false, err
	}
	defer unlock()
	meta, err := r.readMeta(convID)
	if err != nil {
		return false, err
	}
	dir := r.convDir(convID)
	lines, err := readLines(filepath.Join(dir, activeFile))
	if err != nil {
		return false, err
	}
	active := 0
	found, foundAssistant := false, false
	for _, l := range lines {
		var probe struct {
			Type string `json:"type"`
			Data *struct {
				ID   string `json:"id"`
				Role string `json:"role"`
			} `json:"data"`
		}
		if err := json.Unmarshal(l, &probe); err != nil {
			return false, fmt.Errorf("conversation %s: corrupt active line: %w", convID, err)
		}
		if probe.Type != lineMessage {
			continue
		}
		active++
		if probe.Data != nil && probe.Data.ID == msg.ID() {
			found = true
			role, ok := enum.ParseRole(probe.Data.Role)
			foundAssistant = ok && role == enum.RoleAssistant
		}
	}
	// Sealed messages are prior.MessageCount - prior.ActiveCount; a
	// negative derivation means the metadata itself is inconsistent, and
	// an active tail smaller than the metadata claims means history went
	// missing — neither may be written over silently.
	sealed := meta.MessageCount - meta.ActiveCount
	if sealed < 0 {
		return false, fmt.Errorf("conversation %s: metadata inconsistent: messageCount %d below activeCount %d", convID, meta.MessageCount, meta.ActiveCount)
	}
	if active < meta.ActiveCount {
		return false, fmt.Errorf("conversation %s: active history holds %d messages, metadata claims %d — refusing to hide missing history", convID, active, meta.ActiveCount)
	}
	if found {
		if !foundAssistant {
			return false, fmt.Errorf("conversation %s: message %s exists but is not an assistant reply", convID, msg.ID())
		}
	} else {
		line := lineRecord{Type: lineMessage, Data: messageEnvelope(msg)}
		if err := appendLine(filepath.Join(dir, activeFile), line); err != nil {
			return false, err
		}
		inserted = true
		active++
	}
	if meta.ActiveCount != active || meta.MessageCount != sealed+active {
		meta.ActiveCount = active
		meta.MessageCount = sealed + active
		if err := r.writeMeta(convID, meta); err != nil {
			return inserted, err
		}
	}
	// The directory sync propagates even on an idempotent retry: the
	// commit's durability claim does not depend on whether this call wrote
	// the line or found it already there.
	if err := syncJournalDir(dir); err != nil {
		return inserted, err
	}
	return inserted, nil
}

// encodeStreamHead validates the journal's opening identity: the message
// id must satisfy the same boundary rule room ids do, and the stream must
// say when it began.
func encodeStreamHead(h drepo.ReplyStreamHead) (*replyStreamHeadRecord, error) {
	if err := validID(h.MessageID); err != nil {
		return nil, fmt.Errorf("stream head messageId: %w", err)
	}
	if h.CreatedAt.IsZero() {
		return nil, errors.New("stream head: createdAt is required")
	}
	return &replyStreamHeadRecord{
		MessageID: h.MessageID,
		Author: authorRecord{
			AgentID:    h.Author.AgentID,
			ProviderID: h.Author.ProviderID,
			ModelID:    h.Author.ModelID,
		},
		CreatedAt:  h.CreatedAt,
		ToolCallID: h.ToolCallID,
	}, nil
}

func decodeStreamHead(rec replyStreamHeadRecord) (drepo.ReplyStreamHead, error) {
	h := drepo.ReplyStreamHead{
		MessageID: rec.MessageID,
		Author: valueobject.Author{
			AgentID:    rec.Author.AgentID,
			ProviderID: rec.Author.ProviderID,
			ModelID:    rec.Author.ModelID,
		},
		CreatedAt:  rec.CreatedAt,
		ToolCallID: rec.ToolCallID,
	}
	if err := validID(h.MessageID); err != nil {
		return drepo.ReplyStreamHead{}, fmt.Errorf("stream head messageId: %w", err)
	}
	if h.CreatedAt.IsZero() {
		return drepo.ReplyStreamHead{}, errors.New("stream head: createdAt is required")
	}
	return h, nil
}

// encodeStreamPiece validates one piece and renders it to its record
// fields. The piece contract is exclusive: a part, a call, or call
// activity — and call activity is output XOR result, never both, never
// neither.
func encodeStreamPiece(p drepo.ReplyStreamPiece) (replyStreamRecord, error) {
	if err := validStreamPiece(p); err != nil {
		return replyStreamRecord{}, err
	}
	rec := replyStreamRecord{CallID: p.CallID, Output: p.Output, Result: p.Result}
	if p.Part != nil {
		part := encodeMessagePart(*p.Part)
		rec.Part = &part
	}
	if p.Call != nil {
		call := encodeToolCall(*p.Call)
		rec.Call = &call
	}
	return rec, nil
}

func decodeStreamPiece(rec replyStreamRecord) (drepo.ReplyStreamPiece, error) {
	p := drepo.ReplyStreamPiece{CallID: rec.CallID, Output: rec.Output, Result: rec.Result}
	if rec.Part != nil {
		part, err := decodeMessagePart(*rec.Part)
		if err != nil {
			return drepo.ReplyStreamPiece{}, err
		}
		p.Part = &part
	}
	if rec.Call != nil {
		call, err := decodeToolCall(*rec.Call)
		if err != nil {
			return drepo.ReplyStreamPiece{}, err
		}
		p.Call = &call
	}
	if err := validStreamPiece(p); err != nil {
		return drepo.ReplyStreamPiece{}, err
	}
	return p, nil
}

// validStreamPiece is the piece contract both directions enforce: exactly
// one of a part, a call, or call activity addressed by CallID — and call
// activity carries output XOR result. Output without a call id, a result
// without one, both together, or a bare call id are all refused: a record
// the writer accepted must always decode to something meaningful.
func validStreamPiece(p drepo.ReplyStreamPiece) error {
	part, call, id := p.Part != nil, p.Call != nil, p.CallID != ""
	switch {
	case part && !call && !id && p.Output == "" && p.Result == nil:
		return nil
	case call && !part && !id && p.Output == "" && p.Result == nil:
		return nil
	case id && !part && !call && (p.Output != "") != (p.Result != nil):
		return nil
	}
	return errors.New("stream piece: exactly one of part, call, or callId with output/result is required")
}

// validToolStreamPiece is the tool-preview piece contract: output chunks
// addressed to the head's call, never a verdict — the call's terminal
// result is the canonical patch, not journal evidence.
func validToolStreamPiece(callID string, p drepo.ReplyStreamPiece) bool {
	return p.CallID == callID && p.Output != "" && p.Result == nil && p.Part == nil && p.Call == nil
}
