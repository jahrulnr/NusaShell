package repoconversation

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

// AppendMessagePart appends a message_part patch to the line stream — one
// part for a message that already landed, without rewriting its envelope.
// Like the tool-output and delivery patches it is an independent
// append-only record the reader folds onto its target by message id, so
// concurrent appends stay safe; a target sealed into an earlier segment
// still resolves because reads concatenate the archive, while one edited
// away by RewriteFrom or not yet appended leaves the patch inert rather
// than corrupting history. It moves no message counter — the patch is
// not a message.
func (r *ConversationRepository) AppendMessagePart(ctx context.Context, convID, msgID string, part entity.MessagePart) error {
	if err := validID(convID); err != nil {
		return err
	}
	if err := validID(msgID); err != nil {
		return err
	}
	if part.Kind == "" {
		return errors.New("message part kind is required")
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
	rec := encodeMessagePart(part)
	line := lineRecord{Type: lineMessagePart, MessageID: msgID, Part: &rec}
	return appendLine(filepath.Join(r.convDir(convID), activeFile), line)
}
