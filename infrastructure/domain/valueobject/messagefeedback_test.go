package valueobject

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewMessageFeedback(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)

	fb, err := NewMessageFeedback("like", "  helpful  ", now)
	if err != nil {
		t.Fatalf("NewMessageFeedback: %v", err)
	}
	if fb.Verdict().String() != "like" || fb.Reason() != "helpful" {
		t.Fatalf("feedback = %q/%q", fb.Verdict(), fb.Reason())
	}
	if !fb.UpdatedAt().Equal(now) || !fb.ProcessedAt().IsZero() {
		t.Fatalf("timestamps = %v/%v", fb.UpdatedAt(), fb.ProcessedAt())
	}

	fb, err = NewMessageFeedback("dislike", "", now)
	if err != nil || fb.Verdict().String() != "dislike" || fb.Reason() != "" {
		t.Fatalf("empty reason must be valid: %v %+v", err, fb)
	}

	if _, err := NewMessageFeedback("meh", "", now); !errors.Is(err, ErrFeedbackVerdict) {
		t.Fatalf("bad verdict: %v", err)
	}
	if _, err := NewMessageFeedback("", "", now); !errors.Is(err, ErrFeedbackVerdict) {
		t.Fatalf("empty verdict: %v", err)
	}
}

// The reason bound is 500 runes after trimming — 500 passes, 501 fails,
// and multi-byte runes count once each.
func TestNewMessageFeedbackReasonBound(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	if _, err := NewMessageFeedback("like", strings.Repeat("a", MessageFeedbackReasonMax), now); err != nil {
		t.Fatalf("500 runes must pass: %v", err)
	}
	if _, err := NewMessageFeedback("like", strings.Repeat("a", MessageFeedbackReasonMax+1), now); !errors.Is(err, ErrFeedbackReasonTooLong) {
		t.Fatalf("501 runes must fail: %v", err)
	}
	if _, err := NewMessageFeedback("like", strings.Repeat("é", MessageFeedbackReasonMax)+"  ", now); err != nil {
		t.Fatalf("500 runes plus trailing space must pass after trim: %v", err)
	}
	if _, err := NewMessageFeedback("like", strings.Repeat("é", MessageFeedbackReasonMax+1), now); !errors.Is(err, ErrFeedbackReasonTooLong) {
		t.Fatalf("501 multi-byte runes must fail: %v", err)
	}
}

func TestMessageFeedbackPendingAndProcessed(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	read := now.Add(time.Hour)

	withReason, err := NewMessageFeedback("dislike", "too verbose", now)
	if err != nil {
		t.Fatal(err)
	}
	if !withReason.Pending() {
		t.Fatal("a reason the pass has not read must be pending")
	}
	processed := withReason.WithProcessed(read)
	if processed.Pending() || !processed.ProcessedAt().Equal(read) {
		t.Fatalf("processed copy = pending %v at %v", processed.Pending(), processed.ProcessedAt())
	}
	// WithProcessed copies: the receiver keeps its own stamp.
	if !withReason.Pending() || !withReason.ProcessedAt().IsZero() {
		t.Fatal("WithProcessed mutated the receiver")
	}

	noReason, err := NewMessageFeedback("like", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if noReason.Pending() {
		t.Fatal("a rating without a reason is never pending")
	}
}

// Hydration restores the stored stamps through the setters.
func TestMessageFeedbackHydration(t *testing.T) {
	updated := time.UnixMilli(1_800_000_000_000)
	processed := updated.Add(time.Hour)
	fb, err := NewMessageFeedback("like", "nice", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	fb.SetUpdatedAt(updated)
	fb.SetProcessedAt(processed)
	if !fb.UpdatedAt().Equal(updated) || !fb.ProcessedAt().Equal(processed) {
		t.Fatalf("hydrated stamps = %v/%v", fb.UpdatedAt(), fb.ProcessedAt())
	}
}
