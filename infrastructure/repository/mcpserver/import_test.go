package repomcpserver

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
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
