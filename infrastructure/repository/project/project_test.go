package repoproject

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func TestListOrdersPinnedThenNameThenID(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	now := time.Now()
	rows := []struct {
		id     string
		name   string
		pinned bool
	}{
		{"p_zpinned", "zzPinned", true},
		{"p_apinned", "aaPinned", true},
		{"p_aaa", "Zulu", false},
		{"p_alpha", "alpha", false},
		{"p_same_b", "same", false},
		{"p_same_a", "same", false},
	}
	for _, row := range rows {
		p, err := aggregate.NewProject(row.id, row.name, []string{"/tmp"}, now)
		if err != nil {
			t.Fatal(err)
		}
		p.SetPinned(row.pinned)
		if err := repo.Create(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"p_apinned", "p_zpinned", "p_alpha", "p_same_a", "p_same_b", "p_aaa"}
	if len(got) != len(want) {
		t.Fatalf("len(order) = %d, want %d: %+v", len(got), len(want), got)
	}
	for i, id := range want {
		if got[i].ID() != id {
			t.Fatalf("order[%d] = %s, want %s; full order %v", i, got[i].ID(), id, ids(got))
		}
	}
}

func ids(list []aggregate.Project) []string {
	out := make([]string, len(list))
	for i, p := range list {
		out[i] = p.ID()
	}
	return out
}
