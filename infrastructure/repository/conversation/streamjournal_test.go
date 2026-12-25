package repoconversation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func journalRepo(t *testing.T) (*ConversationRepository, string) {
	t.Helper()
	r := NewConversationRepository(t.TempDir())
	id := "c1"
	if err := r.Save(t.Context(), newConv(t, id)); err != nil {
		t.Fatal(err)
	}
	return r, id
}

func journalPath(r *ConversationRepository, id string) string {
	return filepath.Join(r.convDir(id), streamJournalFile)
}

func rec(t *testing.T, s string) json.RawMessage {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("bad test record %q: %v", s, err)
	}
	return json.RawMessage(s)
}

func TestStreamJournalRoundtrip(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1,"text":"alpha"}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":2,"text":"beta"}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, ` { "seq" : 3 , "text" : "gamma" } `)); err != nil {
		t.Fatal(err)
	}

	// Reopen: a fresh repository instance over the same root must see the
	// whole stream, compacted and in order.
	r2 := NewConversationRepository(r.path)
	got, err := r2.ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`{"seq":1,"text":"alpha"}`, `{"seq":2,"text":"beta"}`, `{"seq":3,"text":"gamma"}`}
	if len(got) != len(want) {
		t.Fatalf("records = %d, want %d: %q", len(got), len(want), got)
	}
	for i, w := range want {
		if string(got[i]) != w {
			t.Fatalf("record %d = %s, want %s", i, got[i], w)
		}
	}
	fi, err := os.Stat(journalPath(r, id))
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("journal mode = %o, want 600", perm)
	}
}

func TestStreamJournalBeginExclusiveAndMissing(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()

	// Missing journal: reads empty, clears fine, append refuses.
	if got, err := r.ReadStreamJournal(ctx, id); err != nil || got != nil {
		t.Fatalf("Read missing = %v, %v; want nil, nil", got, err)
	}
	if err := r.ClearStreamJournal(ctx, id); err != nil {
		t.Fatalf("Clear missing: %v", err)
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err == nil {
		t.Fatal("Append on absent journal must fail")
	}

	// Missing room: Begin refuses before creating anything.
	if err := r.BeginStreamJournal(ctx, "c-missing", rec(t, `{"seq":1}`)); err == nil {
		t.Fatal("Begin on missing room must fail")
	}
	if _, err := os.Stat(journalPath(r, "c-missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Begin on missing room left a journal: %v", err)
	}

	// Begin writes the first record; a second Begin refuses and leaves the
	// file byte-identical.
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(journalPath(r, id))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":9}`)); err == nil {
		t.Fatal("Begin on existing journal must fail")
	}
	after, err := os.ReadFile(journalPath(r, id))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("refused Begin modified the journal: %q -> %q", before, after)
	}
}

func TestStreamJournalRejectsNonObjects(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()

	bad := []string{
		``, `   `, `not json`, `{"a":1`, `[1,2]`, `"str"`, `null`, `42`, `true`,
		`{"a":1}{"b":2}`, "{\"a\":1}\n{\"b\":2}",
	}
	for _, b := range bad {
		if err := r.BeginStreamJournal(ctx, id, json.RawMessage(b)); err == nil {
			t.Fatalf("Begin accepted %q", b)
		}
	}
	if _, err := os.Stat(journalPath(r, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected Begin still created a journal: %v", err)
	}

	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err != nil {
		t.Fatal(err)
	}
	for _, b := range bad {
		if err := r.AppendStreamJournal(ctx, id, json.RawMessage(b)); err == nil {
			t.Fatalf("Append accepted %q", b)
		}
	}
	got, err := r.ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got[0]) != `{"seq":1}` {
		t.Fatalf("journal after rejected appends = %q", got)
	}
}

func TestStreamJournalTornTail(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":2}`)); err != nil {
		t.Fatal(err)
	}

	// Simulate a crash mid-append: a truncated final record with no
	// terminator.
	f, err := os.OpenFile(journalPath(r, id), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":3`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	// Read forgives the torn tail.
	got, err := r.ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("read with torn tail = %d records, want 2: %q", len(got), got)
	}

	// The next append truncates the remnant, then survives a reopen.
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":4}`)); err != nil {
		t.Fatal(err)
	}
	r2 := NewConversationRepository(r.path)
	got, err = r2.ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`{"seq":1}`, `{"seq":2}`, `{"seq":4}`}
	if len(got) != len(want) {
		t.Fatalf("records after repair = %d, want %d: %q", len(got), len(want), got)
	}
	for i, w := range want {
		if string(got[i]) != w {
			t.Fatalf("record %d = %s, want %s", i, got[i], w)
		}
	}

	// A corrupt final line that kept its terminator is still just the
	// tail: forgiven on read, truncated on append.
	if err := r.ClearStreamJournal(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath(r, id), []byte("{\"seq\":1}\n{\"seq\":2}\nBROKEN!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = r.ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("read with terminated corrupt tail = %d records, want 2", len(got))
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":4}`)); err != nil {
		t.Fatal(err)
	}
	got, err = NewConversationRepository(r.path).ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || string(got[2]) != `{"seq":4}` {
		t.Fatalf("records after terminated-tail repair = %q", got)
	}
}

