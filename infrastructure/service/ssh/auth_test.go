//go:build linux

package ssh_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	cssh "golang.org/x/crypto/ssh"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	reposshkeys "github.com/jahrulnr/nusashell/infrastructure/repository/sshkeys"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh/sshtest"
)

// signingIn answers a pool with its own vault and a target on a trusted
// host that signs in the given way.
func signingIn(t *testing.T, s *sshtest.Server, auth enum.SSHAuth) (*ssh.Pool, drepo.SecretStore, aggregate.SSHTarget) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	keys := reposshkeys.New(filepath.Join(t.TempDir(), "known_hosts"))
	if err := keys.Accept("127.0.0.1:"+strconv.Itoa(s.Port), s.HostKey()); err != nil {
		t.Fatal(err)
	}
	secrets, err := reposecret.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secrets.Close() })
	tg := target(t, s)
	spec := tg.Spec()
	spec.Auth = auth
	tg, err = aggregate.NewSSHTarget(tg.ID(), spec, tg.CreatedAt(), tg.UpdatedAt())
	if err != nil {
		t.Fatal(err)
	}
	p := ssh.NewPool(keys, secrets)
	t.Cleanup(p.Close)
	return p, secrets, tg
}

func TestPasswordSignIn(t *testing.T) {
	for name, interactive := range map[string]bool{"password": false, "keyboard-interactive": true} {
		t.Run(name, func(t *testing.T) {
			s := sshtest.Start(t)
			s.Password, s.Interactive = "s3cret pass", interactive
			p, secrets, tg := signingIn(t, s, enum.SSHAuthPassword)

			if got := p.Check(t.Context(), tg); got.State != dservice.SSHAuthFailed || !strings.Contains(got.Message, "cannot be read") {
				t.Fatalf("with no stored password: %+v", got)
			}
			key := drepo.SSHPasswordSecretKey(tg.ID())
			if err := secrets.Set(t.Context(), key, "wrong"); err != nil {
				t.Fatal(err)
			}
			got := p.Check(t.Context(), tg)
			if got.State != dservice.SSHAuthFailed || !strings.Contains(got.Message, "refused the password") || strings.Contains(got.Message, "wrong") {
				t.Fatalf("with a wrong password: %+v", got)
			}
			if err := secrets.Set(t.Context(), key, "s3cret pass"); err != nil {
				t.Fatal(err)
			}
			if got := p.Check(t.Context(), tg); got.State != dservice.SSHReady {
				t.Fatalf("with the password: %+v", got)
			}
		})
	}
}

func TestPastedKeySignIn(t *testing.T) {
	s := sshtest.Start(t)
	p, secrets, tg := signingIn(t, s, enum.SSHAuthPrivateKey)
	raw, err := os.ReadFile(s.IdentityFile)
	if err != nil {
		t.Fatal(err)
	}
	// A paste loses the last line break and may carry Windows line ends.
	pasted := strings.ReplaceAll(strings.TrimSpace(string(raw)), "\n", "\r\n")
	if err := p.CheckPrivateKey(pasted, ""); err != nil {
		t.Fatalf("a pasted key was refused: %v", err)
	}
	if err := secrets.Set(t.Context(), drepo.SSHPrivateKeySecretKey(tg.ID()), pasted); err != nil {
		t.Fatal(err)
	}
	if got := p.Check(t.Context(), tg); got.State != dservice.SSHReady {
		t.Fatalf("with the stored key: %+v", got)
	}

	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := cssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("open sesame"))
	if err != nil {
		t.Fatal(err)
	}
	locked := string(pem.EncodeToMemory(block))
	for _, tc := range []struct{ key, passphrase, want string }{
		{"ssh-ed25519 AAAA not-a-private-key", "", "not a usable private key"},
		{locked, "", "enter the passphrase"},
		{locked, "nope", "does not open"},
		{locked, "open sesame", ""},
	} {
		err := p.CheckPrivateKey(tc.key, tc.passphrase)
		if (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("CheckPrivateKey(…, %q) = %v, want %q", tc.passphrase, err, tc.want)
		}
	}
}

// An unknown host is refused before anything secret is sent to it.
func TestPasswordIsNotSentToAnUnknownHost(t *testing.T) {
	s := sshtest.Start(t)
	s.Password = "s3cret"
	_, secrets, tg := signingIn(t, s, enum.SSHAuthPassword)
	if err := secrets.Set(t.Context(), drepo.SSHPasswordSecretKey(tg.ID()), "s3cret"); err != nil {
		t.Fatal(err)
	}
	p := ssh.NewPool(reposshkeys.New(filepath.Join(t.TempDir(), "empty_known_hosts")), secrets)
	t.Cleanup(p.Close)
	if got := p.Check(t.Context(), tg); got.State != dservice.SSHUnknownHost {
		t.Fatalf("check: %+v", got)
	}
	if n := s.Dials.Load(); n != 0 {
		t.Fatalf("signed in %d times on an unknown host", n)
	}
}
