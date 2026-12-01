package repobrowserhistory

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	repostore "github.com/jahrulnr/nusashell/infrastructure/repository/store"
	rootmigration "github.com/jahrulnr/nusashell/migration"
)

func testDB(t *testing.T) *Repository {
	t.Helper()
	db, err := repostore.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"), rootmigration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func TestImportRoundTripDigestConflict(t *testing.T) {
	ctx := context.Background()
	repo := testDB(t)
	at := time.UnixMilli(1700000000000)
	if err := repo.Import(ctx, "default", "https://x.test", "X", 5, at); err != nil {
		t.Fatal(err)
	}
	visits, err := repo.Search(ctx, "default", "", 10)
	if err != nil || len(visits) != 1 {
		t.Fatalf("visits = %v err %v", visits, err)
	}
	if visits[0].Visits != 5 || !visits[0].VisitedAt.Equal(at) {
		t.Fatalf("visit = %+v", visits[0])
	}
	// Re-import identical: no-op, visits still exact.
	if err := repo.Import(ctx, "default", "https://x.test", "X", 5, at); err != nil {
		t.Fatal(err)
	}
	visits, _ = repo.Search(ctx, "default", "", 10)
	if visits[0].Visits != 5 {
		t.Fatalf("re-import changed visits: %d", visits[0].Visits)
	}
	// Different content at the same key: conflict.
	if err := repo.Import(ctx, "default", "https://x.test", "X", 6, at); err == nil {
		t.Fatalf("conflicting import must fail")
	}
	// Digest stable.
	d1, err := repo.ImportDigest(ctx, "default", "https://x.test")
	if err != nil || len(d1) != 64 {
		t.Fatalf("digest = %q err %v", d1, err)
	}
}
