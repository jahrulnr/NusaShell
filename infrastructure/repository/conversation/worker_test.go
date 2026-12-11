package repoconversation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func saveWorker(t *testing.T, repo *ConversationRepository, id, parent, group string) {
	t.Helper()
	conv := newConv(t, id)
	if err := conv.SetWorker(parent, group, enum.WorkerEnvelopeRead, true); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

func TestWorkersListsAParentsWorkersInSpawnOrder(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "parent")); err != nil {
		t.Fatal(err)
	}
	saveWorker(t, repo, "w1", "parent", "audit")
	saveWorker(t, repo, "w2", "parent", "audit")
	saveWorker(t, repo, "w3", "other", "")

	workers, err := repo.Workers(t.Context(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	if len(workers) != 2 || workers[0].ID != "w1" || workers[1].ID != "w2" {
		t.Fatalf("Workers(parent) = %+v", workers)
	}
	for _, w := range workers {
		if w.WorkerOf != "parent" || w.WorkerGroup != "audit" || w.WorkerEnvelope != enum.WorkerEnvelopeRead || !w.WorkerNotify {
			t.Fatalf("worker info = %+v", w)
		}
	}
	others, err := repo.Workers(t.Context(), "other")
	if err != nil || len(others) != 1 || others[0].ID != "w3" {
		t.Fatalf("Workers(other) = %+v err=%v", others, err)
	}
}

func TestWorkerIndexRebuildsAndDropsStaleAndDeletedEntries(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	if err := repo.Save(t.Context(), newConv(t, "parent")); err != nil {
		t.Fatal(err)
	}
	saveWorker(t, repo, "w1", "parent", "")
	// Pre-index data: remove the index and let the first lookup derive it.
	if err := os.Remove(filepath.Join(repo.path, workerIndexFile)); err != nil {
		t.Fatal(err)
	}
	workers, err := repo.Workers(t.Context(), "parent")
	if err != nil || len(workers) != 1 || workers[0].ID != "w1" {
		t.Fatalf("rebuilt Workers = %+v err=%v", workers, err)
	}
	// A deleted worker leaves the parent's list.
	if err := repo.Delete(t.Context(), "w1"); err != nil {
		t.Fatal(err)
	}
	workers, err = repo.Workers(t.Context(), "parent")
	if err != nil || len(workers) != 0 {
		t.Fatalf("Workers after delete = %+v err=%v", workers, err)
	}
	raw, err := os.ReadFile(filepath.Join(repo.path, workerIndexFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "w1") {
		t.Fatalf("deleted worker still indexed: %s", raw)
	}
}
