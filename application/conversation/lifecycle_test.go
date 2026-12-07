package appconversation

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// running is stored while a turn is under way. Read with the turn gone, the
// process died under it: interrupted, never idle.
func TestStoredRunningWithoutALiveTurnIsInterrupted(t *testing.T) {
	if got := Lifecycle(false, false, true, TerminalRunning); got != LifecycleInterrupted {
		t.Fatalf("stored running, no live turn = %s, want interrupted", got)
	}
	if got := Lifecycle(true, false, true, TerminalRunning); got != LifecycleRunning {
		t.Fatalf("stored running, live turn = %s, want running", got)
	}
}

// A history whose last assistant line asked for tools has no reply after
// it: that turn was cut, not completed.
func TestTerminalFromMessagesReadsAToolRequestAsInterrupted(t *testing.T) {
	line := func(reason enum.FinishReason) []entity.Message {
		m, err := entity.NewMessage(enum.RoleAssistant, "x")
		if err != nil {
			t.Fatal(err)
		}
		m.SetFinishReason(reason)
		return []entity.Message{m}
	}
	for reason, want := range map[enum.FinishReason]string{
		enum.FinishReasonToolCalls:   TerminalInterrupted,
		enum.FinishReasonInterrupted: TerminalInterrupted,
		enum.FinishReasonStop:        TerminalCompleted,
		enum.FinishReasonLength:      TerminalCompleted,
	} {
		if got := TerminalFromMessages(line(reason)); got != want {
			t.Fatalf("%s = %q, want %q", reason, got, want)
		}
	}
}
