package appplugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// gatedPrograms holds every download until release closes.
type gatedPrograms struct {
	*fakePrograms
	started atomic.Int32
	release chan struct{}
	gone    chan struct{}
}

func (g *gatedPrograms) CommandPath(id valueobject.PluginID, app *valueobject.PluginApp) string {
	select {
	case <-g.release:
		return g.fakePrograms.CommandPath(id, app)
	default:
		return ""
	}
}

func (g *gatedPrograms) FoundVersion(valueobject.PluginID, *valueobject.PluginApp) string { return "" }

func (g *gatedPrograms) Install(ctx context.Context, id valueobject.PluginID, app *valueobject.PluginApp, report func(dservice.ProgramProgress)) error {
	g.started.Add(1)
	<-g.release
	return nil
}

func (g *gatedPrograms) Remove(valueobject.PluginID) error {
	select {
	case g.gone <- struct{}{}:
	default:
	}
	return nil
}

func TestOneDownloadHoweverManyAsk(t *testing.T) {
	app, _, _, _ := openAppWithPrograms(t, programTestFS(), newFakePrograms(), nil)
	gated := &gatedPrograms{fakePrograms: newFakePrograms(), release: make(chan struct{}), gone: make(chan struct{}, 4)}
	app.programs = gated
	id := installMailtest(t, app) // starts the first one and does not wait for it
	for range 3 {
		v, err := app.StartProgram(context.Background(), id)
		if err != nil || v.Program.State != valueobject.ProgramInstalling {
			t.Fatalf("program = %+v, err = %v", v.Program, err)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := gated.started.Load(); n != 1 {
		t.Fatalf("%d downloads started", n)
	}

	// Uninstalled while it downloads: the program goes when it lands.
	if err := app.Uninstall(context.Background(), id, false); err != nil {
		t.Fatal(err)
	}
	<-gated.gone // the uninstall's own removal
	close(gated.release)
	select {
	case <-gated.gone:
	case <-time.After(5 * time.Second):
		t.Fatal("a program that landed after the uninstall stayed")
	}
}

// ready answers an installed plugin whose program is there.
func readyMailtest(t *testing.T, embedded fstest.MapFS, check fakeChecker) (*App, valueobject.PluginID, *fakePrograms, string, drepo.SecretStore) {
	t.Helper()
	programs := newFakePrograms()
	app, _, root, secrets := openAppWithPrograms(t, embedded, programs, check)
	id := installMailtest(t, app)
	if err := app.InstallProgram(context.Background(), id, nil); err != nil {
		t.Fatal(err)
	}
	return app, id, programs, filepath.Join(root, "plugins", "data", id.String()), secrets
}

func TestUpdateKeepsAProgramThatIsStillPinned(t *testing.T) {
	app, id, programs, _, _ := readyMailtest(t, programTestFS(), nil)
	before := programs.installs
	if _, _, err := app.Update(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if programs.installs != before {
		t.Fatal("an update replaced a program that may be running")
	}
}

func TestSettingsCheckRules(t *testing.T) {
	ctx := context.Background()
	password := "sekret-value"
	checks := 0
	var fail string
	embedded := programTestFS()
	embedded["mailtest/mail.toml.tmpl"].Data = []byte("addr = {{q .address}}\nwrite = {{q .allow_write}}\n")
	app, id, _, data, secrets := readyMailtest(t, embedded, func(_ context.Context, _ string, _ []string, env []string) (string, error) {
		checks++
		if fail != "" {
			return fail, errors.New("exit 1")
		}
		return "", nil
	})
	live := filepath.Join(data, "mail.toml")
	read := func() string {
		raw, _ := os.ReadFile(live)
		return string(raw)
	}
	stored := func() string {
		v, _ := secrets.Get(ctx, drepo.PluginSecretKey(id, "password"))
		return v
	}

	// Half of the settings is stored without a check: it could not pass.
	if _, err := app.Configure(ctx, id, map[string]string{"address": "a@example.test"}, nil); err != nil || checks != 0 {
		t.Fatalf("partial save: err = %v, checks = %d", err, checks)
	}
	if _, err := app.Configure(ctx, id, map[string]string{"password": password}, nil); err != nil || checks != 1 {
		t.Fatalf("completing save: err = %v, checks = %d", err, checks)
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := app.MCPServers(ctx); err != nil {
		t.Fatal(err)
	}
	if got := read(); !strings.Contains(got, `"a@example.test"`) || !strings.Contains(got, `write = "false"`) {
		t.Fatalf("live file = %q", got)
	}
	if st, err := os.Stat(live); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("live file mode = %v, err = %v", st.Mode(), err)
	}

	// A refused save changes neither the file, the row, nor the vault, and
	// never shows any part of the password, wherever the cut lands.
	typed := "typed-secret-1234"
	fail = strings.Repeat("x", 1993) + typed + " LOGIN failed"
	_, err := app.Configure(ctx, id, map[string]string{"address": "b@example.test", "password": typed}, nil)
	if apperror.As(err).StatusCode() != 422 || !strings.Contains(err.Error(), "bad login") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(read(), "b@example.test") || stored() != password {
		t.Fatal("a refused save left something behind")
	}
	if left, _ := filepath.Glob(filepath.Join(data, ".check-*")); len(left) != 0 {
		t.Fatalf("scratch folders left: %v", left)
	}
	p, _ := app.plugins.Get(ctx, id)
	failure, err := app.runPluginCheck(ctx, p, valueobject.PluginConfigValues{"address": "b@example.test", "password": typed})
	if err != nil || strings.Contains(failure.Output, "typed-") {
		t.Fatalf("output tail = %q, err = %v", failure.Output[len(failure.Output)-20:], err)
	}

	// Switching something the check does not cover works without it, and the
	// file follows.
	before := checks
	if _, err := app.Configure(ctx, id, map[string]string{"allow_write": "true", "imap_server": ""}, nil); err != nil {
		t.Fatalf("a setting outside the check was refused: %v", err)
	}
	if checks != before {
		t.Fatal("a setting outside the check ran it")
	}
	if _, err := app.MCPServers(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(), `write = "true"`) {
		t.Fatalf("live file did not follow: %q", read())
	}
}

func TestTemplateCannotNameASecret(t *testing.T) {
	embedded := programTestFS()
	embedded["mailtest/mail.toml.tmpl"].Data = []byte("pw = {{q .password}}\n")
	app, id, _, data, _ := readyMailtest(t, embedded, func(context.Context, string, []string, []string) (string, error) { return "", nil })
	_, err := app.Configure(context.Background(), id, map[string]string{"address": "a@example.test", "password": "sekret-value"}, nil)
	if err == nil {
		t.Fatal("a template that names a secret was accepted")
	}
	if _, statErr := os.Stat(filepath.Join(data, "mail.toml")); statErr == nil {
		t.Fatal("the file was written")
	}
}
