// Package appsshtarget manages the machines threads can run on over SSH.
// A target's endpoint never changes: threads refer to it by id, so another
// host, port or user is another target.
package appsshtarget

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// App is the SSH target use case.
type App struct {
	store     drepo.SSHTargets
	connector dservice.SSHConnector
	secrets   drepo.SecretStore
	onDeleted func(ctx context.Context, id string)
}

// New builds the use case. onDeleted runs after a target is removed, for
// what else was kept about that machine.
func New(store drepo.SSHTargets, connector dservice.SSHConnector, secrets drepo.SecretStore, onDeleted func(ctx context.Context, id string)) *App {
	return &App{store: store, connector: connector, secrets: secrets, onDeleted: onDeleted}
}

// View is the target projection.
type View struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Host           string    `json:"host"`
	Port           int       `json:"port"`
	Username       string    `json:"username"`
	Auth           string    `json:"auth"`
	IdentityFile   string    `json:"identityFile"`
	KnownHostsFile string    `json:"knownHostsFile"`
	Workspace      string    `json:"workspace"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

func view(t aggregate.SSHTarget) View {
	s := t.Spec()
	return View{ID: t.ID(), Name: s.Name, Host: s.Host, Port: s.Port, Username: s.Username,
		Auth: s.Auth.String(), IdentityFile: s.IdentityFile, KnownHostsFile: s.KnownHostsFile, Workspace: s.Workspace,
		CreatedAt: t.CreatedAt(), UpdatedAt: t.UpdatedAt()}
}

// Input is a whole target as the editor submits it.
type Input struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	// Auth is local (default), private_key, or password.
	Auth           string `json:"auth"`
	IdentityFile   string `json:"identityFile"`
	KnownHostsFile string `json:"knownHostsFile"`
	Workspace      string `json:"workspace"`
	// Password, PrivateKey, and Passphrase are write-only. Empty keeps what
	// is stored for the same method.
	Password   string `json:"password"`
	PrivateKey string `json:"privateKey"`
	Passphrase string `json:"passphrase"`
	// UpdatedAt is the version the edit was based on; a stored target that
	// moved since is refused with 409. Zero skips the check.
	UpdatedAt time.Time `json:"updatedAt"`
}

func (in Input) spec() aggregate.SSHTargetSpec {
	return aggregate.SSHTargetSpec{Name: in.Name, Host: in.Host, Port: in.Port, Username: in.Username,
		Auth: enum.SSHAuth(in.Auth), IdentityFile: in.IdentityFile, KnownHostsFile: in.KnownHostsFile, Workspace: in.Workspace}
}

// HostKey identifies the key a machine presented.
type HostKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
}

// Check is what one connection attempt found.
type Check struct {
	State   dservice.SSHState `json:"state"`
	Message string            `json:"message,omitempty"`
	HostKey *HostKey          `json:"hostKey,omitempty"`
	System  string            `json:"system,omitempty"`
	Home    string            `json:"home,omitempty"`
}

func (a *App) List(ctx context.Context) ([]View, error) {
	targets, err := a.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(targets))
	for _, t := range targets {
		out = append(out, view(t))
	}
	return out, nil
}

func (a *App) Create(ctx context.Context, in Input) (View, error) {
	now := time.Now()
	t, err := aggregate.NewSSHTarget("", in.spec(), now, now)
	if err != nil {
		return View{}, apperror.New(400, err.Error(), err)
	}
	write, err := a.secretWrite(ctx, t, "", in)
	if err != nil {
		return View{}, err
	}
	// The secret is kept first, so a listed machine can always sign in.
	if err := write(); err != nil {
		a.dropSecrets(ctx, t.ID(), "")
		return View{}, err
	}
	if err := a.store.Create(ctx, t); err != nil {
		a.dropSecrets(ctx, t.ID(), "")
		return View{}, err
	}
	return view(t), nil
}

// Update applies an edit. The open connection was made with the old key
// settings, so the next call dials again.
func (a *App) Update(ctx context.Context, id string, in Input) (View, error) {
	t, err := a.store.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	if !in.UpdatedAt.IsZero() && !in.UpdatedAt.Equal(t.UpdatedAt()) {
		return View{}, apperror.New(409, "this machine changed since you opened it; reload and try again", errors.New("stale ssh target edit"))
	}
	before := t.Spec().Auth
	if err := t.Configure(in.spec(), time.Now()); err != nil {
		return View{}, apperror.New(400, err.Error(), err)
	}
	write, err := a.secretWrite(ctx, t, before, in)
	if err != nil {
		return View{}, err
	}
	if err := write(); err != nil {
		return View{}, err
	}
	if err := a.store.Update(ctx, t); err != nil {
		return View{}, err
	}
	a.dropSecrets(ctx, id, t.Spec().Auth)
	a.connector.Forget(id)
	return view(t), nil
}

// secretWrite checks what an edit submits for the target's sign-in and
// answers the vault writes it needs; nothing is written while checking.
// before is the stored method, "" for a new target.
func (a *App) secretWrite(ctx context.Context, t aggregate.SSHTarget, before enum.SSHAuth, in Input) (func() error, error) {
	id, auth := t.ID(), t.Spec().Auth
	refuse := func(message string) error { return apperror.New(400, message, errors.New(message)) }
	nothing := func() error { return nil }
	switch auth {
	case enum.SSHAuthPassword:
		if in.Password != "" {
			return func() error { return a.secrets.Set(ctx, drepo.SSHPasswordSecretKey(id), in.Password) }, nil
		}
		if before != auth {
			return nil, refuse("enter the password")
		}
	case enum.SSHAuthPrivateKey:
		key := in.PrivateKey
		if key == "" {
			if before != auth {
				return nil, refuse("paste the private key")
			}
			if in.Passphrase == "" {
				return nothing, nil
			}
			// Only the passphrase changes: it has to open the stored key.
			stored, err := a.secrets.Get(ctx, drepo.SSHPrivateKeySecretKey(id))
			if err != nil {
				return nil, refuse("paste the private key again")
			}
			key = stored
		}
		if err := a.connector.CheckPrivateKey(key, in.Passphrase); err != nil {
			return nil, apperror.New(400, err.Error(), err)
		}
		return func() error {
			if err := a.secrets.Set(ctx, drepo.SSHPrivateKeySecretKey(id), key); err != nil {
				return err
			}
			// A new key without a passphrase leaves none behind.
			if in.Passphrase == "" {
				return a.dropSecret(ctx, drepo.SSHPassphraseSecretKey(id))
			}
			return a.secrets.Set(ctx, drepo.SSHPassphraseSecretKey(id), in.Passphrase)
		}, nil
	}
	return nothing, nil
}

// dropSecret removes one vault entry; an absent one is already removed.
func (a *App) dropSecret(ctx context.Context, key string) error {
	if err := a.secrets.Delete(ctx, key); err != nil && apperror.As(err).StatusCode() != 404 {
		return err
	}
	return nil
}

// dropSecrets removes what the vault holds for a target beyond what keep
// uses. The change that made them unused is already saved, so a failure is
// logged rather than answered.
func (a *App) dropSecrets(ctx context.Context, id string, keep enum.SSHAuth) {
	var keys []string
	if keep != enum.SSHAuthPassword {
		keys = append(keys, drepo.SSHPasswordSecretKey(id))
	}
	if keep != enum.SSHAuthPrivateKey {
		keys = append(keys, drepo.SSHPrivateKeySecretKey(id), drepo.SSHPassphraseSecretKey(id))
	}
	for _, key := range keys {
		if err := a.dropSecret(ctx, key); err != nil {
			slog.Warn("an SSH machine's secret could not be removed", "target", id, "error", err)
		}
	}
}

// Delete removes a target. Threads bound to it stay and say so on their
// next turn; what runs on the machine through its connection ends.
func (a *App) Delete(ctx context.Context, id string) error {
	if err := a.store.Delete(ctx, id); err != nil {
		return err
	}
	a.connector.Forget(id)
	a.dropSecrets(ctx, id, "")
	a.onDeleted(ctx, id)
	return nil
}

// Check connects to the machine now and reports what it found.
func (a *App) Check(ctx context.Context, id string) (Check, error) {
	t, err := a.store.Get(ctx, id)
	if err != nil {
		return Check{}, err
	}
	return check(a.connector.Check(ctx, t)), nil
}

// Trust accepts the machine's host key when it still is the one the owner
// was shown, then checks again.
func (a *App) Trust(ctx context.Context, id, fingerprint string) (Check, error) {
	if fingerprint == "" {
		return Check{}, apperror.New(400, "fingerprint is required", nil)
	}
	t, err := a.store.Get(ctx, id)
	if err != nil {
		return Check{}, err
	}
	if err := a.connector.Trust(ctx, t, fingerprint); err != nil {
		return Check{}, apperror.NewCoded(409, "host_key_not_accepted", err.Error(), err)
	}
	return check(a.connector.Check(ctx, t)), nil
}

func check(c dservice.SSHCheck) Check {
	out := Check{State: c.State, Message: c.Message, System: c.System, Home: c.Home}
	if c.HostKey.Fingerprint != "" {
		out.HostKey = &HostKey{Type: c.HostKey.Type, Fingerprint: c.HostKey.Fingerprint}
	}
	return out
}
