package repoconversation

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func saveSidekick(t *testing.T, repo *ConversationRepository, id, lead string) {
	t.Helper()
	conv := newConv(t, id)
	if err := conv.SetSidekickOf(lead); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

func TestSidekickLookupUsesIndexAndIgnoresUnrelatedCorruptMeta(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "side", "lead")
	// An unrelated corrupt record must not break the lead's sidekick lookup:
	// the lookup reads the index and the sidekick's own record, never a scan.
	if err := repo.Save(t.Context(), newConv(t, "other")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.convDir("other"), metaFile), []byte(`{"id":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, ok, err := repo.Sidekick(t.Context(), "lead")
	if err != nil || !ok || info.ID != "side" || info.SidekickOf != "lead" {
		t.Fatalf("Sidekick = %+v ok=%v err=%v", info, ok, err)
	}
	if _, err := repo.List(t.Context()); err == nil {
		t.Fatal("the corrupt unrelated room still breaks List itself; the lookup must not depend on List")
	}
}

func TestSecondSidekickForOneLeadIsConflict(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "side1", "lead")
	conv := newConv(t, "side2")
	if err := conv.SetSidekickOf("lead"); err != nil {
		t.Fatal(err)
	}
	err := repo.Save(t.Context(), conv)
	if err == nil || apperror.As(err).StatusCode() != 409 {
		t.Fatalf("second sidekick err = %v, want 409", err)
	}
	info, ok, err := repo.Sidekick(t.Context(), "lead")
	if err != nil || !ok || info.ID != "side1" {
		t.Fatalf("index after conflict = %+v ok=%v err=%v", info, ok, err)
	}
}

func TestConcurrentSecondSidekickHasOneWinner(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, id := range []string{"side1", "side2"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			conv := newConv(t, id)
			if err := conv.SetSidekickOf("lead"); err != nil {
				errs <- err
				return
			}
			errs <- repo.Save(t.Context(), conv)
		}(id)
	}
	wg.Wait()
	close(errs)
	conflicts, successes := 0, 0
	for err := range errs {
		if err == nil {
			successes++
		} else if apperror.As(err).StatusCode() == 409 {
			conflicts++
		} else {
			t.Fatalf("unexpected save error: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d, want one of each", successes, conflicts)
	}
	if _, ok, err := repo.Sidekick(t.Context(), "lead"); err != nil || !ok {
		t.Fatalf("winner lookup ok=%v err=%v", ok, err)
	}
}

func TestSidekickIndexRebuildsAndDropsStaleEntries(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "lead")); err != nil {
		t.Fatal(err)
	}
	saveSidekick(t, repo, "side", "lead")
	// Pre-index data: remove the index and let the first lookup derive it
	// from the room records.
	if err := os.Remove(filepath.Join(repo.path, sidekickIndexFile)); err != nil {
		t.Fatal(err)
	}
	if info, ok, err := repo.Sidekick(t.Context(), "lead"); err != nil || !ok || info.ID != "side" {
		t.Fatalf("rebuilt lookup = %+v ok=%v err=%v", info, ok, err)
	}
	// A crash between deleting the room and writing the index leaves a stale
	// value. The validating lookup drops it instead of naming a ghost.
	if err := os.RemoveAll(repo.convDir("side")); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := repo.Sidekick(t.Context(), "lead"); err != nil || ok {
		t.Fatalf("stale lookup ok=%v err=%v", ok, err)
	}
	raw, err := os.ReadFile(filepath.Join(repo.path, sidekickIndexFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "side") {
		t.Fatalf("stale sidekick still indexed: %s", raw)
	}
}
