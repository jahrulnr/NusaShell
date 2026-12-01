package repoproject

import (
	"context"
	"errors"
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

func TestImportRoundTripDigestIdempotencyAndConflict(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	created := time.UnixMilli(1712345678901).UTC()
	updated := created.Add(1234 * time.Millisecond)
	project, err := aggregate.NewProject("prj_imported", "Imported", []string{"/var/tmp/project", "/var/tmp/project-extra"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	project.SetPinned(true)
	if err := repo.Import(t.Context(), project, created, updated); err != nil {
		t.Fatalf("Import: %v", err)
	}
	got, err := repo.Get(t.Context(), project.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Name() != "Imported" || !got.Pinned() || !got.CreatedAt().Equal(created) || !got.UpdatedAt().Equal(updated) {
		t.Fatalf("imported project = %+v", got)
	}
	if got.CreatedAt().Nanosecond()%1_000_000 != 0 || got.UpdatedAt().Nanosecond()%1_000_000 != 0 {
		t.Fatalf("timestamps lost millisecond precision: created=%s updated=%s", got.CreatedAt(), got.UpdatedAt())
	}
	list, err := repo.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID() != project.ID() || list[0].Primary() != "/var/tmp/project" || len(list[0].Extra()) != 1 {
		t.Fatalf("project list = %+v", list)
	}
	digest, err := repo.ImportDigest(t.Context(), project.ID())
	if err != nil {
		t.Fatal(err)
	}
	again, err := repo.ImportDigest(t.Context(), project.ID())
	if err != nil {
		t.Fatal(err)
	}
	if digest != again || len(digest) != 64 {
		t.Fatalf("digest is not stable/hex64: %q vs %q", digest, again)
	}
	if err := repo.Import(t.Context(), project, created, updated); err != nil {
		t.Fatalf("identical re-import must be a no-op: %v", err)
	}
	changed, err := aggregate.NewProject(project.ID(), "Changed", []string{"/var/tmp/project"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(t.Context(), changed, created, updated); !errors.Is(err, ErrProjectImportConflict) {
		t.Fatalf("different re-import error = %v, want import conflict", err)
	}
}
