package job

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The fusion cursor triple is the wait's per-turn input record: every
// accepted steer takes the next sequence, FusionArrival answers only what
// is newer than the caller's cursor, and the cursor moves only when a wait
// acknowledges a release. A refused submission writes none of it.
func TestSteeringFusionArrivalCursor(t *testing.T) {
	box := NewSteeringInput()
	if got := box.FusionCursor(); got != 0 {
		t.Fatalf("cursor = %d, want 0 before any release", got)
	}
	if got := box.FusionArrival(0); got.Seq != 0 {
		t.Fatalf("arrival = %+v, want none before any steer", got)
	}

	in := valueobject.UserInput{Text: "first steer", InputID: "req-1"}
	if _, err := box.SubmitBefore(in, 0, nil); err != nil {
		t.Fatal(err)
	}
	got := box.FusionArrival(0)
	if got.Seq != 1 || got.Via != "steer" || got.InputID != "req-1" || got.Preview != "first steer" || got.Source != "owner" {
		t.Fatalf("arrival = %+v, want the first steer", got)
	}
	// A cursor at or past the sequence hides it; an older one still sees it.
	if got := box.FusionArrival(1); got.Seq != 0 {
		t.Fatalf("arrival after 1 = %+v, want none", got)
	}
	if got := box.FusionArrival(0); got.Seq != 1 {
		t.Fatalf("arrival after 0 = %+v, want seq 1", got)
	}

	// The cursor only moves on acknowledge, and only forward.
	box.AcknowledgeFusionArrival(1)
	if got := box.FusionCursor(); got != 1 {
		t.Fatalf("cursor = %d, want 1", got)
	}
	box.AcknowledgeFusionArrival(1)
	if got := box.FusionCursor(); got != 1 {
		t.Fatalf("cursor = %d, want it to stay 1", got)
	}

	if _, err := box.SubmitBefore(valueobject.UserInput{Text: "second steer", InputID: "req-2"}, 0, nil); err != nil {
		t.Fatal(err)
	}
	got = box.FusionArrival(1)
	if got.Seq != 2 || got.InputID != "req-2" {
		t.Fatalf("arrival after 1 = %+v, want the second steer", got)
	}
	// The newest still-valid arrival answers: seq 2 hides seq 1 for a
	// cursor that never saw it, exactly as the wait's count reads it.
	if got := box.FusionArrival(0); got.Seq != 2 {
		t.Fatalf("arrival after 0 = %+v, want the latest seq 2", got)
	}
}

// A recalled steer is never an arrival the wait may release on: the
// newest still-valid one answers instead, and when none is left the
// mailbox reads empty. The receipt-free push path is an arrival too —
// owner-sourced, via steer — and a popLast withdrawal hides it the same
// way.
func TestSteeringFusionArrivalSkipsRecalled(t *testing.T) {
	box := NewSteeringInput()
	r1, err := box.SubmitBefore(valueobject.UserInput{Text: "first steer", InputID: "req-1"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := box.SubmitBefore(valueobject.UserInput{Text: "second steer", InputID: "req-2"}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !box.Recall(r2) {
		t.Fatal("the second steer could not be recalled")
	}
	if got := box.FusionArrival(0); got.Seq != 1 || got.InputID != "req-1" || got.Preview != "first steer" {
		t.Fatalf("arrival = %+v, want the earlier still-valid steer", got)
	}
	if !box.Recall(r1) {
		t.Fatal("the first steer could not be recalled")
	}
	if got := box.FusionArrival(0); got.Seq != 0 {
		t.Fatalf("arrival = %+v, want none once every steer was recalled", got)
	}
	// A cursor past the recalled seq still sees nothing newer.
	if got := box.FusionArrival(2); got.Seq != 0 {
		t.Fatalf("arrival after 2 = %+v, want none", got)
	}

	// The push path records an owner-sourced steer arrival with no
	// receipt; popping it withdraws the arrival like a recall does.
	if !box.push("cli steer") {
		t.Fatal("push refused on an open mailbox")
	}
	got := box.FusionArrival(0)
	if got.Seq != 3 || got.Via != "steer" || got.Source != "owner" || got.Preview != "cli steer" || got.InputID != "" {
		t.Fatalf("push arrival = %+v, want the receipt-free steer", got)
	}
	text, ok := box.popLast()
	if !ok || text != "cli steer" {
		t.Fatalf("popLast = %q, %v, want the pushed text", text, ok)
	}
	if got := box.FusionArrival(0); got.Seq != 0 {
		t.Fatalf("arrival = %+v, want none after the push was popped", got)
	}
}

// A submission the mailbox refuses — full, sealed, or a recorded input
// missing its acceptance line — produces no arrival: the wait must never
// release on input that was never accepted.
func TestSteeringFusionArrivalSkipsRefusedSubmissions(t *testing.T) {
	box := NewSteeringInput()
	// Full: one pending input already waits under a limit of one.
	if _, err := box.SubmitBefore(valueobject.UserInput{Text: "waiting"}, 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := box.SubmitBefore(valueobject.UserInput{Text: "one too many"}, 1, nil); err != ErrMailboxFull {
		t.Fatalf("second submit = %v, want ErrMailboxFull", err)
	}
	if got := box.FusionArrival(0); got.Seq != 1 || got.Preview != "waiting" {
		t.Fatalf("arrival = %+v, want only the accepted input", got)
	}

	// Recorded without its acceptance record: refused before buffering.
	if _, err := box.SubmitBefore(valueobject.UserInput{Text: "relayed", Relay: &valueobject.Relay{}}, 0, nil); err != ErrRelayRecordMissing {
		t.Fatalf("recordless relay = %v, want ErrRelayRecordMissing", err)
	}
	if got := box.FusionArrival(0); got.Seq != 1 {
		t.Fatalf("arrival = %+v, want seq still 1", got)
	}

	// Sealed: the turn stopped reading, so nothing more is accepted.
	for _, e := range box.seal() {
		_ = e
	}
	if _, err := box.SubmitBefore(valueobject.UserInput{Text: "too late"}, 0, nil); err != ErrMailboxClosed {
		t.Fatalf("sealed submit = %v, want ErrMailboxClosed", err)
	}
	if got := box.FusionArrival(0); got.Seq != 1 {
		t.Fatalf("arrival = %+v, want seq still 1", got)
	}
}
