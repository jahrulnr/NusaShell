package service

import (
	"strings"
	"testing"
	"time"
)

func TestExecStatusLineFormatsTheClosingLine(t *testing.T) {
	if got := ExecStatusLine("exit 0", 1234*time.Millisecond); got != "(exit 0, 1.2s)" {
		t.Fatalf("ExecStatusLine = %q", got)
	}
	if got := ExecStatusLine("no output, exit 0", 40*time.Second); got != "(no output, exit 0, 40.0s)" {
		t.Fatalf("ExecStatusLine = %q", got)
	}
}

// ExecPassed reads only the last non-empty line: the two passing closers
// count, every other ending — a nonzero exit, a signal, a timeout, an
// honest status buried mid-output — does not.
func TestExecPassedReadsTheClosingLine(t *testing.T) {
	for _, out := range []string{
		"done\n(exit 0, 0.1s)",
		"(no output, exit 0, 1.0s)",
		"done\n(exit 0, 0.1s)\n",
		"done\n(exit 0, 0.1s)\n\n",
		"  (exit 0, 2.5s)  ",
	} {
		if !ExecPassed(out) {
			t.Errorf("ExecPassed(%q) = false, want true", out)
		}
	}
	for _, out := range []string{
		"done\n(exit 1, 0.1s)",
		"done\n(exit 01, 0.1s)",
		"done\n(exit 0, 0.1s)\ntrailing note",
		"(exit 0, 1.0s)\nmore output after it",
		"done\n(signal: killed, 3.0s)",
		"done\n(timed out after 200ms — partial output above; rerun with exec_session if it needs longer)",
		"done\n(no output, exit 1, 0.1s)",
		"done\n(exit 0)",
		"done\n(exit 0, 0.1)",
		"",
		"\n\n",
		strings.Repeat("x", 100),
	} {
		if ExecPassed(out) {
			t.Errorf("ExecPassed(%q) = true, want false", out)
		}
	}
}
