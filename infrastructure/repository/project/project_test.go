package repoproject

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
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

// A project's instructions survive the round trip as written — multiline
// text included — an edit replaces them, and an empty edit clears them. The
// import digest covers the column too: the same id with different
// instructions is a conflict, never a silent overwrite.
func TestProjectInstructionsRoundTripAndImportDigest(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	const text = "  Run go test ./... before you report.\n\nThen paste the tail.  "
	p, err := aggregate.NewProject("p_instr", "Instr", []string{"/var/tmp/instr"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetInstructions(text); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(t.Context(), p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Instructions() != text {
		t.Fatalf("stored instructions = %q, want them as written", got.Instructions())
	}
	readAt := got.UpdatedAt()
	if err := got.SetInstructions("second version"); err != nil {
		t.Fatal(err)
	}
	got.Touch(readAt.Add(time.Minute))
	if err := repo.Update(t.Context(), got, readAt); err != nil {
		t.Fatal(err)
	}
	got, err = repo.Get(t.Context(), p.ID())
	if err != nil || got.Instructions() != "second version" {
		t.Fatalf("after edit instructions = %q, %v", got.Instructions(), err)
	}
	readAt = got.UpdatedAt()
	if err := got.SetInstructions(""); err != nil {
		t.Fatal(err)
	}
	got.Touch(readAt.Add(time.Minute))
	if err := repo.Update(t.Context(), got, readAt); err != nil {
		t.Fatal(err)
	}
	listed, err := repo.List(t.Context())
	if err != nil || len(listed) != 1 || listed[0].Instructions() != "" {
		t.Fatalf("after clearing instructions = %+v, %v", listed, err)
	}

	// The digest is the import verification: same id, one instruction
	// byte different, is a conflict.
	created := time.UnixMilli(1712345678901).UTC()
	imported, err := aggregate.NewProject("p_imp_instr", "Imported", []string{"/var/tmp/imported"}, created)
	if err != nil {
		t.Fatal(err)
	}
	if err := imported.SetInstructions("first"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(t.Context(), imported, created, created); err != nil {
		t.Fatal(err)
	}
	digest, err := repo.ImportDigest(t.Context(), imported.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(t.Context(), imported, created, created); err != nil {
		t.Fatalf("identical re-import must be a no-op: %v", err)
	}
	differs, err := aggregate.NewProject(imported.ID(), "Imported", []string{"/var/tmp/imported"}, created)
	if err != nil {
		t.Fatal(err)
	}
	if err := differs.SetInstructions("second"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(t.Context(), differs, created, created); !errors.Is(err, ErrProjectImportConflict) {
		t.Fatalf("re-import of different instructions = %v, want import conflict", err)
	}
	again, err := repo.ImportDigest(t.Context(), imported.ID())
	if err != nil || again != digest {
		t.Fatalf("a refused import changed the stored digest: %q vs %q (%v)", again, digest, err)
	}
}

// The memory-gate columns did not exist when NusaMation import digests first
// shipped. Their default enabled state is the only meaning a released row
// could have, so it must keep the released digest byte-for-byte; only an
// owner-changed gate extends the canonical encoding.
func TestImportDigestKeepsReleasedDefaultMemoryGateEncoding(t *testing.T) {
	const releasedDefault = "1be996feabd0313d6e01598c5875654916fa60ca8bc8ffe2f74dfa3f8f602499"
	created := int64(1712345678901000000)
	foldersJSON := `["/var/tmp/imported-memory"]`
	base := digestProjectValues("p_imp_memory", "Imported", foldersJSON, false, created, created, "", true, true, false)
	if base != releasedDefault {
		t.Fatalf("default memory gates changed the released project digest: %q, want %q", base, releasedDefault)
	}
	seen := map[string]bool{}
	for _, gates := range [][2]bool{{false, true}, {true, false}, {false, false}} {
		got := digestProjectValues("p_imp_memory", "Imported", foldersJSON, false, created, created, "", gates[0], gates[1], false)
		if got == releasedDefault {
			t.Fatalf("memory gates %v collided with the released default digest", gates)
		}
		if seen[got] {
			t.Fatalf("memory gates %v collided with another non-default digest", gates)
		}
		seen[got] = true
	}
}

// Memory gates default on for a new project, survive create/update/list as
// independent values, and participate in the import digest: a same-id import
// whose gate differs is a conflict, never a silent overwrite.
func TestProjectMemoryGatesRoundTripAndImportDigest(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	p, err := aggregate.NewProject("p_memory", "Memory", []string{"/var/tmp/memory"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !p.MemoryGlobalEnabled() || !p.MemoryProjectEnabled() {
		t.Fatalf("new project memory gates = %v/%v, want both on", p.MemoryGlobalEnabled(), p.MemoryProjectEnabled())
	}
	if err := repo.Create(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(t.Context(), p.ID())
	if err != nil || !got.MemoryGlobalEnabled() || !got.MemoryProjectEnabled() {
		t.Fatalf("stored gates = %v/%v, %v", got.MemoryGlobalEnabled(), got.MemoryProjectEnabled(), err)
	}
	readAt := got.UpdatedAt()
	got.SetMemoryGlobalEnabled(false)
	got.SetMemoryProjectEnabled(true)
	got.Touch(readAt.Add(time.Minute))
	if err := repo.Update(t.Context(), got, readAt); err != nil {
		t.Fatal(err)
	}
	listed, err := repo.List(t.Context())
	if err != nil || len(listed) != 1 || listed[0].MemoryGlobalEnabled() || !listed[0].MemoryProjectEnabled() {
		t.Fatalf("listed gates = %+v, %v", listed, err)
	}

	created := time.UnixMilli(1712345678901).UTC()
	imported, err := aggregate.NewProject("p_imp_memory", "Imported", []string{"/var/tmp/imported-memory"}, created)
	if err != nil {
		t.Fatal(err)
	}
	imported.SetMemoryGlobalEnabled(false)
	imported.SetMemoryProjectEnabled(true)
	if err := repo.Import(t.Context(), imported, created, created); err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(t.Context(), imported, created, created); err != nil {
		t.Fatalf("identical re-import must be a no-op: %v", err)
	}
	differs, err := aggregate.NewProject(imported.ID(), "Imported", []string{"/var/tmp/imported-memory"}, created)
	if err != nil {
		t.Fatal(err)
	}
	differs.SetMemoryGlobalEnabled(true)
	differs.SetMemoryProjectEnabled(true)
	if err := repo.Import(t.Context(), differs, created, created); !errors.Is(err, ErrProjectImportConflict) {
		t.Fatalf("re-import of different memory gates = %v, want import conflict", err)
	}
}

// A committed write announces itself once — the project id and whether it
// was a delete — while a refused write announces nothing.
func TestChangeNotices(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := New(db)
	ctx := t.Context()

	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	repo.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })

	p, err := aggregate.NewProject("prj_n1", "Notices", []string{"/tmp"}, time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	// A duplicate id is refused and announces nothing.
	dup, err := aggregate.NewProject("prj_n1", "Other", []string{"/tmp"}, time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, dup); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("duplicate create = %v, want 409", err)
	}
	stored, err := repo.Get(ctx, "prj_n1")
	if err != nil {
		t.Fatal(err)
	}
	readAt := stored.UpdatedAt()
	stored.Rename("Renamed")
	stored.Touch(readAt.Add(time.Second))
	if err := repo.Update(ctx, stored, readAt); err != nil {
		t.Fatal(err)
	}
	// A stale readAt is refused and announces nothing.
	if err := repo.Update(ctx, stored, readAt); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale update = %v, want 409", err)
	}
	// The restore-merge upsert announces once too.
	if err := repo.Merge(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, "prj_missing"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing delete = %v, want 404", err)
	}
	want := notice{"prj_n1", false}
	if len(got) != 3 || got[0] != want || got[1] != want || got[2] != want {
		t.Fatalf("notices = %+v, want three prj_n1 writes", got)
	}
	if err := repo.Delete(ctx, "prj_n1"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[3] != (notice{"prj_n1", true}) {
		t.Fatalf("delete notice = %+v, want prj_n1 deleted", got)
	}
}
