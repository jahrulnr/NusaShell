package repoconversation

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The completion hold is stored outcome state: it round-trips through both
// the outcome-only write and the full Save, and Info projects it for the
// wake gate.
func TestCompletionHoldRoundTrip(t *testing.T) {
	ctx := t.Context()
	repo := NewConversationRepository(t.TempDir())
	conv := mustConv(t, "c_hold")
	if err := repo.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	conv.Fail(valueobject.TurnFailure{Status: 500, Message: "upstream gone", At: time.Now()})
	if err := repo.SaveOutcome(ctx, conv); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.Load(ctx, "c_hold")
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.CompletionHeld() {
		t.Fatal("SaveOutcome dropped the completion hold")
	}
	info, err := repo.Info(ctx, "c_hold")
	if err != nil {
		t.Fatal(err)
	}
	if !info.CompletionWakeHeld() {
		t.Fatal("Info does not report the held completions")
	}

	// The owner's own completed turn releases it through the same write.
	loaded.Complete(true)
	if err := repo.SaveOutcome(ctx, loaded); err != nil {
		t.Fatal(err)
	}
	loaded, err = repo.Load(ctx, "c_hold")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CompletionHeld() {
		t.Fatal("owner completion kept the hold")
	}
	info, err = repo.Info(ctx, "c_hold")
	if err != nil {
		t.Fatal(err)
	}
	if info.CompletionWakeHeld() {
		t.Fatal("Info still reports held completions after the owner's turn")
	}
}

// The full Save carries the hold too — metaFor projects it like the rest of
// the outcome state.
func TestCompletionHoldFullSave(t *testing.T) {
	ctx := t.Context()
	repo := NewConversationRepository(t.TempDir())
	conv := mustConv(t, "c_hold_save")
	conv.Fail(valueobject.TurnFailure{Status: 503, Message: "offline", At: time.Now()})
	if err := repo.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.Load(ctx, "c_hold_save")
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.CompletionHeld() {
		t.Fatal("Save dropped the completion hold")
	}
}
