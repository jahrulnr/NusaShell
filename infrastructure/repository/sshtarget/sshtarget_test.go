package reposshtarget

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func newRepo(t *testing.T) *Repository {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db)
}

func target(t *testing.T, name string) aggregate.SSHTarget {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	tg, err := aggregate.NewSSHTarget("", aggregate.SSHTargetSpec{
		Name: name, Host: "node-" + name + ".example.com", Port: 0,
		Username: "deploy", IdentityFile: " ~/.ssh/id_ed25519 ",
		KnownHostsFile: "", Workspace: "/srv/app/../app",
	}, now, now)
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

func TestCreateGetListUpdateDelete(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()

	first := target(t, "alpha")
	second := target(t, "beta")
	if err := repo.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, second); err != nil {
		t.Fatal(err)
	}

	loaded, err := repo.Get(ctx, first.ID())
	if err != nil {
		t.Fatal(err)
	}
	s := loaded.Spec()
	if s.Name != "alpha" || s.Host != "node-alpha.example.com" || s.Port != 22 ||
		s.Username != "deploy" || s.IdentityFile != "~/.ssh/id_ed25519" ||
		s.KnownHostsFile != "" || s.Workspace != "/srv/app" {
		t.Fatalf("loaded spec = %+v", s)
	}
	if loaded.CreatedAt().IsZero() || loaded.UpdatedAt().IsZero() {
		t.Fatal("timestamps not persisted")
	}

	list, err := repo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Spec().Name != "alpha" || list[1].Spec().Name != "beta" {
		t.Fatalf("list order = %+v", list)
	}

	// Configure may change the mutable fields; the endpoint stays.
	spec := loaded.Spec()
	spec.Name = "alpha-renamed"
	spec.IdentityFile = "~/.ssh/id_rsa"
	spec.Workspace = "/srv/other"
	if err := loaded.Configure(spec, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := repo.Update(ctx, loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := repo.Get(ctx, first.ID())
	if err != nil {
		t.Fatal(err)
	}
	rs := reloaded.Spec()
	if rs.Name != "alpha-renamed" || rs.IdentityFile != "~/.ssh/id_rsa" ||
		rs.Workspace != "/srv/other" || rs.Host != s.Host || rs.Port != s.Port || rs.Username != s.Username {
		t.Fatalf("updated spec = %+v", rs)
	}

	if err := repo.Delete(ctx, first.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, first.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("get after delete: %v", err)
	}
	if err := repo.Delete(ctx, first.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("second delete: %v", err)
	}
}

func TestEndpointIsImmutable(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	tg := target(t, "gamma")
	if err := repo.Create(ctx, tg); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.Get(ctx, tg.ID())
	if err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*aggregate.SSHTargetSpec){
		func(s *aggregate.SSHTargetSpec) { s.Host = "other.example.com" },
		func(s *aggregate.SSHTargetSpec) { s.Port = 2222 },
		func(s *aggregate.SSHTargetSpec) { s.Username = "root" },
	} {
		spec := loaded.Spec()
		mutate(&spec)
		if err := loaded.Configure(spec, time.Now().UTC()); err == nil {
			t.Fatalf("endpoint change accepted: %+v", spec)
		}
	}
	// The refused Configure left the stored endpoint untouched.
	got, err := repo.Get(ctx, tg.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Spec().Host != loaded.Spec().Host || got.Spec().Port != loaded.Spec().Port || got.Spec().Username != loaded.Spec().Username {
		t.Fatal("refused configure mutated the endpoint")
	}
}

func TestMissingAndDuplicate(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()

	missing := target(t, "missing")
	if _, err := repo.Get(ctx, missing.ID()); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("get missing: %v", err)
	}
	if err := repo.Update(ctx, missing); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("update missing: %v", err)
	}

	tg := target(t, "dup")
	if err := repo.Create(ctx, tg); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, tg); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("duplicate create: %v", err)
	}
}

func TestWritesAnnounceThemselves(t *testing.T) {
	r := newRepo(t)
	var seen []string
	r.OnChange(func(id string, deleted bool) {
		if deleted {
			id = "-" + id
		}
		seen = append(seen, id)
	})
	tg := target(t, "gamma")
	if err := r.Create(t.Context(), tg); err != nil {
		t.Fatal(err)
	}
	if err := r.Update(t.Context(), tg); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(t.Context(), tg.ID()); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(t.Context(), tg.ID()); err == nil {
		t.Fatal("deleting twice succeeded")
	}
	if want := []string{tg.ID(), tg.ID(), "-" + tg.ID()}; !slices.Equal(seen, want) {
		t.Fatalf("notices = %v, want %v", seen, want)
	}
}
