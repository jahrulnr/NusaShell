package repoconversation

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// SaveOutcome writes the terminal and its failure, nothing else: a turn's
// in-memory binding stays uncommitted.
func TestSaveOutcomeWritesOnlyTheOutcome(t *testing.T) {
	r := NewConversationRepository(t.TempDir())
	ctx := t.Context()
	conv, err := aggregate.NewConversation("c_out")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("stored")
	if err := r.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("trying")
	conv.Fail(valueobject.TurnFailure{Status: 502, Message: "upstream gone", At: time.Now()})
	if err := r.SaveOutcome(ctx, conv); err != nil {
		t.Fatal(err)
	}
	loaded, err := r.Load(ctx, "c_out")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ProviderID() != "stored" {
		t.Fatalf("provider = %q, SaveOutcome committed the binding", loaded.ProviderID())
	}
	if f, ok := loaded.Failure(); loaded.Terminal() != "failed" || !ok || f.Message != "upstream gone" {
		t.Fatalf("outcome = %q %+v %v", loaded.Terminal(), f, ok)
	}
	conv.SetTerminal("running")
	if err := r.SaveOutcome(ctx, conv); err != nil {
		t.Fatal(err)
	}
	// The stored word stays running — Info reports it verbatim — while
	// Load reads it the way a dead turn reads: interrupted by restart.
	info, err := r.Info(ctx, "c_out")
	if err != nil || info.Terminal != "running" {
		t.Fatalf("info terminal = %q (%v), want the stored running", info.Terminal, err)
	}
	loaded, err = r.Load(ctx, "c_out")
	if err != nil || loaded.Terminal() != "interrupted" {
		t.Fatalf("loaded terminal = %q (%v), want the synthesized interrupted", loaded.Terminal(), err)
	}
	if i, ok := loaded.Interruption(); !ok || i.Cause != enum.InterruptCauseRestart {
		t.Fatalf("loaded interruption = %+v %v, want restart", i, ok)
	}
	if _, ok := loaded.Failure(); ok {
		t.Fatal("a running outcome kept the old failure")
	}
	if err := r.SaveOutcome(ctx, mustConv(t, "c_missing")); err == nil {
		t.Fatal("SaveOutcome created a room it was never given")
	}
}

func mustConv(t *testing.T, id string) *aggregate.Conversation {
	t.Helper()
	c, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
