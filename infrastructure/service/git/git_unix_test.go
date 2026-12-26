//go:build unix

package git

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func TestContentRefusesFIFO(t *testing.T) {
	dir := repo(t)
	write(t, dir, "seed.txt", "s\n")
	commitAll(t, dir, "base")
	fifo := filepath.Join(dir, "pipe.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	assertRefusal(t, errOf((Local{}).Content(context.Background(), dir, "pipe.fifo", dservice.GitWorktree, 100)), "is not a regular file")
}
