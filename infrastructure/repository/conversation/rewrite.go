package repoconversation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// RewriteFrom performs segment surgery in the same class as Compact —
// the stream is rewritten atomically rather than patched with a replay
// record. Two shapes:
//
//   - target in active.jsonl: the file is truncated right after the
//     edited line, whose content field is patched in place.
//   - target in sealed segment N: segments 0..N-1 and N's surviving prefix
//     are merged into the new active.jsonl (the model regains the full
//     pre-edit era verbatim — compaction summaries covering later eras
//     would lie, so they are dropped with the old tail), every numbered
//     segment is parked then removed, and the count resets so the next
//     Compact starts at 0.jsonl again.
//
// The history folder written for agents goes before either: it still holds
// the text this edit replaces and the messages it drops.
//
// Late tool-output patches can never resurrect a dropped suffix: they are
// appended records, and the calls they targeted are simply gone. The stream
// lines of a dropped reply go with it — without its message they would read as
// a reply a crash cut — and a background finish whose receipt goes stays read.
func (r *ConversationRepository) RewriteFrom(ctx context.Context, convID, msgID string, in valueobject.UserInput) error {
	if err := validID(convID); err != nil {
		return err
	}
	if err := valueobject.ValidID(msgID); err != nil {
		return apperror.New(400, "invalid id", fmt.Errorf("id %q: %w", msgID, err))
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
	dir := r.convDir(convID)
	active := filepath.Join(dir, activeFile)
	activeLines, err := readLines(active)
	if err != nil {
		return err
	}

	// The common case: the target still lives in the tail.
	if cut, found, err := rewriteCut(activeLines, msgID, in); err != nil {
		return err
	} else if found {
		if cut, err = stillRead(cut, activeLines); err != nil {
			return err
		}
		dropHistory(dir)
		r.forgetTail(convID)
		if err := writeFileAtomic(active, joinLines(cut), 0o600); err != nil {
			return err
		}
		return r.recountMeta(convID)
	}

	// Sealed segments — repromote the era holding the target. The archive
	// just validated at readMeta, so rewrite leftovers here are debris —
	// a payload whose edit never committed, or post-commit cleanup a crash
	// cut short. Sweep them first, the payload's staged temp siblings
	// included: a stale payload must never be published.
	_ = os.Remove(filepath.Join(dir, rewritePayload))
	for _, pattern := range []string{rewritePayload + ".tmp*", "*.jsonl" + rewriteParkSuffix} {
		if stale, err := filepath.Glob(filepath.Join(dir, pattern)); err == nil {
			for _, p := range stale {
				_ = os.Remove(p)
			}
		}
	}
	segs, err := sealedSegments(dir)
	if err != nil {
		return err
	}
	for i, seg := range segs {
		segLines, err := readLines(seg)
		if err != nil {
			return err
		}
		cut, found, err := rewriteCut(segLines, msgID, in)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		var merged [][]byte
		dropped := append([][]byte(nil), segLines...)
		for _, later := range segs[i+1:] {
			lines, err := readLines(later)
			if err != nil {
				return err
			}
			dropped = append(dropped, lines...)
		}
		dropped = append(dropped, activeLines...)
		for _, prev := range segs[:i] { // earlier eras come back verbatim
			lines, err := readLines(prev)
			if err != nil {
				return err
			}
			merged = append(merged, lines...)
		}
		merged = append(merged, cut...)
		tail, err := keepLines(activeLines, 0)
		if err != nil {
			return err
		}
		if merged, err = stillRead(append(merged, tail...), dropped); err != nil {
			return err
		}

		// The merged stream and the retired eras live in different files,
		// so no single rename can commit this edit. The protocol: stage
		// the merged bytes durable under a non-archive name, park every
		// numbered segment under a parked name — renamed, never deleted —
		// then publish the same bytes over active.jsonl; that one rename
		// is the commit point. The invariants this buys:
		//
		//   - payload present + an edit-shaped archive mismatch = an
		//     interrupted edit, finished by `conversation repair <id>
		//     --finish-rewrite`. Edit-shaped is exact: the edit removes
		//     numbered files only and parks them in ascending order
		//     without a gap, so the archive shows fewer segments than
		//     committed, a parked set that is the contiguous prefix
		//     0.jsonl.rewrite-old … j.jsonl.rewrite-old, and every
		//     surviving numbered segment an index above that prefix — or
		//     the payload already equal to the live tail (the publish
		//     landed, so republishing is a no-op whatever the leftovers);
		//   - payload present + consistent archive = post-commit debris,
		//     invisible to readers, swept by the next sealed edit, and
		//     never republished;
		//   - the payload is removed only once the archive validates, so
		//     "inconsistent and no payload" is a state this code never
		//     produces. A debris payload beside a foreign mismatch (a
		//     Compact orphan, manual damage, a gapped parked set) is not
		//     this window and is never republished either.
		dropHistory(dir)
		r.forgetTail(convID)
		stream := joinLines(merged)
		payload := filepath.Join(dir, rewritePayload)
		if err := writeFileAtomic(payload, stream, 0o600); err != nil {
			return err // nothing canonical moved yet
		}
		parked := make([]string, 0, len(segs))
		rollback := func() {
			restored := true
			for _, p := range parked {
				if err := os.Rename(p+rewriteParkSuffix, p); err != nil {
					restored = false
				}
			}
			// Drop the payload only when the archive was fully restored —
			// while any segment stays parked the payload is the only
			// roll-forward source for the era it holds.
			if restored {
				_ = os.Remove(payload)
			}
		}
		var parkErr error
		for _, seg := range segs {
			if parkErr = os.Rename(seg, seg+rewriteParkSuffix); parkErr != nil {
				break
			}
			parked = append(parked, seg)
		}
		if parkErr == nil {
			// The parked names must be durable before the publish: after
			// it they are the only copies of their eras until the payload
			// wins.
			parkErr = syncRoomDir(dir)
		}
		if parkErr != nil {
			rollback()
			return parkErr
		}
		// Publish — the commit point. Before this rename the canonical
		// stream is intact and the payload is debris; after it the merged
		// history is the truth and the parked files are.
		if err := writeFileAtomic(active, stream, 0o600); err != nil {
			rollback()
			return err
		}
		if err := r.recountMeta(convID); err != nil {
			return err
		}
		// Cleanup is best effort, payload first: once it is gone, leftover
		// parked files still read as a consistent archive (they are not
		// `*.jsonl`) and are swept by the next sealed edit.
		_ = os.Remove(payload)
		for _, p := range parked {
			_ = os.Remove(p + rewriteParkSuffix)
		}
		return nil
	}
	return apperror.NewNotFoundError("message "+msgID, fmt.Errorf("no message %s in %s", msgID, convID))
}

// rewriteCut finds msgID among message lines and returns the stream cut
// right after it, with the target's text, references, and attachments
// patched in place — annotations and provenance stay as stored. keepLines
// decides what stays of the rest. found=false means the id isn't in this
// stream at all.
func rewriteCut(lines [][]byte, msgID string, in valueobject.UserInput) (cut [][]byte, found bool, err error) {
	for i, l := range lines {
		var lr lineRecord
		if err := json.Unmarshal(l, &lr); err != nil {
			return nil, false, fmt.Errorf("corrupt line: %w", err)
		}
		if lr.Type != lineMessage || lr.Data == nil || lr.Data.ID != msgID {
			continue
		}
		if !entity.EditableMessage(enum.Role(lr.Data.Role), enum.LLMUserType(lr.Data.UserType), lr.Data.Chat != nil && lr.Data.Chat.Channel != "") {
			return nil, false, apperror.New(400, "only user messages are editable",
				fmt.Errorf("message %s has role %s userType %s", msgID, lr.Data.Role, lr.Data.UserType))
		}
		lr.Data.Content = in.Text
		lr.Data.References = encodeReferences(in.References)
		lr.Data.Attachments = encodeAttachments(in.Attachments)
		patched, err := json.Marshal(lr)
		if err != nil {
			return nil, false, err
		}
		kept := append(append([][]byte(nil), lines[:i]...), patched)
		messages := 0
		for _, l := range kept {
			var probe struct{ Type string }
			if json.Unmarshal(l, &probe) == nil && probe.Type == lineMessage {
				messages++
			}
		}
		cut, err = keepLines(append(kept, lines[i+1:]...), messages)
		if err != nil {
			return nil, false, err
		}
		return cut, true, nil
	}
	return nil, false, nil
}

// keepLines drops every message from index messages on with the lines that
// belong to it; left behind, an output could bind to an earlier message that
// used the same call id. A stream without its message goes too. What belongs to
// no message here stays: a late output of an archived call, and a background
// finish, which is the room's.
func keepLines(lines [][]byte, messages int) ([][]byte, error) {
	bound, _, err := bindLines(lines)
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for _, b := range bound {
		stream := b.rec.Type == lineReplyStream || b.rec.Type == lineToolStream
		if b.owner >= messages || b.owner < 0 && stream {
			continue
		}
		out = append(out, b.raw)
	}
	return out, nil
}

// stillRead keeps the finishes read that before says the room has heard of and
// kept no longer does: their receipts went with the messages that carried them.
func stillRead(kept, before [][]byte) ([][]byte, error) {
	was, _, err := bindLines(before)
	if err != nil {
		return nil, err
	}
	is, _, err := bindLines(kept)
	if err != nil {
		return nil, err
	}
	wasUnread, isUnread := unreadFinishes(was), unreadFinishes(is)
	read := map[string]bool{}
	for _, rc := range knownFinishes(kept) {
		read[rc.Key()] = !isUnread[rc.Key()]
	}
	var lost []valueobject.CompletionReceipt
	for _, rc := range knownFinishes(before) {
		if !wasUnread[rc.Key()] && !read[rc.Key()] {
			lost = append(lost, rc)
		}
	}
	if len(lost) == 0 {
		return kept, nil
	}
	line, err := json.Marshal(lineRecord{Type: lineCompletionRead, Receipts: lost})
	if err != nil {
		return nil, err
	}
	return append(kept, line), nil
}

func joinLines(lines [][]byte) []byte {
	var buf bytes.Buffer
	for _, l := range lines {
		buf.Write(l)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

// recountMeta resyncs the derived counters with the stream after surgery
// — sealed count is re-globbed so it doubles as the next segment index.
func (r *ConversationRepository) recountMeta(convID string) error {
	meta, err := r.readMetaUnvalidated(convID)
	if err != nil {
		return err
	}
	segs, err := sealedSegments(r.convDir(convID))
	if err != nil {
		return err
	}
	meta.SealedSegments = len(segs)
	active, err := r.loadMessages(convID, 0)
	if err != nil {
		return err
	}
	all, err := r.loadMessages(convID, meta.SealedSegments)
	if err != nil {
		return err
	}
	meta.ActiveCount = len(active)
	meta.MessageCount = len(all)
	return r.writeMeta(convID, meta)
}
