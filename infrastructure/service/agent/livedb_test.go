package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/system/livedb"
)

// The media sniffer must not open a live database's companion: closing
// the handle would drop SQLite's locks. It reads the name instead.
func TestHeadOfSkipsLiveDatabase(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "a.db")
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	shm := db + "-shm"
	if err := os.WriteFile(shm, []byte("PNG-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	livedb.Register(db)

	if got := headOf(shm); got != nil {
		t.Fatalf("headOf(live -shm) = %q, want nil", got)
	}

	plain := filepath.Join(dir, "plain.bin")
	if err := os.WriteFile(plain, []byte("plain-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := headOf(plain); string(got) != "plain-bytes" {
		t.Fatalf("headOf(plain) = %q, want the file's head", got)
	}
}
