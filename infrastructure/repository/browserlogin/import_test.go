package repobrowserlogin

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	repostore "github.com/jahrulnr/nusashell/infrastructure/repository/store"
	rootmigration "github.com/jahrulnr/nusashell/migration"
)

func TestImportRoundTripPasswordConflict(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := repostore.Open(ctx, filepath.Join(dir, "test.db"), rootmigration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := reposecret.New(filepath.Join(dir, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	repo := New(db, secrets)
	login, err := aggregate.NewBrowserLogin("l_1", "default", "https://x.test", "user", time.UnixMilli(1700000000000))
	if err != nil {
		t.Fatal(err)
	}
	login.Restore(time.UnixMilli(1700000000000), time.UnixMilli(1700000001000))
	if err := repo.Import(ctx, login, "hunter2"); err != nil {
		t.Fatal(err)
	}
	password, err := repo.Password(ctx, "l_1")
	if err != nil || password != "hunter2" {
		t.Fatalf("password readback failed: %v", err)
	}
	got, err := repo.Get(ctx, "l_1")
	if err != nil {
		t.Fatal(err)
	}
	if !got.CreatedAt().Equal(time.UnixMilli(1700000000000)) || !got.UpdatedAt().Equal(time.UnixMilli(1700000001000)) {
		t.Fatalf("timestamps not exact: %v %v", got.CreatedAt(), got.UpdatedAt())
	}
	// Identical re-import is a no-op.
	if err := repo.Import(ctx, login, "hunter2"); err != nil {
		t.Fatal(err)
	}
	// Wrong password at the same id conflicts.
	if err := repo.Import(ctx, login, "wrong"); err == nil {
		t.Fatalf("conflicting password must fail")
	}
	digest, err := repo.ImportDigest(ctx, "l_1")
	if err != nil || len(digest) != 64 {
		t.Fatalf("digest = %q err %v", digest, err)
	}
	// A vault change changes the digest.
	if err := secrets.Set(ctx, "browser-login/l_1", "tampered"); err != nil {
		t.Fatal(err)
	}
	digest2, _ := repo.ImportDigest(ctx, "l_1")
	if digest2 == digest {
		t.Fatalf("vault change must change the digest")
	}
}
