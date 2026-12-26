package appsshtarget_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	appsshtarget "github.com/jahrulnr/nusashell/application/sshtarget"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	reposshtarget "github.com/jahrulnr/nusashell/infrastructure/repository/sshtarget"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// connector accepts a key only when it starts with "KEY", and a protected
// one ("KEY locked") only with the passphrase "open".
type connector struct{ dservice.SSHConnector }

func (connector) Forget(string) {}
func (connector) CheckPrivateKey(key, passphrase string) error {
	if !strings.HasPrefix(key, "KEY") || (key == "KEY locked") != (passphrase == "open") {
		return errors.New("unusable key")
	}
	return nil
}

func TestSignInSecrets(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secrets.Close() })
	app := appsshtarget.New(reposshtarget.New(db), connector{}, secrets, func(context.Context, string) {})

	// held lists what the vault keeps for a machine.
	held := func(id string) string {
		var out []string
		for _, k := range []string{drepo.SSHPasswordSecretKey(id), drepo.SSHPrivateKeySecretKey(id), drepo.SSHPassphraseSecretKey(id)} {
			if v, err := secrets.Get(ctx, k); err == nil {
				out = append(out, v)
			}
		}
		return strings.Join(out, "|")
	}
	refused := func(err error, want string) {
		t.Helper()
		if err == nil || apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want a 400 about %q", err, want)
		}
	}
	base := appsshtarget.Input{Name: "box", Host: "h", Username: "u"}
	with := func(change func(*appsshtarget.Input)) appsshtarget.Input {
		in := base
		change(&in)
		return in
	}

	_, err = app.Create(ctx, with(func(in *appsshtarget.Input) { in.Auth = "password" }))
	refused(err, "enter the password")
	_, err = app.Create(ctx, with(func(in *appsshtarget.Input) { in.Auth = "private_key" }))
	refused(err, "paste the private key")
	_, err = app.Create(ctx, with(func(in *appsshtarget.Input) { in.Auth, in.PrivateKey = "private_key", "junk" }))
	refused(err, "unusable")
	_, err = app.Create(ctx, with(func(in *appsshtarget.Input) { in.Auth = "token" }))
	refused(err, "not one of")
	if list, _ := app.List(ctx); len(list) != 0 {
		t.Fatalf("a refused create saved %+v", list)
	}

	got, err := app.Create(ctx, with(func(in *appsshtarget.Input) {
		in.Auth, in.Password, in.IdentityFile = "password", "p1", "~/.ssh/id"
	}))
	if err != nil {
		t.Fatal(err)
	}
	id := got.ID
	if got.Auth != "password" || got.IdentityFile != "" || held(id) != "p1" {
		t.Fatalf("created %+v holding %q", got, held(id))
	}
	update := func(change func(*appsshtarget.Input)) (appsshtarget.View, error) {
		return app.Update(ctx, id, with(change))
	}
	if _, err := update(func(in *appsshtarget.Input) { in.Auth = "password" }); err != nil || held(id) != "p1" {
		t.Fatalf("an empty password must keep the stored one: %v, %q", err, held(id))
	}

	_, err = update(func(in *appsshtarget.Input) { in.Auth = "private_key" })
	refused(err, "paste the private key")
	if held(id) != "p1" {
		t.Fatalf("a refused change touched the vault: %q", held(id))
	}
	if _, err := update(func(in *appsshtarget.Input) {
		in.Auth, in.PrivateKey, in.Passphrase = "private_key", "KEY locked", "open"
	}); err != nil || held(id) != "KEY locked|open" {
		t.Fatalf("switch to a pasted key: %v, %q", err, held(id))
	}
	_, err = update(func(in *appsshtarget.Input) { in.Auth, in.Passphrase = "private_key", "wrong" })
	refused(err, "unusable")
	if _, err := update(func(in *appsshtarget.Input) { in.Auth, in.PrivateKey = "private_key", "KEY plain" }); err != nil || held(id) != "KEY plain" {
		t.Fatalf("a new key without a passphrase leaves none behind: %v, %q", err, held(id))
	}

	if got, err := update(func(in *appsshtarget.Input) {}); err != nil || got.Auth != "local" || held(id) != "" {
		t.Fatalf("back to this computer's keys: %+v %v, vault %q", got, err, held(id))
	}

	if _, err := update(func(in *appsshtarget.Input) { in.Auth, in.Password = "password", "p2" }); err != nil {
		t.Fatal(err)
	}
	if err := app.Delete(ctx, id); err != nil || held(id) != "" {
		t.Fatalf("delete: %v, vault %q", err, held(id))
	}
}
