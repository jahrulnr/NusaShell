package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// completionsFile parks a room's unread asynchronous finishes beside its record.
// A turn saves the whole conversation when it ends, so a finish reported while a
// turn runs has no owner in the record; and a finish reported between an exit and
// the turn that would read it must outlive the process, or the agent never learns
// that the work it started is done. The file has neither problem.
const completionsFile = "completions.json"

// completionBook is the file's shape: the records still waiting, and the keys
// ever recorded — one exit is one record, even across a restart.
type completionBook struct {
	Seen    []completionKey          `json:"seen,omitempty"`
	Pending []valueobject.Completion `json:"pending,omitempty"`
}

// completionKey is one value identity in its stored form: a JSON list of
// "source\x00id" strings would hide the NUL, one object per key does not.
type completionKey struct {
	Source     string `json:"source"`
	ID         string `json:"id"`
	Occurrence string `json:"occurrence,omitempty"`
}

// key rebuilds the value identity the same way Completion.Key does, so a
// stored record without an occurrence keeps matching the released form.
func (k completionKey) key() string {
	if k.Occurrence == "" {
		return k.Source + "\x00" + k.ID
	}
	return k.Source + "\x00" + k.ID + "\x00" + k.Occurrence
}

// SaveCompletions appends the finishes not yet known to the room's book, in
// arrival order, and answers whether anything was new.
func (r *ConversationRepository) SaveCompletions(ctx context.Context, convID string, list []valueobject.Completion) (bool, error) {
	if err := validID(convID); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return false, err
	}
	defer unlock()

	dir := r.convDir(convID)
	if _, err := os.Stat(filepath.Join(dir, metaFile)); errors.Is(err, os.ErrNotExist) {
		return false, apperror.NewNotFoundError("conversation "+convID, err)
	} else if err != nil {
		return false, err
	}
	book, _, err := readCompletions(dir)
	if err != nil {
		return false, err
	}
	known := make(map[string]bool, len(book.Seen))
	for _, k := range book.Seen {
		known[k.key()] = true
	}
	added := false
	for _, c := range list {
		if c.Source == "" || c.ID == "" {
			continue
		}
		key := c.Key()
		if known[key] {
			continue
		}
		known[key] = true
		book.Seen = append(book.Seen, completionKey{Source: c.Source, ID: c.ID, Occurrence: c.Occurrence})
		if c.At.IsZero() {
			c.At = time.Now().UTC()
		}
		book.Pending = append(book.Pending, c)
		added = true
	}
	if !added {
		return false, nil
	}
	raw, err := json.Marshal(book)
	if err != nil {
		return false, err
	}
	if err := writeFileAtomic(filepath.Join(dir, completionsFile), raw, 0o600); err != nil {
		return false, err
	}
	return true, nil
}

// PendingCompletions reads the room's unread finishes, oldest first. A
// finish whose reminder line already reached active.jsonl is delivered even
// when its acknowledgement never landed — the receipts the lines carry are
// reconciled into the book first, so a crashed ack cannot make the next
// read report the same occurrence again.
func (r *ConversationRepository) PendingCompletions(ctx context.Context, convID string) ([]valueobject.Completion, error) {
	if err := validID(convID); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return nil, err
	}
	defer unlock()
	dir := r.convDir(convID)
	if _, err := os.Stat(filepath.Join(dir, metaFile)); errors.Is(err, os.ErrNotExist) {
		return nil, apperror.NewNotFoundError("conversation "+convID, err)
	} else if err != nil {
		return nil, err
	}
	book, ok, err := readCompletions(dir)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	if err := r.reconcileReceipts(dir, &book); err != nil {
		return nil, err
	}
	return book.Pending, nil
}

