package valueobject

import (
	"testing"
	"time"
)

func TestNewTurnStats(t *testing.T) {
	if got, want := NewTurnStats(42*time.Second, 840, 4000), (TurnStats{DurationMS: 42000, OutputTokens: 840, ModelMS: 4000}); got != want {
		t.Fatalf("NewTurnStats(42s, 840, 4000) = %+v, want %+v", got, want)
	}
	// A recorded turn lasts at least 1 ms; an unmeasurable
	// or negative model time clamps to 0.
	if got, want := NewTurnStats(0, 0, -5), (TurnStats{DurationMS: 1, OutputTokens: 0, ModelMS: 0}); got != want {
		t.Fatalf("NewTurnStats(0, 0, -5) = %+v, want %+v", got, want)
	}
	if !(TurnStats{}).IsZero() {
		t.Fatal("zero TurnStats must report IsZero")
	}
	if NewTurnStats(time.Second, 4, 0).IsZero() {
		t.Fatal("a recorded turn must not report IsZero")
	}
}

// The agent's own count wins, unless it is absent or covers visibly less than
// the turn streamed — Devin reports only its last model request.
func TestGeneratedTokens(t *testing.T) {
	for _, tc := range []struct {
		streamed, reported, want int
		estimated                bool
	}{
		{streamed: 200, reported: 900, want: 900},
		{streamed: 110, reported: 100, want: 100},
		{streamed: 450, reported: 223, want: 450, estimated: true},
		{streamed: 40, reported: 0, want: 40, estimated: true},
		{},
	} {
		got, estimated := AgentTurnTelemetry{StreamedTokens: tc.streamed}.GeneratedTokens(tc.reported)
		if got != tc.want || estimated != tc.estimated {
			t.Errorf("streamed %d reported %d = %d %v, want %d %v", tc.streamed, tc.reported, got, estimated, tc.want, tc.estimated)
		}
	}
}
