package repoprofile

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestProfileFilesRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "conf")
	s := New(dir)
	ctx := t.Context()
	if user, soul, err := s.Read(ctx); err != nil || user != "" || soul != "" {
		t.Fatalf("missing files = %q %q, %v; want both empty", user, soul, err)
	}
	if err := s.Write(ctx, valueobject.OwnerUserFile, "I am Jahrul."); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, valueobject.OwnerSoulFile, "Be brief."); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "user.md"))
	if err != nil || string(raw) != "I am Jahrul.\n" {
		t.Fatalf("user.md = %q, %v", raw, err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(filepath.Join(dir, "soul.md")); st.Mode().Perm() != 0o600 {
			t.Fatalf("soul.md mode = %v, want 0600", st.Mode().Perm())
		}
	}
	user, soul, err := s.Read(ctx)
	if err != nil || user != "I am Jahrul.\n" || soul != "Be brief.\n" {
		t.Fatalf("read = %q %q, %v", user, soul, err)
	}
	// Emptying a file removes it, and nothing else is left behind.
	if err := s.Write(ctx, valueobject.OwnerSoulFile, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, "config.json", "x"); err == nil {
		t.Fatal("a write outside the two profile files was accepted")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "user.md" {
		t.Fatalf("folder = %v; want user.md alone", entries)
	}
}

// A file the owner edited by hand past the limit reads back whole: clipping is
// how threads read it, never what storage answers.
func TestHandEditedFilePastTheLimitReadsWhole(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("x", valueobject.OwnerProfileMaxBytes+100)
	if err := os.WriteFile(filepath.Join(dir, "soul.md"), []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	_, soul, err := New(dir).Read(t.Context())
	if err != nil || soul != long {
		t.Fatalf("read = %d bytes, %v; want all %d", len(soul), err, len(long))
	}
}

// WriteIfUnchanged replaces the file only while it still holds the expected
// content; a moved file reports false and keeps its new text.
func TestWriteIfUnchanged(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	ctx := t.Context()

	// An absent file compares as empty; the store adds the trailing
	// newline itself, so stored content reads back with it.
	ok, err := s.WriteIfUnchanged(ctx, valueobject.OwnerUserFile, "", "first\n")
	if err != nil || !ok {
		t.Fatalf("first CAS = %v %v", ok, err)
	}
	// The expected text matches: the write lands.
	ok, err = s.WriteIfUnchanged(ctx, valueobject.OwnerUserFile, "first\n\n", "second\n")
	if err != nil || !ok {
		t.Fatalf("matching CAS = %v %v", ok, err)
	}
	// A stale expectation loses and the file keeps the newer text.
	ok, err = s.WriteIfUnchanged(ctx, valueobject.OwnerUserFile, "first\n\n", "third\n")
	if err != nil || ok {
		t.Fatalf("stale CAS = %v %v; want false", ok, err)
	}
	user, _, err := s.Read(ctx)
	if err != nil || user != "second\n\n" {
		t.Fatalf("read = %q, %v; want the newer write kept", user, err)
	}
	if _, err := s.WriteIfUnchanged(ctx, "notes.txt", "", "x"); err == nil {
		t.Fatal("a CAS outside the two profile files was accepted")
	}
}

// A committed write announces itself once — always an empty id, the
// profile is one document — while a refused write announces nothing.
func TestChangeNotices(t *testing.T) {
	s := New(t.TempDir())
	ctx := t.Context()
	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	s.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })
	bulk := notice{"", false}

	if err := s.Write(ctx, valueobject.OwnerUserFile, "I am Jahrul."); err != nil {
		t.Fatal(err)
	}
	// A name outside the two profile files is refused and announces nothing.
	if err := s.Write(ctx, "notes.txt", "x"); err == nil {
		t.Fatal("a write outside the profile files was accepted")
	}
	if len(got) != 1 || got[0] != bulk {
		t.Fatalf("write notice = %+v", got)
	}
	// A compare-and-write that lands announces; a stale one does not.
	ok, err := s.WriteIfUnchanged(ctx, valueobject.OwnerSoulFile, "", "Be brief.")
	if err != nil || !ok {
		t.Fatalf("cas = %v, %v", ok, err)
	}
	ok, err = s.WriteIfUnchanged(ctx, valueobject.OwnerSoulFile, "stale", "Again.")
	if err != nil || ok {
		t.Fatalf("stale cas = %v, %v; want false", ok, err)
	}
	if len(got) != 2 || got[1] != bulk {
		t.Fatalf("cas notices = %+v", got)
	}
}
