package repomcpserver

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	repostore "github.com/jahrulnr/nusashell/infrastructure/repository/store"
	rootmigration "github.com/jahrulnr/nusashell/migration"
)

func TestImportRoundTripDigestAndConflict(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := repostore.Open(ctx, filepath.Join(dir, "test.db"), rootmigration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	repo := New(db, secrets)

	created := time.UnixMilli(1700000000001).UTC()
	updated := time.UnixMilli(1700000000101).UTC()
	server, err := aggregate.NewMCPServer("mcp_test123", "alpha", created)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.SetStdio("npx", []string{"serve"}, map[string]string{"KEY": "value-one"}); err != nil {
		t.Fatal(err)
	}
	server.SetEnabled(true)
	server.Restore(created, updated)
	if err := repo.Import(ctx, server); err != nil {
		t.Fatalf("Import: %v", err)
	}
	got, err := repo.Get(ctx, "mcp_test123")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Env()["KEY"] != "value-one" {
		t.Fatalf("env = %v", got.Env())
	}
	if !got.CreatedAt().Equal(created) || !got.UpdatedAt().Equal(updated) {
		t.Fatalf("timestamps = %v/%v", got.CreatedAt(), got.UpdatedAt())
	}
	stored, err := secrets.Get(ctx, "mcp/mcp_test123")
	if err != nil {
		t.Fatal(err)
	}
	if stored == "" || len(stored) < 10 {
		t.Fatalf("stored values missing: %q", stored)
	}
	digest1, err := repo.ImportDigest(ctx, "mcp_test123")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(ctx, server); err != nil {
		t.Fatalf("identical re-import must be a no-op: %v", err)
	}
	digest2, _ := repo.ImportDigest(ctx, "mcp_test123")
	if digest1 != digest2 {
		t.Fatal("digest unstable")
	}
	other, err := aggregate.NewMCPServer("mcp_test123", "alpha", created)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.SetStdio("different", nil, nil); err != nil {
		t.Fatal(err)
	}
	other.SetEnabled(true)
	other.Restore(created, updated)
	if err := repo.Import(ctx, other); !errors.Is(err, ErrMCPServerImportConflict) {
		t.Fatalf("err = %v, want conflict", err)
	}
}

// A committed write announces itself once — the server id and whether it
// was a delete — while a refused write or a no-op import announces nothing.
func TestChangeNotices(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := repostore.Open(ctx, filepath.Join(dir, "test.db"), rootmigration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	repo := New(db, secrets)

	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	repo.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })

	server, err := aggregate.NewMCPServer("mcp_n1", "alpha", time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := server.SetStdio("npx", []string{"serve"}, map[string]string{"KEY": "value-one"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, server); err != nil {
		t.Fatal(err)
	}
	// A duplicate name is refused and announces nothing.
	dup, err := aggregate.NewMCPServer("mcp_n2", "alpha", time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, dup); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("duplicate create = %v, want 409", err)
	}
	stored, err := repo.Get(ctx, "mcp_n1")
	if err != nil {
		t.Fatal(err)
	}
	readAt := stored.UpdatedAt()
	stored.SetEnabled(true)
	stored.Touch(readAt.Add(time.Second))
	if err := repo.Update(ctx, stored, readAt); err != nil {
		t.Fatal(err)
	}
	// A stale readAt is refused and announces nothing.
	if err := repo.Update(ctx, stored, readAt); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("stale update = %v, want 409", err)
	}
	// An identical re-import is a no-op; a conflicting one is refused.
	if err := repo.Import(ctx, stored); err != nil {
		t.Fatalf("identical import: %v", err)
	}
	conflict, err := aggregate.NewMCPServer("mcp_n1", "alpha", time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := conflict.SetStdio("different", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.Import(ctx, conflict); !errors.Is(err, ErrMCPServerImportConflict) {
		t.Fatalf("conflicting import = %v, want conflict", err)
	}
	if err := repo.Delete(ctx, "mcp_missing"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing delete = %v, want 404", err)
	}
	want := notice{"mcp_n1", false}
	if len(got) != 2 || got[0] != want || got[1] != want {
		t.Fatalf("notices = %+v, want two mcp_n1 writes", got)
	}
	if err := repo.Delete(ctx, "mcp_n1"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2] != (notice{"mcp_n1", true}) {
		t.Fatalf("delete notice = %+v, want mcp_n1 deleted", got)
	}
}