// TestStreamJournalTornTailBlankLines pins the repair's backward walk:
// readers skip trailing blank lines, so a damaged record followed by
// blanks is still the effective tail. The append must cut at the broken
// line's start — leaving it would strand the damage as unrecoverable
// interior once the new record lands after the blanks.
func TestStreamJournalTornTailBlankLines(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":2}`)); err != nil {
		t.Fatal(err)
	}

	f, err := os.OpenFile(journalPath(r, id), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("BROKEN!\n\n \n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	// Read forgives the damaged tail the same as any torn tail.
	got, err := r.ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("read with blank-padded corrupt tail = %d records, want 2", len(got))
	}

	// The append must succeed AND leave a journal that reads back the two
	// good records plus the new one — anything less means the repair let
	// the broken line become interior.
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":3}`)); err != nil {
		t.Fatalf("Append must repair the blank-padded tail: %v", err)
	}
	got, err = NewConversationRepository(r.path).ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`{"seq":1}`, `{"seq":2}`, `{"seq":3}`}
	if len(got) != len(want) {
		t.Fatalf("records after repair = %d, want %d: %q", len(got), len(want), got)
	}
	for i, w := range want {
		if string(got[i]) != w {
			t.Fatalf("record %d = %s, want %s", i, got[i], w)
		}
	}
}

func TestStreamJournalUnterminatedTail(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err != nil {
		t.Fatal(err)
	}
	// A complete record that lost only its newline still reads, and the
	// next append repairs the terminator instead of gluing records.
	f, err := os.OpenFile(journalPath(r, id), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":2}`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := r.ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("read with unterminated tail = %d records, want 2", len(got))
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":3}`)); err != nil {
		t.Fatal(err)
	}
	got, err = NewConversationRepository(r.path).ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("records after unterminated repair = %d, want 3: %q", len(got), got)
	}
}

func TestStreamJournalInteriorCorruption(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":2}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":3}`)); err != nil {
		t.Fatal(err)
	}

	// Corrupt the middle line in place — flip its first byte so the record
	// stops being a JSON object while every offset stays put.
	path := journalPath(r, id)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	firstNL, secondNL := -1, -1
	for i, b := range raw {
		if b != '\n' {
			continue
		}
		if firstNL < 0 {
			firstNL = i
		} else {
			secondNL = i
			break
		}
	}
	if secondNL < 0 {
		t.Fatal("expected at least two journal lines")
	}
	raw[firstNL+1] = 'X' // '{' -> 'X': invalid JSON, same length
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// The append cache keys on inode/size/mtime: on a filesystem with a
	// coarse timestamp granularity the rewrite above can leave mtime
	// untouched, so set a clearly different one — the corruption must be
	// seen as a validation miss, not a cache hit.
	stale := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, stale, stale); err != nil {
		t.Fatal(err)
	}

	if _, err := r.ReadStreamJournal(ctx, id); err == nil {
		t.Fatal("Read must report interior corruption")
	}
	// Append fails closed: a record written past interior corruption could
	// never be read back, so the file must stay byte-identical.
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":4}`)); err == nil {
		t.Fatal("Append must fail on interior corruption")
	}
	// A fresh repository instance has an empty cache: its append must
	// validate from disk and fail the same way.
	if err := NewConversationRepository(r.path).AppendStreamJournal(ctx, id, rec(t, `{"seq":4}`)); err == nil {
		t.Fatal("Append on a reopened repository must fail on interior corruption")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, raw) {
		t.Fatalf("failed Append modified the journal:\nbefore %q\nafter  %q", raw, after)
	}
	if _, ok := r.streamJournalValidated[id]; ok {
		t.Fatal("failed Append left a stale validation cache entry")
	}
}

func TestStreamJournalConcurrentAppends(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":0}`)); err != nil {
		t.Fatal(err)
	}

	const workers, perWorker = 8, 25
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				rec := json.RawMessage(fmt.Sprintf(`{"w":%d,"i":%d}`, w, i))
				if err := r.AppendStreamJournal(ctx, id, rec); err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	got, err := NewConversationRepository(r.path).ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1+workers*perWorker {
		t.Fatalf("records = %d, want %d", len(got), 1+workers*perWorker)
	}
	seen := make(map[string]int, len(got))
	for _, g := range got {
		seen[string(g)]++
	}
	if seen[`{"seq":0}`] != 1 {
		t.Fatalf("first record count = %d", seen[`{"seq":0}`])
	}
	for w := 0; w < workers; w++ {
		for i := 0; i < perWorker; i++ {
			key := fmt.Sprintf(`{"w":%d,"i":%d}`, w, i)
			if seen[key] != 1 {
				t.Fatalf("record %s seen %d times", key, seen[key])
			}
		}
	}
}

