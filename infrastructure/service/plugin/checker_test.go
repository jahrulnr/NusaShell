//go:build !windows

package serviceplugin

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCheckReturnsBothStreamsAndCapsThem(t *testing.T) {
	out, err := NewChecker().Check(context.Background(), "/bin/sh", []string{"-c", `echo "$WORD"; echo oops >&2; exit 3`}, append(os.Environ(), "WORD=hello"))
	if err == nil || !strings.Contains(out, "hello") || !strings.Contains(out, "oops") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	out, err = NewChecker().Check(context.Background(), "/bin/sh", []string{"-c", "head -c 200000 /dev/zero | tr '\\0' x"}, os.Environ())
	if err != nil || len(out) != checkOutputLimit {
		t.Fatalf("capped output = %d bytes, err = %v", len(out), err)
	}
}

func TestCheckEndsTheWholeTree(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	marker := t.TempDir() + "/late"
	start := time.Now()
	_, err := NewChecker().Check(ctx, "/bin/sh", []string{"-c", "(sleep 1; touch " + marker + ") & wait"}, os.Environ())
	if err == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a child outlived the check")
	}
}
