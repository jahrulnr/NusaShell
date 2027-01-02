package repoconversation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
)

// Compact seals the first dropBefore messages, with every line that belongs to
// them, verbatim into the next numbered segment, then rewrites active.jsonl as
// [summary] + what is left. retained carries the caller-sanitized optionalContent
// for the surviving tail; every other field stays exactly as stored, so
// tool outputs and patches are never re-derived from the domain copy.
// Patches without a surviving call are ignored on read.
func (r *ConversationRepository) Compact(ctx context.Context, convID string, summary entity.Message, dropBefore int, retained []entity.Message) error {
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

	meta, err := r.readMeta(convID)
	if err != nil {
		return err
	}
	dir := r.convDir(convID)
	active := filepath.Join(dir, activeFile)
	lines, err := readLines(active)
	if err != nil {
		return err
	}

	// Every line moves with the message it belongs to: a patch left behind
	// would bind to a later message that reused the call id, and a reply
	// without its stream lines has lost its text.
	bound, count, err := bindLines(lines)
	if err != nil {
		return err
	}
	var msgLines [][]byte
	for _, b := range bound {
		if b.rec.Type == lineMessage {
			msgLines = append(msgLines, b.raw)
		}
	}
	if dropBefore <= 0 || dropBefore > count {
		// Nothing to fold, or a boundary beyond the stream — an empty or
		// oversized segment would corrupt the archive layout.
		return fmt.Errorf("compact %s: invalid dropBefore %d over %d message lines", convID, dropBefore, len(msgLines))
	}
	if len(retained) != len(msgLines)-dropBefore {
		return fmt.Errorf("compact %s: retained tail has %d messages, active has %d after dropBefore %d",
			convID, len(retained), len(msgLines)-dropBefore, dropBefore)
	}
	tailLines, err := rewriteRetainedLines(msgLines[dropBefore:], retained)
	if err != nil {
		return fmt.Errorf("compact %s: %w", convID, err)
	}

	// Seal the dropped prefix verbatim — messages, the patches bound to them,
	// their stream lines, and the background finishes already read — into the
	// next numbered segment. An unread finish stays in the live history: that
	// is the only file asked what still waits.
	sealed := filepath.Join(dir, fmt.Sprintf("%d.jsonl", meta.SealedSegments))
	unread := unreadFinishes(bound)
	var buf bytes.Buffer
	var kept [][]byte
	for _, b := range bound {
		seal := b.owner >= 0 && b.owner < dropBefore
		switch b.rec.Type {
		case lineCompletion:
			seal = b.rec.Completion == nil || !unread[b.rec.Completion.Key()]
		case lineCompletionRead:
			seal = true
		}
		switch {
		case seal:
			buf.Write(b.raw)
			buf.WriteByte('\n')
		case b.rec.Type == lineMessage:
			kept = append(kept, tailLines[b.owner-dropBefore])
		default:
			kept = append(kept, b.raw)
		}
	}
	if err := writeFileAtomic(sealed, buf.Bytes(), 0o600); err != nil {
		return err
	}
	// The sealed file is committed only once meta counts it. A crash before
	// that leaves an orphan that normal reads reject until offline repair.

	// Rewrite active: the summary, then every line that was not sealed in the
	// order it had. Patches of a call in another segment stay live; the reader
	// matches them across every segment.
	r.forgetTail(convID)
	buf.Reset()
	sum, err := json.Marshal(lineRecord{Type: lineMessage, Data: messageEnvelope(summary)})
	if err != nil {
		return err
	}
	buf.Write(sum)
	buf.WriteByte('\n')
	buf.Write(joinLines(kept))
	if err := writeFileAtomic(active, buf.Bytes(), 0o600); err != nil {
		// Active never changed — it still holds the prefix, so the
		// sealed copy is a pure duplicate: safe to remove.
		_ = os.Remove(sealed)
		return err
	}

	meta.SealedSegments++
	meta.MessageCount++
	meta.ActiveCount = meta.ActiveCount - dropBefore + 1
	if err := r.writeMeta(convID, meta); err != nil {
		// Do NOT remove the sealed file here — the active rewrite
		// already dropped the prefix, so the uncounted segment is now
		// its only copy. Readers reject the mismatched archive until repair
		// commits the segment and recalculates the counters.
		return err
	}
	return nil
}

// rewriteRetainedLines overlays the caller-sanitized optionalContent onto
// the stored tail. Validation happens before any file write; unchanged
// lines pass through byte-exact so timestamp and unknown-field formatting
// survive.
func rewriteRetainedLines(lines [][]byte, retained []entity.Message) ([][]byte, error) {
	out := make([][]byte, 0, len(lines))
	for i, line := range lines {
		var lr lineRecord
		if err := json.Unmarshal(line, &lr); err != nil {
			return nil, fmt.Errorf("corrupt retained line: %w", err)
		}
		if lr.Type != lineMessage {
			return nil, fmt.Errorf("retained line %d is %q, not a message", i, lr.Type)
		}
		if lr.Data == nil {
			return nil, fmt.Errorf("retained line %d has no message envelope", i)
		}
		if lr.Data.ID != retained[i].ID() {
			return nil, fmt.Errorf("retained tail mismatch at %d: stored %q, supplied %q",
				i, lr.Data.ID, retained[i].ID())
		}
		if maps.Equal(lr.Data.OptionalContent, retained[i].OptionalContent()) {
			out = append(out, line)
			continue
		}
		lr.Data.OptionalContent = retained[i].OptionalContent()
		rewritten, err := json.Marshal(lr)
		if err != nil {
			return nil, fmt.Errorf("rewrite retained line %d: %w", i, err)
		}
		out = append(out, rewritten)
	}
	return out, nil
}