// reconcileReceipts folds the active tail's completion receipts into book:
// a reminder line committed to history is the delivery, so its occurrence
// keys leave pending and join seen, and the book is rewritten atomically
// when anything moved. A book with nothing pending skips the history scan
// entirely. Callers hold r.mu and the store lock; a failed reconcile must
// surface rather than answer from the stale book.
func (r *ConversationRepository) reconcileReceipts(dir string, book *completionBook) error {
	if len(book.Pending) == 0 {
		return nil
	}
	receipts, err := activeCompletionReceipts(filepath.Join(dir, activeFile))
	if err != nil {
		return err
	}
	if len(receipts) == 0 {
		return nil
	}
	seen := len(book.Seen)
	known := make(map[string]bool, seen+len(receipts))
	for _, k := range book.Seen {
		known[k.key()] = true
	}
	delivered := make(map[string]bool, len(receipts))
	for _, rc := range receipts {
		key := rc.Key()
		delivered[key] = true
		if !known[key] {
			known[key] = true
			book.Seen = append(book.Seen, completionKey{Source: rc.Source, ID: rc.ID, Occurrence: rc.Occurrence})
		}
	}
	kept := book.Pending[:0]
	for _, c := range book.Pending {
		if !delivered[c.Key()] {
			kept = append(kept, c)
		}
	}
	if len(kept) == len(book.Pending) && len(book.Seen) == seen {
		return nil
	}
	book.Pending = kept
	raw, err := json.Marshal(book)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, completionsFile), raw, 0o600)
}

// activeCompletionReceipts collects the distinct completion occurrences the
// active tail's message lines committed, in first-seen order. Only the
// active file is scanned: sealed segments were reconciled before their
// lines moved, so ordinary recovery never reads the archive.
func activeCompletionReceipts(path string) ([]valueobject.CompletionReceipt, error) {
	lines, err := readLines(path)
	if err != nil {
		return nil, err
	}
	var out []valueobject.CompletionReceipt
	seen := make(map[string]bool)
	for _, l := range lines {
		var lr lineRecord
		if err := json.Unmarshal(l, &lr); err != nil {
			return nil, fmt.Errorf("corrupt line: %w", err)
		}
		if lr.Type != lineMessage || lr.Data == nil {
			continue
		}
		for _, rc := range lr.Data.CompletionReceipts {
			if rc.Source == "" || rc.ID == "" {
				continue
			}
			if key := rc.Key(); !seen[key] {
				seen[key] = true
				out = append(out, rc)
			}
		}
	}
	return out, nil
}

// AcknowledgeCompletions records read keys even if a publisher has yet to
// write them and drops any matching pending records in the same transaction.
func (r *ConversationRepository) AcknowledgeCompletions(ctx context.Context, convID string, list []valueobject.Completion) error {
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

	dir := r.convDir(convID)
	if _, err := os.Stat(filepath.Join(dir, metaFile)); errors.Is(err, os.ErrNotExist) {
		return apperror.NewNotFoundError("conversation "+convID, err)
	} else if err != nil {
		return err
	}
	book, _, err := readCompletions(dir)
	if err != nil {
		return err
	}
	seen := len(book.Seen)
	known := make(map[string]bool, seen)
	for _, k := range book.Seen {
		known[k.key()] = true
	}
	drop := make(map[string]bool, len(list))
	for _, c := range list {
		if c.Source == "" || c.ID == "" {
			continue
		}
		key := c.Key()
		drop[key] = true
		if !known[key] {
			known[key] = true
			book.Seen = append(book.Seen, completionKey{Source: c.Source, ID: c.ID, Occurrence: c.Occurrence})
		}
	}
	kept := book.Pending[:0]
	for _, c := range book.Pending {
		if !drop[c.Key()] {
			kept = append(kept, c)
		}
	}
	if len(kept) == len(book.Pending) && len(book.Seen) == seen {
		return nil
	}
	book.Pending = kept
	// The keys stay: one exit is one record, ever, so a producer replaying an
	// exit the room already read must not park it again. The file goes with the
	// room, not with the last record it rendered.
	raw, err := json.Marshal(book)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, completionsFile), raw, 0o600)
}

// DropCompletions removes the book with the room. It is idempotent: a room that
// never reported a finish has no file to remove.
func (r *ConversationRepository) DropCompletions(ctx context.Context, convID string) error {
	if err := validID(convID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := os.Remove(filepath.Join(r.convDir(convID), completionsFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// readCompletions decodes one room directory's book. A missing file is not an
// error; a corrupt one is — a finish nobody can read must be said out loud,
// never silently dropped.
func readCompletions(dir string) (completionBook, bool, error) {
	raw, err := os.ReadFile(filepath.Join(dir, completionsFile))
	if errors.Is(err, os.ErrNotExist) {
		return completionBook{}, false, nil
	}
	if err != nil {
		return completionBook{}, false, err
	}
	var book completionBook
	if err := json.Unmarshal(raw, &book); err != nil {
		return completionBook{}, false, fmt.Errorf("pending completions corrupt: %w", err)
	}
	return book, true, nil
}
