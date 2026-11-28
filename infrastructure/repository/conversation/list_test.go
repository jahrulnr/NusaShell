package repoconversation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

func TestListOrdersPinnedThenUpdatedAtThenID(t *testing.T) {
	repo := NewConversationRepository(t.TempDir())
	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	rows := []struct {
		id      string
		pinned  bool
		updated time.Time
	}{
		{"c_p_old", true, base},
		{"c_p_new", true, base.Add(3 * time.Hour)},
		{"c_u_new", false, base.Add(4 * time.Hour)},
		{"c_u_tie_b", false, base.Add(2 * time.Hour)},
		{"c_u_tie_a", false, base.Add(2 * time.Hour)},
	}
	for _, row := range rows {
		conv, err := aggregate.NewConversation(row.id)
		if err != nil {
			t.Fatal(err)
		}
		conv.SetPinned(row.pinned)
		if err := repo.Save(t.Context(), conv); err != nil {
			t.Fatal(err)
		}
		writeMetaAt(t, repo, row.id, row.updated)
	}
	got, err := repo.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"c_p_new", "c_p_old", "c_u_new", "c_u_tie_a", "c_u_tie_b"}
	if len(got) != len(want) {
		t.Fatalf("len(order) = %d, want %d: %+v", len(got), len(want), got)
	}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("order[%d] = %s, want %s; full order %+v", i, got[i].ID, id, got)
		}
	}
}

func writeMetaAt(t *testing.T, repo *ConversationRepository, id string, at time.Time) {
	t.Helper()
	// writeMetaFile always stamps UpdatedAt with time.Now, so the fixture
	// writes the record directly to control the ordering input.
	meta, err := repo.readMeta(id)
	if err != nil {
		t.Fatal(err)
	}
	meta.UpdatedAt = at
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo.convDir(id), metaFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
