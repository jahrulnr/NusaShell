package repobrowserlogin

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func TestLogins(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := reposecret.New(filepath.Join(dir, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	r := New(db, secrets)

	l, _ := aggregate.NewBrowserLogin("", "default", "https://Example.com/login?x=1", "ada", time.Now())
	if l.Origin() != "https://example.com" {
		t.Fatalf("origin = %q", l.Origin())
	}
	first, err := r.Save(ctx, l, "one")
	if err != nil {
		t.Fatal(err)
	}
	// The same account again refreshes its password under the same id.
	again, _ := aggregate.NewBrowserLogin("", "default", "https://example.com", "ada", time.Now().Add(time.Second))
	second, err := r.Save(ctx, again, "two")
	if err != nil || second.ID() != first.ID() {
		t.Fatalf("second save = %v, %v", second, err)
	}
	if pw, _ := r.Password(ctx, first.ID()); pw != "two" {
		t.Fatalf("password = %q", pw)
	}
	other, _ := aggregate.NewBrowserLogin("", "work", "https://example.com", "ada", time.Now())
	if _, err := r.Save(ctx, other, "w"); err != nil {
		t.Fatal(err)
	}
	if list, _ := r.List(ctx, "default"); len(list) != 1 {
		t.Fatalf("default profile has %d logins", len(list))
	}
	if list, _ := r.List(ctx, ""); len(list) != 2 {
		t.Fatalf("all profiles have %d logins", len(list))
	}
	if err := r.Delete(ctx, first.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Password(ctx, first.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("password after delete = %v", err)
	}
	if _, err := aggregate.NewBrowserLogin("", "default", "file:///etc/passwd", "x", time.Now()); err == nil {
		t.Fatal("a non-http origin must be refused")
	}
}

func TestChangeNotices(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	secrets, err := reposecret.New(filepath.Join(dir, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer secrets.Close()
	r := New(db, secrets)
	var seen [][2]any
	r.OnChange(func(id string, deleted bool) { seen = append(seen, [2]any{id, deleted}) })

	l, _ := aggregate.NewBrowserLogin("", "default", "https://example.com", "ada", time.Now())
	if _, err := r.Save(ctx, l, ""); err == nil {
		t.Fatal("a login without a password must be refused")
	}
	if len(seen) != 0 {
		t.Fatalf("a refused save announced %v", seen)
	}
	saved, err := r.Save(ctx, l, "one")
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != [2]any{saved.ID(), false} {
		t.Fatalf("save notices = %v, want one (%s, false)", seen, saved.ID())
	}

	// Saving the same account again refreshes under the same id.
	again, _ := aggregate.NewBrowserLogin("", "default", "https://example.com", "ada", time.Now().Add(time.Second))
	second, err := r.Save(ctx, again, "two")
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[1] != [2]any{second.ID(), false} || second.ID() != saved.ID() {
		t.Fatalf("refresh notices = %v, want (%s, false)", seen, saved.ID())
	}

	// An identical import is a no-op and announces nothing.
	if err := r.Import(ctx, second, "two"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("an identical import announced %v", seen)
	}
	fresh, _ := aggregate.NewBrowserLogin("", "work", "https://example.com", "bo", time.Now())
	if err := r.Import(ctx, fresh, "pw"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 || seen[2] != [2]any{fresh.ID(), false} {
		t.Fatalf("import notices = %v, want (%s, false)", seen, fresh.ID())
	}

	if err := r.Delete(ctx, saved.ID()); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 4 || seen[3] != [2]any{saved.ID(), true} {
		t.Fatalf("delete notices = %v, want (%s, true)", seen, saved.ID())
	}
	if err := r.Delete(ctx, saved.ID()); err == nil {
		t.Fatal("deleting a missing login must fail")
	}
	if len(seen) != 4 {
		t.Fatalf("a refused delete announced %v", seen)
	}
}
