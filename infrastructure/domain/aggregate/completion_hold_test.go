package aggregate

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The completion hold is room state beside the outcome triple: a public
// 4xx/5xx failure raises it, only the owner's own completed turn lowers it,
// and hydration replays the stored value rather than re-deriving it.
func TestCompletionHold(t *testing.T) {
	if mustConv(t).CompletionHeld() {
		t.Fatal("a new conversation holds completions")
	}

	for _, tc := range []struct {
		name   string
		status int
		want   bool
	}{
		{"public 500", 500, true},
		{"public 404", 404, true},
		{"no public status", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mustConv(t)
			c.Fail(valueobject.TurnFailure{Status: tc.status})
			if got := c.CompletionHeld(); got != tc.want {
				t.Fatalf("CompletionHeld = %v, want %v", got, tc.want)
			}
		})
	}

	c := mustConv(t)
	c.Fail(valueobject.TurnFailure{Status: 500})
	c.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseUser})
	if !c.CompletionHeld() {
		t.Fatal("an interruption lifted the hold")
	}
	c.SetTerminal("running")
	if !c.CompletionHeld() {
		t.Fatal("a running terminal lifted the hold")
	}

	c.Complete(false)
	if c.Terminal() != "completed" || !c.CompletionHeld() {
		t.Fatalf("machine completion = %q held %v, want completed and held", c.Terminal(), c.CompletionHeld())
	}
	c.Complete(true)
	if c.Terminal() != "completed" || c.CompletionHeld() {
		t.Fatalf("owner completion = %q held %v, want completed and released", c.Terminal(), c.CompletionHeld())
	}

	c = mustConv(t)
	c.RestoreCompletionHold(true)
	if !c.CompletionHeld() {
		t.Fatal("RestoreCompletionHold(true) did not hold")
	}
	c.RestoreCompletionHold(false)
	if c.CompletionHeld() {
		t.Fatal("RestoreCompletionHold(false) still held")
	}
}
