package repoconversation

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// An interrupted turn's outcome is room metadata like the failure's: the
// cause and time survive the reload a client makes before it offers
// Continue, without becoming a history message.
func TestTurnInterruptionRoundTrip(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	conv := unsavedRoom(t)
	at := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	conv.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseUser, At: at})
	if err := repo.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Terminal() != "interrupted" {
		t.Fatalf("terminal = %q", loaded.Terminal())
	}
	interruption, ok := loaded.Interruption()
	if !ok || interruption.Cause != enum.InterruptCauseUser || !interruption.At.Equal(at) || interruption.Attempted {
		t.Fatalf("loaded interruption = %+v, %v", interruption, ok)
	}
	info, err := repo.Info(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.Interruption == nil || info.Interruption.Cause != enum.InterruptCauseUser || !info.Interruption.At.Equal(at) {
		t.Fatalf("info interruption = %+v", info.Interruption)
	}

	// A later outcome clears the stored interruption the way it clears a
	// stored failure.
	loaded.SetTerminal("completed")
	if _, ok := loaded.Interruption(); ok {
		t.Fatal("a non-interrupted terminal must clear the stored interruption")
	}

	// settleOutcome writes through SaveOutcome — the outcome triple must
	// survive that narrower write too.
	loaded.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseTransient, At: at})
	if err := repo.SaveOutcome(context.Background(), loaded); err != nil {
		t.Fatal(err)
	}
	again, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if interruption, ok := again.Interruption(); !ok || interruption.Cause != enum.InterruptCauseTransient {
		t.Fatalf("SaveOutcome interruption = %+v, %v", interruption, ok)
	}
}

// A stored running word is a turn the process died under without teardown:
// Load reads it as an interruption caused by the death, timestamped by the
// room's last write, with no boot-time write required.
func TestStoredRunningReadsAsDiedInterruption(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	conv := unsavedRoom(t)
	conv.SetTerminal("running")
	if err := repo.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Terminal() != "interrupted" {
		t.Fatalf("terminal = %q, want the synthesized interrupted", loaded.Terminal())
	}
	interruption, ok := loaded.Interruption()
	if !ok || interruption.Cause != enum.InterruptCauseDied || interruption.At.IsZero() {
		t.Fatalf("loaded interruption = %+v, %v; want died at the room's update time", interruption, ok)
	}

	// Info keeps the stored word — a live turn reads the same running —
	// and carries the same synthesis for the caller's liveness check.
	info, err := repo.Info(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.Terminal != "running" {
		t.Fatalf("info terminal = %q, want the stored running", info.Terminal)
	}
	if info.Interruption == nil || info.Interruption.Cause != enum.InterruptCauseDied || !info.Interruption.At.Equal(info.UpdatedAt) {
		t.Fatalf("info interruption = %+v; want died at %v", info.Interruption, info.UpdatedAt)
	}
}

// The room's resume pick round-trips through meta; inherit is the absent
// word, so only on and off are ever written.
func TestAutoContinueRoundTrip(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	conv := unsavedRoom(t)
	if conv.AutoContinue() != enum.AutoContinueInherit {
		t.Fatalf("unset pick = %q, want inherit", conv.AutoContinue())
	}
	if err := conv.SetAutoContinue(enum.AutoContinueOn); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.AutoContinue() != enum.AutoContinueOn || !loaded.AutoContinueOn(false) {
		t.Fatalf("loaded pick = %q on=%v", loaded.AutoContinue(), loaded.AutoContinueOn(false))
	}
	info, err := repo.Info(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if info.AutoContinue != enum.AutoContinueOn {
		t.Fatalf("info pick = %q", info.AutoContinue)
	}

	// An on pick resumes whatever the global says; inherit follows it.
	if !loaded.AutoContinueOn(false) || !loaded.AutoContinueOn(true) {
		t.Fatal("an on pick must resume under either global")
	}
	loaded.SetAutoContinue(enum.AutoContinueInherit)
	if loaded.AutoContinueOn(true) != true || loaded.AutoContinueOn(false) != false {
		t.Fatal("inherit must follow the global default")
	}
	if err := conv.SetAutoContinue(enum.AutoContinue("bogus")); err == nil {
		t.Fatal("an unknown pick must be refused")
	}
}

// The cause stamped on the partial reply rides the same message record as
// finishReason — a reload restores it beside the interrupted finish.
func TestMessageInterruptCauseRoundTrip(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	conv := unsavedRoom(t)
	reply, err := entity.NewMessage(enum.RoleAssistant, "half an answer")
	if err != nil {
		t.Fatal(err)
	}
	reply.SetFinishReason(enum.FinishReasonInterrupted)
	reply.SetInterruptCause(enum.InterruptCauseTransient)
	if err := repo.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(context.Background(), conv.ID(), reply); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	last := msgs[len(msgs)-1]
	if last.InterruptCause() != enum.InterruptCauseTransient {
		t.Fatalf("interruptCause = %q", last.InterruptCause())
	}
}

// The continuation chain is outcome state beside the triple: it round-trips
// through Save and through the narrower SaveOutcome, because a crash-loop
// budget that resets on reload protects nothing.
func TestContinueChainRoundTrip(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	conv := unsavedRoom(t)
	at := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	conv.Interrupt(valueobject.TurnInterruption{Cause: enum.InterruptCauseDied, At: at})
	conv.MarkContinueAttempted()
	conv.MarkContinueAttempted()
	if err := repo.Save(context.Background(), conv); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ContinueChain() != 2 {
		t.Fatalf("loaded chain = %d, want 2", loaded.ContinueChain())
	}

	// Marking one more attempt and saving through the outcome-only write
	// keeps both the chain and the record's attempted flag.
	loaded.MarkContinueAttempted()
	if err := repo.SaveOutcome(context.Background(), loaded); err != nil {
		t.Fatal(err)
	}
	again, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if again.ContinueChain() != 3 {
		t.Fatalf("SaveOutcome chain = %d, want 3", again.ContinueChain())
	}

	// A completed outcome resets the chain through the same write path.
	again.SetTerminal("completed")
	if err := repo.SaveOutcome(context.Background(), again); err != nil {
		t.Fatal(err)
	}
	done, err := repo.Load(context.Background(), conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if done.ContinueChain() != 0 {
		t.Fatalf("chain after completed = %d, want 0", done.ContinueChain())
	}
}
