//go:build !windows

package livedb

import (
	"runtime"
	"syscall"
	"testing"
	"time"
)

func TestHoldsDoesNotBlockOnFIFO(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fifo needs a unix platform")
	}
	db := setupDB(t)
	shm := db + "-shm"
	if err := syscall.Mkfifo(shm, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() { done <- Holds(shm) }()
	select {
	case got := <-done:
		if !got {
			t.Fatal("Holds(fifo a.db-shm) = false, want true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Holds blocked on a FIFO")
	}
}