// TestStreamJournalAppendValidationCache pins the hot-path contract:
// every successful Begin/Append leaves a cache entry describing exactly
// the file it wrote, so the next append can skip revalidation — and Clear
// drops the entry so the lifecycle cannot leak a stale claim.
func TestStreamJournalAppendValidationCache(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	path := journalPath(r, id)

	assertCached := func() {
		t.Helper()
		cached, ok := r.streamJournalValidated[id]
		if !ok {
			t.Fatal("validation cache missing after successful write")
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(cached, fi) || cached.Size() != fi.Size() || !cached.ModTime().Equal(fi.ModTime()) {
			t.Fatalf("cached stat (size %d, mtime %v) does not match file (size %d, mtime %v)",
				cached.Size(), cached.ModTime(), fi.Size(), fi.ModTime())
		}
	}

	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err != nil {
		t.Fatal(err)
	}
	assertCached()
	for i := 2; i <= 4; i++ {
		record := fmt.Sprintf(`{"seq":%d}`, i)
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.AppendStreamJournal(ctx, id, rec(t, record)); err != nil {
			t.Fatal(err)
		}
		assertCached()
		cached := r.streamJournalValidated[id]
		if want := before.Size() + int64(len(record)) + 1; cached.Size() != want {
			t.Fatalf("cached size = %d after append, want %d", cached.Size(), want)
		}
	}

	// A fresh repository instance over the same root starts with an empty
	// cache: its first append revalidates from disk, then caches too.
	r2 := NewConversationRepository(r.path)
	if err := r2.AppendStreamJournal(ctx, id, rec(t, `{"seq":5}`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := r2.streamJournalValidated[id]; !ok {
		t.Fatal("fresh repository did not populate the validation cache")
	}

	// Clear drops the entry — Begin after it must repopulate, not inherit.
	if err := r.ClearStreamJournal(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.streamJournalValidated[id]; ok {
		t.Fatal("Clear left a stale validation cache entry")
	}
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":9}`)); err != nil {
		t.Fatal(err)
	}
	assertCached()
}

// TestStreamJournalReplacementInode proves the cache keys on file
// identity, not just size and mtime: a journal swapped for a new inode
// with identical size and restored timestamps still forces revalidation,
// and the interior corruption it carries fails the append untouched.
func TestStreamJournalReplacementInode(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	path := journalPath(r, id)
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 3; i++ {
		if err := r.AppendStreamJournal(ctx, id, rec(t, fmt.Sprintf(`{"seq":%d}`, i))); err != nil {
			t.Fatal(err)
		}
	}
	cached, ok := r.streamJournalValidated[id]
	if !ok {
		t.Fatal("validation cache missing after appends")
	}

	// Same byte length as the three-record journal (3 × 10 bytes), but the
	// middle line is corrupt — interior damage, not a forgivable tail.
	replacement := []byte("{\"seq\":1}\nXXXXXXXXX\n{\"seq\":3}\n")
	if len(replacement) != int(cached.Size()) {
		t.Fatalf("replacement is %d bytes, journal is %d", len(replacement), cached.Size())
	}
	tmp := path + ".swap"
	if err := os.WriteFile(tmp, replacement, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	// Restore the cached mtime so size and mtime match too: only the inode
	// differs, and os.SameFile must catch it.
	if err := os.Chtimes(path, cached.ModTime(), cached.ModTime()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":4}`)); err == nil {
		t.Fatal("Append must revalidate a replaced inode and fail on interior corruption")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("failed Append modified the replaced journal:\nbefore %q\nafter  %q", before, after)
	}
	if _, ok := r.streamJournalValidated[id]; ok {
		t.Fatal("failed Append left a stale validation cache entry")
	}
}

func TestStreamJournalClearAndRebegin(t *testing.T) {
	r, id := journalRepo(t)
	ctx := t.Context()
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":2}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.ClearStreamJournal(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(journalPath(r, id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal survived Clear: %v", err)
	}
	if err := r.ClearStreamJournal(ctx, id); err != nil {
		t.Fatalf("second Clear: %v", err)
	}
	if got, err := r.ReadStreamJournal(ctx, id); err != nil || got != nil {
		t.Fatalf("Read after Clear = %v, %v", got, err)
	}
	if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":9}`)); err != nil {
		t.Fatalf("Begin after Clear: %v", err)
	}
	got, err := NewConversationRepository(r.path).ReadStreamJournal(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got[0]) != `{"seq":9}` {
		t.Fatalf("records after re-Begin = %q", got)
	}
}

func TestStreamJournalInvalidID(t *testing.T) {
	r, _ := journalRepo(t)
	ctx := t.Context()
	bad := []string{"", "../escape", "a/b", "a\\b", "a\tb", ".", ".."}
	for _, id := range bad {
		if err := r.BeginStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err == nil {
			t.Fatalf("Begin accepted id %q", id)
		}
		if err := r.AppendStreamJournal(ctx, id, rec(t, `{"seq":1}`)); err == nil {
			t.Fatalf("Append accepted id %q", id)
		}
		if _, err := r.ReadStreamJournal(ctx, id); err == nil {
			t.Fatalf("Read accepted id %q", id)
		}
		if err := r.ClearStreamJournal(ctx, id); err == nil {
			t.Fatalf("Clear accepted id %q", id)
		}
	}
}
