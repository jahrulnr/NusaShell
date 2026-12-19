package repoconversation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// streamJournalFile is the per-room append-only journal #302 introduces as
// a durability primitive: one compact JSON object per line, fsynced before
// the caller may publish the record it carries. The repository owns only
// the line framing and crash recovery — what a record means is the
// application layer's contract, settled later.
const streamJournalFile = "stream.jsonl"

// BeginStreamJournal creates the room's journal and writes its first
// record, exclusively: an existing journal is refused untouched. The room
// must already exist — a journal never precedes its meta. The file and the
// room directory are both fsynced before this returns, so a returned
// success means the first record survives a crash.
func (r *ConversationRepository) BeginStreamJournal(ctx context.Context, convID string, first json.RawMessage) error {
	if err := validID(convID); err != nil {
		return err
	}
	rec, err := compactStreamRecord(first)
	if err != nil {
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
	path := filepath.Join(r.convDir(convID), streamJournalFile)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	// A newly created inode can reuse the identity of a journal dropped
	// earlier; no cached stat may carry across this create.
	delete(r.streamJournalValidated, convID)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(append(rec, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := syncJournalDir(r.convDir(convID)); err != nil {
		return err
	}
	if r.streamJournalValidated == nil {
		r.streamJournalValidated = make(map[string]os.FileInfo)
	}
	r.streamJournalValidated[convID] = fi
	return nil
}

// AppendStreamJournal adds one record to an existing journal. It never
// recreates a missing journal — append to nothing is an error, not a new
// stream. A record is only appended once every earlier record is proven
// recoverable: on a validation miss the whole journal is re-read — damage
// on any line but the final one fails the append and leaves the file
// byte-identical, because a record appended past interior corruption
// could never be read back — durability is fail-closed, not best-effort.
// A damaged final line keeps the torn-tail repair: it is truncated (with
// an fsync, like the history path) or has a lost terminator restored. The
// file is fsynced before this returns.
//
// Re-proving the whole journal per append is O(journal size), which made
// the hot path quadratic over a stream's life. The repository therefore
// caches, per room, the file stat its last successful Begin/Append left
// behind (streamJournalValidated, under r.mu and the store lock). When
// the opened file's inode, size, and mtime all match that stat, nothing
// outside this process can have touched it — every repository write goes
// through the same lock — so the append skips the re-read and the tail
// probe and costs one write plus one fsync. Any detectable difference,
// a fresh repository instance, or a cleared journal misses and pays the
// full validation once. External edits that preserve inode, size, and
// mtime are outside what the cache can see and remain unsupported.
func (r *ConversationRepository) AppendStreamJournal(ctx context.Context, convID string, record json.RawMessage) (err error) {
	if err := validID(convID); err != nil {
		return err
	}
	rec, err := compactStreamRecord(record)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	// Any failure below leaves the journal in a state the cache cannot
	// vouch for — a partial write, a repair, or an unproven file — so the
	// entry is dropped on every error return and rebuilt by the next
	// successful append.
	defer func() {
		if err != nil {
			delete(r.streamJournalValidated, convID)
		}
	}()
	path := filepath.Join(r.convDir(convID), streamJournalFile)
	// O_CREATE stays out: append to nothing is an error, and a missing
	// journal must fail here rather than being recreated empty.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	cached, ok := r.streamJournalValidated[convID]
	if !ok || !os.SameFile(cached, fi) || cached.Size() != fi.Size() || !cached.ModTime().Equal(fi.ModTime()) {
		if _, err := readStreamJournalFile(path); err != nil {
			return err
		}
		// Same re-clamp appendLine applies, but only on the miss path:
		// the mode argument shapes a file this open creates, and this one
		// must already exist — a cached hit proves the last append left
		// it at 0600.
		if err := f.Chmod(0o600); err != nil {
			return err
		}
		if err := dropTornStreamTail(f); err != nil {
			return err
		}
	}
	if _, err := f.Write(append(rec, '\n')); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	fi, err = f.Stat()
	if err != nil {
		return err
	}
	if r.streamJournalValidated == nil {
		r.streamJournalValidated = make(map[string]os.FileInfo)
	}
	r.streamJournalValidated[convID] = fi
	return nil
}

// ReadStreamJournal returns every complete record in order. A final line
// that is not a whole JSON object — the signature of a crash mid-append —
// is ignored; the same damage on any earlier line is reported as
// corruption rather than silently skipped. A missing journal reads as an
// empty stream.
func (r *ConversationRepository) ReadStreamJournal(ctx context.Context, convID string) ([]json.RawMessage, error) {
	if err := validID(convID); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return readStreamJournalFile(filepath.Join(r.convDir(convID), streamJournalFile))
}

// ClearStreamJournal removes the journal and fsyncs the room directory so
// the removal is durable. Clearing an absent journal succeeds — the
// post-state (no journal) already holds.
func (r *ConversationRepository) ClearStreamJournal(ctx context.Context, convID string) error {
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
	// The journal is going away (or the remove is about to fail): either
	// way the cached stat no longer describes a file this repository
	// vouches for, so the next append revalidates from disk.
	delete(r.streamJournalValidated, convID)
	path := filepath.Join(r.convDir(convID), streamJournalFile)
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return syncJournalDir(r.convDir(convID))
}

// compactStreamRecord normalizes a record to the journal's on-disk form:
// one line, compact JSON, and provably an object. Compaction is also what
// makes the single-line framing safe — a JSON string's escapes survive
// but no insignificant whitespace or raw control byte can ride inside.
func compactStreamRecord(raw json.RawMessage) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, fmt.Errorf("stream journal record: %w", err)
	}
	if buf.Len() == 0 || buf.Bytes()[0] != '{' {
		return nil, fmt.Errorf("stream journal record: not a JSON object")
	}
	return buf.Bytes(), nil
}

// streamObjectLine reports whether a stored line satisfies the journal
// invariant — a complete JSON object. It is the journal's analogue of the
// type probe readLines applies to history records: the first byte pins
// the object shape and json.Valid proves the whole line parses, with no
// size ceiling — a record this repository accepted must stay readable no
// matter how large it grows.
func streamObjectLine(line []byte) bool {
	trimmed := bytes.TrimSpace(line)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}

// dropTornStreamTail mirrors dropTornTail for the journal's probe: a
// final line that is not a complete object is a crash remnant and is
// truncated (with an fsync, like the history path); a complete object
// that only lost its terminator gets the newline back so the append lands
// on a fresh line. Readers skip blank lines, so the probe walks backward
// past blank final lines to the last NON-BLANK one — a damaged record
// followed by blanks is still the effective tail, and truncating at its
// start removes the blanks with it rather than stranding the damage as
// unrecoverable interior on the next append.
func dropTornStreamTail(f *os.File) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	size := fi.Size()
	if size == 0 {
		return nil
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], size-1); err != nil {
		return err
	}
	end := size
	if last[0] == '\n' {
		end = size - 1
	}
	var line []byte
	var start int64
	for {
		line, start, err = finalLine(f, end)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(line)) > 0 || start <= 0 {
			break
		}
		end = start - 1
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil // only blanks — nothing to repair
	}
	if streamObjectLine(trimmed) {
		if end < size {
			return nil // a '\n' at end closes the line; trailing blanks are inert
		}
		if _, err := f.Write([]byte{'\n'}); err != nil {
			return err
		}
		return nil
	}
	if err := f.Truncate(start); err != nil {
		return err
	}
	return f.Sync()
}

