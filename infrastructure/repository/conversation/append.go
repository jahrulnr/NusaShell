package repoconversation

import (
	"context"
	"fmt"
	"path/filepath"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// AppendMessage appends one message line to active.jsonl without rewriting
// history and bumps the meta counters Info serves. The bool is
// true once the line itself has been appended and synced, even when writing
// the later metadata projection fails.
func (r *ConversationRepository) AppendMessage(ctx context.Context, convID string, msg entity.Message) (bool, error) {
	if err := validID(convID); err != nil {
		return false, err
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
	role := meta.marks().Role()
	if meta.SideDetachedAt != nil {
		return false, apperror.New(410, "conversation detached", fmt.Errorf("%s room %s detached", role, convID))
	}
	activatePrepared := false
	if meta.SidePrepared {
		handoff := msg.Handoff()
		if handoff.Kind != enum.HandoffFirst || handoff.ID != meta.marks().Parent() {
			return false, apperror.New(409, role.String()+" waits for its first handoff", fmt.Errorf("prepared %s room %s cannot accept a message before its first handoff", role, convID))
		}
		activatePrepared = true
	}
	line := lineRecord{Type: lineMessage, Data: messageEnvelope(msg)}
	if err := appendLine(filepath.Join(r.convDir(convID), activeFile), line); err != nil {
		return false, err
	}
	meta.MessageCount++
	meta.ActiveCount++
	if activatePrepared {
		meta.SidePrepared = false
	}
	if err := r.writeMeta(convID, meta); err != nil {
		return true, err
	}
	return true, nil
}
