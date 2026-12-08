package apperror

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/redact"
)

func TestChainRendersAppErrorCauses(t *testing.T) {
	t.Run("plain error", func(t *testing.T) {
		if got := Chain(errors.New("plain failure")); got != "plain failure" {
			t.Fatalf("Chain = %q", got)
		}
	})

	t.Run("AppError cause", func(t *testing.T) {
		err := New(500, "job failed", errors.New("panic: runtime error"))
		if got, want := Chain(err), "job failed ← panic: runtime error"; got != want {
			t.Fatalf("Chain = %q, want %q", got, want)
		}
	})

	t.Run("wrapped AppError", func(t *testing.T) {
		err := fmt.Errorf("load: %w", New(500, "job failed", errors.New("panic: runtime error")))
		if got, want := Chain(err), "load: job failed ← panic: runtime error"; got != want {
			t.Fatalf("Chain = %q, want %q", got, want)
		}
	})

	t.Run("nested AppError", func(t *testing.T) {
		inner := New(502, "provider unavailable", errors.New("connect refused"))
		outer := New(500, "turn failed", inner)
		if got, want := Chain(outer), "turn failed ← provider unavailable ← connect refused"; got != want {
			t.Fatalf("Chain = %q, want %q", got, want)
		}
	})

	t.Run("repeated cause text is not duplicated", func(t *testing.T) {
		err := New(500, "same failure", errors.New("same failure"))
		if got := Chain(err); got != "same failure" {
			t.Fatalf("Chain = %q, want the repeated cause skipped", got)
		}
	})

	t.Run("cause secrets are redacted", func(t *testing.T) {
		key := "sk-liveabc123def456"
		err := New(502, "provider refused", errors.New("upstream echoed "+key))
		got := Chain(err)
		if strings.Contains(got, key) || !strings.Contains(got, redact.Mask) {
			t.Fatalf("Chain redaction = %q", got)
		}
	})

	t.Run("chain walk is capped", func(t *testing.T) {
		var tail *AppError
		for i := 20; i >= 0; i-- {
			e := &AppError{Status: 500, Message: fmt.Sprintf("failure %d", i)}
			if tail != nil {
				e.Cause = tail
			}
			tail = e
		}
		if got := strings.Count(Chain(tail), "←"); got != 8 {
			t.Fatalf("Chain cause count = %d, want the 8-hop cap", got)
		}
	})
}

func TestCausedRendersNestedCauseChain(t *testing.T) {
	inner := New(502, "provider unavailable", errors.New("connect refused"))
	outer := New(500, "turn failed", inner)
	got := outer.Caused()
	if !strings.Contains(got, "provider unavailable ← connect refused") {
		t.Fatalf("Caused = %q; want the nested cause chain", got)
	}
}

func TestLogHandlerRendersErrorCause(t *testing.T) {
	newLogger := func(buf *bytes.Buffer) *slog.Logger {
		return slog.New(LogHandler(slog.NewTextHandler(buf, nil)))
	}
	appErr := New(500, "job failed", errors.New("panic: boom"))

	var direct bytes.Buffer
	newLogger(&direct).Error("turn failed", "error", appErr)
	if out := direct.String(); !strings.Contains(out, "job failed ← panic: boom") {
		t.Fatalf("direct log = %q; want the cause chain", out)
	}

	var with bytes.Buffer
	newLogger(&with).With("error", appErr).Error("turn failed")
	if out := with.String(); !strings.Contains(out, "job failed ← panic: boom") {
		t.Fatalf("With log = %q; want the cause chain", out)
	}

	var group bytes.Buffer
	newLogger(&group).Error("turn failed", slog.Group("turn", "error", appErr))
	if out := group.String(); !strings.Contains(out, "job failed ← panic: boom") {
		t.Fatalf("grouped log = %q; want the cause chain", out)
	}
}
