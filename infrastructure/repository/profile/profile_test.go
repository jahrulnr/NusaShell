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
