package valueobject

import (
	"testing"
	"time"
)

func TestNewTurnStats(t *testing.T) {
	if got, want := NewTurnStats(42*time.Second, 3360, 4000), (TurnStats{DurationMS: 42000, AnswerTokens: 840, OutputSpanMS: 4000}); got != want {
		t.Fatalf("NewTurnStats(42s, 3360, 4000) = %+v, want %+v", got, want)
	}
	// A recorded turn lasts at least 1 ms; zero bytes estimate zero
	// tokens; an unmeasurable or negative span clamps to 0.
	if got, want := NewTurnStats(0, 0, -5), (TurnStats{DurationMS: 1, AnswerTokens: 0, OutputSpanMS: 0}); got != want {
		t.Fatalf("NewTurnStats(0, 0, -5) = %+v, want %+v", got, want)
	}
	if !(TurnStats{}).IsZero() {
		t.Fatal("zero TurnStats must report IsZero")
	}
	if NewTurnStats(time.Second, 4, 0).IsZero() {
		t.Fatal("a recorded turn must not report IsZero")
	}
}