// readStreamJournalFile slurps the journal with the same tail tolerance
// readLines applies: skip blank lines, forgive one damaged final line,
// and fail on damage anywhere earlier — a journal must never silently
// lose a record the caller believed was durable. Lines are sliced out of
// the slurped buffer rather than copied, and validation is a first-byte
// probe plus json.Valid, so a record of any size round-trips: anything
// Begin or Append accepted is readable here.
func readStreamJournalFile(path string) ([]json.RawMessage, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var lines [][]byte
	for pos := 0; pos < len(raw); {
		end := len(raw)
		if nl := bytes.IndexByte(raw[pos:], '\n'); nl >= 0 {
			end = pos + nl
		}
		if line := bytes.TrimSpace(raw[pos:end]); len(line) > 0 {
			lines = append(lines, line)
		}
		if end == len(raw) {
			break
		}
		pos = end + 1
	}
	if n := len(lines); n > 0 && !streamObjectLine(lines[n-1]) {
		lines = lines[:n-1]
	}
	out := make([]json.RawMessage, 0, len(lines))
	for i, line := range lines {
		if !streamObjectLine(line) {
			return nil, fmt.Errorf("stream journal %s: corrupt line %d", path, i+1)
		}
		out = append(out, json.RawMessage(line))
	}
	return out, nil
}

// syncJournalDir fsyncs the room directory so a journal create or remove
// is durable, propagating failures — the caller is promising the record
// survived. Windows cannot fsync a directory; there the remove/rename
// atomicity is the guarantee, same rule the skill store's syncParentDir
// already applies.
func syncJournalDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
