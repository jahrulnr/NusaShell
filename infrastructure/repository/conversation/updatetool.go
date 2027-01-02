package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// UpdateToolCallOutput appends a patch record to the line stream — the
// raw output, fixed latency, and any media references land verbatim and resolve by
// callID at read time.
func (r *ConversationRepository) UpdateToolCallOutput(ctx context.Context, convID string, call entity.ToolCall) error {
	if err := validID(convID); err != nil {
		return err
	}
	if !call.HasOutput() {
		return errors.New("cannot persist a pending tool output")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	if _, err := r.readMeta(convID); err != nil {
		return err
	}
	// Append-only patch — no read-modify-write, so parallel tool results
	// racing to persist stay safe. What the call's preview lines already hold
	// is not written again.
	preview, err := r.openPreview(convID, call.ID())
	if err != nil {
		return err
	}
	line := lineRecord{Type: lineToolOutput, CallID: call.ID(), Output: call.Output(), OutputLatency: call.OutputLatency(), SpillRef: call.SpillRef(), Failed: call.Failed()}
	if n := commonText(preview, line.Output); n >= minStreamed {
		line.PreviewBytes, line.Output = n, line.Output[n:]
	}
	for _, a := range call.OutputAttachments() {
		line.Attachments = append(line.Attachments, attachmentRecord{
			URI:       a.URI(),
			MediaType: a.MediaType(),
			Name:      a.Name(),
			SHA256:    a.SHA256(),
		})
	}
	return appendLine(filepath.Join(r.convDir(convID), activeFile), line)
}

// openPreview returns the live output recorded for a call that has no result
// yet, "" when there is none.
func (r *ConversationRepository) openPreview(convID, callID string) (string, error) {
	t, err := r.tail(convID)
	if err != nil {
		return "", err
	}
	owner, open := "", false
	for key := range t.openTools {
		if messageID, id, _ := cutPreviewKey(key); id == callID {
			owner, open = messageID, true
		}
	}
	if !open {
		return "", nil
	}
	lines, err := readLines(filepath.Join(r.convDir(convID), activeFile))
	if err != nil {
		return "", err
	}
	bound, _, err := bindLines(lines)
	if err != nil {
		return "", err
	}
	// The patch binds to the latest message with this call, so only that
	// message's preview may stand for the output.
	latest := ""
	var b strings.Builder
	for _, l := range bound {
		switch l.rec.Type {
		case lineMessage:
			if l.rec.Data != nil && slices.ContainsFunc(l.rec.Data.ToolCalls, func(c toolCallRecord) bool { return c.ID == callID }) {
				latest = l.rec.Data.ID
			}
		case lineToolStream:
			if l.rec.MessageID == owner && l.rec.CallID == callID {
				b.WriteString(l.rec.Output)
			}
		case lineToolOutput:
			if l.rec.CallID == callID {
				b.Reset()
			}
		}
	}
	if latest != owner {
		return "", nil
	}
	return b.String(), nil
}

// RecordDelivery appends a delivery patch for msgID: files that went to a
// chat with the reply, and a receipt. Like tool outputs it never rewrites
// stored lines; the reader folds patches onto their message.
func (r *ConversationRepository) RecordDelivery(ctx context.Context, convID, msgID string, files []valueobject.Attachment, receipt valueobject.Receipt) error {
	if err := validID(convID); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := r.readMeta(convID); err != nil {
		return err
	}
	line := lineRecord{Type: lineDelivery, MessageID: msgID, Receipt: string(receipt), Attachments: encodeAttachments(files)}
	return appendLine(filepath.Join(r.convDir(convID), activeFile), line)
}

// RecordDeliveryFailure patches the stored reply record with a chat that
// refused it. A refusal is part of the message's own shape — the room draws
// it from the same record that carries sentFiles and receipt — so the
// message line is decoded, amended through the entity, and re-encoded in
// place rather than appended as a patch. The stream rewrites through
// writeFileAtomic: a crash leaves the old file or the new one, never a torn
// line, and every other line — patches included — keeps its position, so
// their positional binding is untouched. A message that is gone from the
// live tail (edited away, or sealed into an archive) reports not found.
func (r *ConversationRepository) RecordDeliveryFailure(ctx context.Context, convID, msgID string, failure valueobject.DeliveryFailure) error {
	if err := validID(convID); err != nil {
		return err
	}
	// The reader refuses a failure with no channel or reason as corrupt —
	// never write a record the history cannot load back.
	if failure.Channel == "" || failure.Reason == "" {
		return errors.New("delivery failure needs a channel and a reason")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := r.readMeta(convID); err != nil {
		return err
	}
	active := filepath.Join(r.convDir(convID), activeFile)
	lines, err := readLines(active)
	if err != nil {
		return err
	}
	for i, l := range lines {
		var lr lineRecord
		if err := json.Unmarshal(l, &lr); err != nil {
			return fmt.Errorf("corrupt line: %w", err)
		}
		if lr.Type != lineMessage || lr.Data == nil || lr.Data.ID != msgID {
			continue
		}
		m, err := decodeMessage(*lr.Data)
		if err != nil {
			return err
		}
		// Only the failures change: the rest of the line may leave its text to
		// the reply_stream lines before it.
		m.RecordDeliveryFailure(failure)
		lr.Data.DeliveryFailures = messageEnvelope(m).DeliveryFailures
		patched, err := json.Marshal(lr)
		if err != nil {
			return err
		}
		lines[i] = patched
		r.forgetTail(convID)
		return writeFileAtomic(active, joinLines(lines), 0o600)
	}
	return apperror.NewNotFoundError("message "+msgID, fmt.Errorf("no message %s in %s", msgID, convID))
}
