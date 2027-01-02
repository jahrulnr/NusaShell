package repoconversation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A background finish is one line in the room's own history (ADR-0031). It is
// read when a message carries its receipt, or when a completion_read line names
// it, and waits until then. Nothing keeps a second list: what waits and what is
// known are both answers the lines give.

// SaveCompletions appends the finishes the room has not heard of, in arrival
// order, and answers whether anything was new.
func (r *ConversationRepository) SaveCompletions(ctx context.Context, convID string, list []valueobject.Completion) (bool, error) {
	added := false
	err := r.withTail(ctx, convID, func(t *roomTail) error {
		var lines []any
		batch := map[string]bool{}
		for _, c := range list {
			if c.Source == "" || c.ID == "" || batch[c.Key()] {
				continue
			}
			known, err := r.knows(convID, t, c.Key())
			if err != nil {
				return err
			}
			if known {
				continue
			}
			batch[c.Key()] = true
			if c.At.IsZero() {
				c.At = time.Now().UTC()
			}
			lines = append(lines, lineRecord{Type: lineCompletion, Completion: &c})
		}
		if len(lines) == 0 {
			return nil
		}
		if err := appendLines(filepath.Join(r.convDir(convID), activeFile), lines); err != nil {
			return err
		}
		added = true
		return nil
	})
	return added, err
}

// PendingCompletions reads the room's unread finishes, oldest first.
func (r *ConversationRepository) PendingCompletions(ctx context.Context, convID string) ([]valueobject.Completion, error) {
	var pending []valueobject.Completion
	err := r.withTail(ctx, convID, func(t *roomTail) error {
		pending = t.pending()
		return nil
	})
	return pending, err
}

// AcknowledgeCompletions records the finishes a turn read, also ones whose
// publisher has yet to write them. A finish whose receipt a message already
// carries needs no line of its own.
func (r *ConversationRepository) AcknowledgeCompletions(ctx context.Context, convID string, list []valueobject.Completion) error {
	return r.withTail(ctx, convID, func(t *roomTail) error {
		var receipts []valueobject.CompletionReceipt
		batch := map[string]bool{}
		for _, c := range list {
			if c.Source == "" || c.ID == "" || t.read[c.Key()] || batch[c.Key()] {
				continue
			}
			batch[c.Key()] = true
			receipts = append(receipts, valueobject.CompletionReceipt{Source: c.Source, ID: c.ID, Occurrence: c.Occurrence})
		}
		if len(receipts) == 0 {
			return nil
		}
		return appendLine(filepath.Join(r.convDir(convID), activeFile), lineRecord{Type: lineCompletionRead, Receipts: receipts})
	})
}

// withTail runs fn on an existing room's tail under the store lock.
func (r *ConversationRepository) withTail(ctx context.Context, convID string, fn func(*roomTail) error) error {
	if err := validID(convID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := os.Stat(filepath.Join(r.convDir(convID), metaFile)); errors.Is(err, os.ErrNotExist) {
		return apperror.NewNotFoundError("conversation "+convID, err)
	} else if err != nil {
		return err
	}
	t, err := r.tail(convID)
	if err != nil {
		return err
	}
	return fn(t)
}
