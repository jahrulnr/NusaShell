package entity

import (
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

var at = time.UnixMilli(1_800_000_000_000)

func newInput(t *testing.T) AcceptedInput {
	t.Helper()
	rec, err := NewAcceptedInput("in_1", "c_1", "g_1", "web", "", "hello", `{"effort":"high"}`, []string{"up_1"}, at)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestNewAcceptedInputValidates(t *testing.T) {
	if _, err := NewAcceptedInput("", "c_1", "g_1", "web", "", "x", "", nil, at); err == nil {
		t.Fatal("empty input id accepted")
	}
	if _, err := NewAcceptedInput("in", "", "g_1", "web", "", "x", "", nil, at); err == nil {
		t.Fatal("empty room id accepted")
	}
	if _, err := NewAcceptedInput("in", "c_1", "", "web", "", "x", "", nil, at); err == nil {
		t.Fatal("empty generation accepted")
	}
	if _, err := NewAcceptedInput("in", "c_1", "g_1", "", "", "x", "", nil, at); err == nil {
		t.Fatal("empty origin accepted")
	}
	if _, err := NewAcceptedInput("in", "c_1", "g_1", "web", "", "x", "", nil, time.Time{}); err == nil {
		t.Fatal("zero acceptance time accepted")
	}
	rec := newInput(t)
	if rec.Status() != enum.InputStatusWaiting {
		t.Fatalf("a fresh record is born waiting, got %s", rec.Status())
	}
}

// TestEveryIllegalMoveIsRefused drives each transition against every
// status it must refuse — the entity alone owns legality.
func TestEveryIllegalMoveIsRefused(t *testing.T) {
	statuses := []enum.InputStatus{
		enum.InputStatusWaiting, enum.InputStatusClaimed, enum.InputStatusHeld,
		enum.InputStatusPersisted, enum.InputStatusRecalled,
	}
	moves := []struct {
		name string
		fn   func(*AcceptedInput) error
		ok   map[enum.InputStatus]bool
	}{
		{"claim", func(i *AcceptedInput) error { return i.Claim("w", at) }, map[enum.InputStatus]bool{enum.InputStatusWaiting: true}},
		{"persist", func(i *AcceptedInput) error { return i.Persist(at) }, map[enum.InputStatus]bool{enum.InputStatusClaimed: true}},
		{"recall", func(i *AcceptedInput) error { return i.Recall(at) }, map[enum.InputStatus]bool{enum.InputStatusWaiting: true, enum.InputStatusHeld: true}},
		{"hold", func(i *AcceptedInput) error { return i.Hold(at, enum.InputHoldReasonAged) }, map[enum.InputStatus]bool{enum.InputStatusWaiting: true}},
		{"resume", func(i *AcceptedInput) error { return i.Resume() }, map[enum.InputStatus]bool{enum.InputStatusHeld: true}},
		{"release", func(i *AcceptedInput) error { return i.ReleaseClaim() }, map[enum.InputStatus]bool{enum.InputStatusClaimed: true}},
	}
	for _, status := range statuses {
		for _, move := range moves {
			rec := newInput(t)
			rec.status = status // test drives the stored state directly
			err := move.fn(&rec)
			if move.ok[status] {
				if err != nil {
					t.Fatalf("%s from %s must be legal: %v", move.name, status, err)
				}
			} else if !errors.Is(err, ErrInputTransition) {
				t.Fatalf("%s from %s must refuse with ErrInputTransition, got %v", move.name, status, err)
			}
		}
	}
}

func TestLifecycleHappyPaths(t *testing.T) {
	// waiting → claimed → persisted drops the body, keeps the hash inputs.
	rec := newInput(t)
	if err := rec.Claim("w_1", at); err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusClaimed || rec.ClaimID() != "w_1" {
		t.Fatalf("claim: %+v", rec)
	}
	if err := rec.Persist(at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if rec.Status() != enum.InputStatusPersisted || !rec.Terminal() {
		t.Fatalf("persist: %s", rec.Status())
	}
	if rec.Text() != "" || rec.Payload() != "" || len(rec.Attachments()) != 0 {
		t.Fatal("persisted record must drop its body")
	}
	if rec.ResolvedAt().IsZero() {
		t.Fatal("persisted record must stamp resolved_at")
	}

	// waiting → held → waiting round-trips; held_at survives resume.
	h := newInput(t)
	h.acceptedAt = at.Add(-HoldAfter - time.Minute)
	if !h.DueForHold(at) {
		t.Fatal("aged waiting input is due for hold")
	}
	if err := h.Hold(at, enum.InputHoldReasonAged); err != nil {
		t.Fatal(err)
	}
	if h.Status() != enum.InputStatusHeld || h.HeldAt() != at {
		t.Fatalf("hold: %s %v", h.Status(), h.HeldAt())
	}
	if h.DueForHold(at.Add(time.Hour)) {
		t.Fatal("a held record is not due — it already held")
	}
	if err := h.Resume(); err != nil {
		t.Fatal(err)
	}
	if h.Status() != enum.InputStatusWaiting || h.HeldAt() != at {
		t.Fatalf("resume: %s heldAt=%v", h.Status(), h.HeldAt())
	}
	if h.DueForHold(at.Add(2 * HoldAfter)) {
		t.Fatal("a resumed record must never re-hold")
	}

	// claimed → waiting recovery clears the claim identity.
	c := newInput(t)
	if err := c.Claim("w_1", at); err != nil {
		t.Fatal(err)
	}
	if err := c.ReleaseClaim(); err != nil {
		t.Fatal(err)
	}
	if c.Status() != enum.InputStatusWaiting || c.ClaimID() != "" {
		t.Fatalf("release: %s claim=%q", c.Status(), c.ClaimID())
	}

	// waiting → recalled drops the body too.
	r := newInput(t)
	if err := r.Recall(at); err != nil {
		t.Fatal(err)
	}
	if r.Status() != enum.InputStatusRecalled || r.Text() != "" || !r.Terminal() {
		t.Fatalf("recall: %s", r.Status())
	}
}

func TestBytesAndDedupeShape(t *testing.T) {
	rec := newInput(t)
	if rec.Bytes() <= InputRecordOverhead {
		t.Fatalf("bytes must count body and metadata: %d", rec.Bytes())
	}
	// Two records differing only in payload hash differently — the repo
	// feeds PayloadHash at accept; here we assert the inputs exist.
	if rec.InputID() != "in_1" || rec.RoomGeneration() != "g_1" || rec.Origin() != "web" {
		t.Fatalf("identity: %+v", rec)
	}
}
