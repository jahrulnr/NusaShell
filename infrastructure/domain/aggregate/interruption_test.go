package aggregate

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The interrupted outcome is room state beside the terminal word: it
// records why the turn was cut, and any later outcome clears it the way a
// non-failed terminal clears the stored failure.
func TestInterruptStoresCauseUntilNextOutcome(t *testing.T) {
	c := mustConv(t)
	at := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseRestart, At: at})
	if c.Terminal() != "interrupted" {
		t.Fatalf("terminal = %q", c.Terminal())
	}
	got, ok := c.Interruption()
	if !ok || got.Cause != enum.InterruptCauseRestart || !got.At.Equal(at) {
		t.Fatalf("interruption = %+v, %v", got, ok)
	}

	c.SetTerminal("completed")
	if _, ok := c.Interruption(); ok {
		t.Fatal("a completed terminal must clear the stored interruption")
	}

	c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseUser, At: at})
	c.Fail(valueobject.TurnFailure{Status: 500, Message: "boom", At: at})
	if _, ok := c.Interruption(); ok {
		t.Fatal("a failed terminal must clear the stored interruption")
	}
	if _, ok := c.Failure(); !ok {
		t.Fatal("the failure must stand")
	}

	// The outcomes are exclusive both ways: interrupting clears the failure.
	c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseTransient, At: at})
	if _, ok := c.Failure(); ok {
		t.Fatal("an interrupted terminal must clear the stored failure")
	}
}

// The room's resume pick is a tri-state: unset and inherit both read
// inherit, on and off override, and inherit resolves against whatever
// global the caller passes.
func TestAutoContinueTriState(t *testing.T) {
	c := mustConv(t)
	if c.AutoContinue() != enum.AutoContinueInherit || !c.AutoContinueOn(true) || c.AutoContinueOn(false) {
		t.Fatal("an unpicked room must inherit the global default")
	}
	for _, v := range []enum.AutoContinue{enum.AutoContinueOn, enum.AutoContinueOff, enum.AutoContinueInherit, ""} {
		if err := c.SetAutoContinue(v); err != nil {
			t.Fatalf("SetAutoContinue(%q): %v", v, err)
		}
	}
	if err := c.SetAutoContinue(enum.AutoContinueOn); err != nil {
		t.Fatal(err)
	}
	if c.AutoContinue() != enum.AutoContinueOn || !c.AutoContinueOn(false) {
		t.Fatal("on must resume under either global")
	}
	if err := c.SetAutoContinue(enum.AutoContinueOff); err != nil {
		t.Fatal(err)
	}
	if c.AutoContinue() != enum.AutoContinueOff || c.AutoContinueOn(true) {
		t.Fatal("off must never resume")
	}
	if err := c.SetAutoContinue(enum.AutoContinue("bogus")); err == nil {
		t.Fatal("an unknown pick must be refused")
	}
}

// A harness line is the runtime's own word — a nudge or a resume prompt —
// never the owner's first line, so it can never stand in for the message
// the room's default title was taken from.
func TestTitleIsDefaultIgnoresHarnessLine(t *testing.T) {
	c := mustConv(t)
	nudge, err := entity.NewMessage(enum.RoleUser, "Continue where you left off.")
	if err != nil {
		t.Fatal(err)
	}
	nudge.SetUserType(enum.LLMUserTypeHarness)
	c.Append(nudge)
	first, err := entity.NewMessage(enum.RoleUser, "hello there")
	if err != nil {
		t.Fatal(err)
	}
	c.Append(first)
	c.SetTitle("hello there")
	if !c.TitleIsDefault() {
		t.Fatal("the harness line must not be read as the owner's first line")
	}
}
