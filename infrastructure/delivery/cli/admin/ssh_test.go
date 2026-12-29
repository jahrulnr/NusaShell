package admin

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	appmemory "github.com/jahrulnr/nusashell/application/memory"
	appsshtarget "github.com/jahrulnr/nusashell/application/sshtarget"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func runSSH(args ...string) (int, string, string) {
	var out, errs strings.Builder
	code := SSH(args, strings.NewReader(""), &out, &errs)
	return code, out.String(), errs.String()
}

func sshMachines(t *testing.T) []appsshtarget.View {
	t.Helper()
	code, out, errs := runSSH("list", "--json")
	if code != 0 {
		t.Fatalf("list: code=%d stderr=%q", code, errs)
	}
	var views []appsshtarget.View
	if err := json.Unmarshal([]byte(out), &views); err != nil {
		t.Fatalf("list JSON: %v\n%s", err, out)
	}
	return views
}

// sshMemories runs fn on the memories of the sandbox's storage, between two
// commands: the storage lease is free then.
func sshMemories(t *testing.T, fn func(ctx context.Context, app *appmemory.App)) {
	t.Helper()
	cfg, _, err := LoadConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(cfg.Storage.Dir, "nusashell.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	fn(ctx, appmemory.New(appmemory.Deps{Memories: repomemory.New(db), Proposals: repomemory.NewProposals(db)}))
}

func TestSSHCommandKeepsMachines(t *testing.T) {
	storeSandbox(t, "ssh")
	t.Setenv("SSH_AUTH_SOCK", "")
	if got := sshMachines(t); len(got) != 0 {
		t.Fatalf("a fresh storage lists %+v", got)
	}

	// Nothing listens on port 1: the machine is saved all the same, and the
	// check says why it did not answer.
	code, out, errs := runSSH("add", "--name", "Build box", "--host", "127.0.0.1", "--port", "1", "--user", "deploy", "--folder", "/srv/app")
	if code != 0 || !strings.Contains(out, "added") || !strings.Contains(out, "state:    unreachable") {
		t.Fatalf("add: code=%d out=%q stderr=%q", code, out, errs)
	}
	if code, out, _ := runSSH("check", "build BOX"); code != 1 || !strings.Contains(out, "unreachable") {
		t.Fatalf("check on a machine that does not answer: code=%d out=%q", code, out)
	}

	if code, _, errs := runSSH("edit", "Build box", "--folder", "/srv/other"); code != 0 {
		t.Fatalf("edit: code=%d stderr=%q", code, errs)
	}
	got := sshMachines(t)
	if len(got) != 1 || got[0].Workspace != "/srv/other" || got[0].Name != "Build box" || got[0].Port != 1 || got[0].Username != "deploy" {
		t.Fatalf("after edit: %+v; only the folder moves", got)
	}
	if code, _, _ := runSSH("edit", "Build box", "--host", "10.0.0.9"); code != 1 {
		t.Fatalf("another host was accepted: code=%d", code)
	}
	if got := sshMachines(t); got[0].Host != "127.0.0.1" {
		t.Fatalf("a refused edit moved the host to %q", got[0].Host)
	}
}

func TestSSHCommandDeleteForgetsItsMemories(t *testing.T) {
	storeSandbox(t, "ssh")
	if code, _, errs := runSSH("add", "--name", "Build box", "--host", "127.0.0.1", "--port", "1", "--user", "deploy"); code != 0 {
		t.Fatalf("add: code=%d stderr=%q", code, errs)
	}
	id := sshMachines(t)[0].ID
	sshMemories(t, func(ctx context.Context, app *appmemory.App) {
		for _, machine := range []string{"ssh:" + id, "local"} {
			if _, err := app.Create(ctx, appmemory.OwnerInput{Scope: "global", Machine: machine, Type: "reference",
				Name: "docker-socket", Description: "where docker listens", Body: "The socket on " + machine + "."}); err != nil {
				t.Fatal(err)
			}
		}
	})

	if code, _, errs := runSSH("delete", "Build box"); code != 2 || !strings.Contains(errs, "--yes") {
		t.Fatalf("delete without --yes: code=%d stderr=%q", code, errs)
	}
	if got := sshMachines(t); len(got) != 1 {
		t.Fatalf("an unconfirmed delete removed the machine: %+v", got)
	}
	if code, _, errs := runSSH("delete", id, "--yes"); code != 0 || errs != "" {
		t.Fatalf("delete: code=%d stderr=%q", code, errs)
	}
	if got := sshMachines(t); len(got) != 0 {
		t.Fatalf("after delete: %+v", got)
	}
	sshMemories(t, func(ctx context.Context, app *appmemory.App) {
		got, _, err := app.List(ctx, appmemory.Filter{Status: "active"})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Machine != "local" {
			t.Fatalf("active memories after the delete: %+v; only this computer's stays", got)
		}
	})
}

func TestSSHCommandRefusals(t *testing.T) {
	storeSandbox(t, "ssh")
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{nil, 2, "usage:"},
		{[]string{"connect"}, 2, `unknown ssh command "connect"`},
		{[]string{"check"}, 2, "takes 1 positional"},
		{[]string{"trust", "box"}, 2, "--fingerprint"},
		{[]string{"check", "box"}, 1, `no ssh machine named "box"`},
		{[]string{"add", "--name", "Box", "--user", "deploy"}, 1, "host"},
	} {
		if code, _, errs := runSSH(tc.args...); code != tc.code || !strings.Contains(errs, tc.want) {
			t.Errorf("ssh %v: code=%d stderr=%q, want %d with %q", tc.args, code, errs, tc.code, tc.want)
		}
	}
}

func TestSSHCommandSignInWays(t *testing.T) {
	storeSandbox(t, "ssh")
	run := func(stdin string, args ...string) (int, string, string) {
		var out, errs strings.Builder
		code := SSH(args, strings.NewReader(stdin), &out, &errs)
		return code, out.String(), errs.String()
	}
	add := []string{"add", "--name", "Box", "--host", "127.0.0.1", "--port", "1", "--user", "deploy"}

	if code, _, errs := run("x\n", append(add, "--key", "/k", "--password-stdin")...); code != 2 || !strings.Contains(errs, "one way") {
		t.Fatalf("two ways: code=%d stderr=%q", code, errs)
	}
	if code, _, errs := run("", append(add, "--password-stdin")...); code != 1 || !strings.Contains(errs, "stdin") {
		t.Fatalf("empty stdin: code=%d stderr=%q", code, errs)
	}
	code, out, errs := run("hunter2-pass\n", append(add, "--password-stdin")...)
	if code != 0 || strings.Contains(out+errs, "hunter2") {
		t.Fatalf("add: code=%d out=%q stderr=%q", code, out, errs)
	}
	if got := sshMachines(t); got[0].Auth != "password" {
		t.Fatalf("auth = %q", got[0].Auth)
	}
	for _, args := range [][]string{{"list"}, {"list", "--json"}} {
		if _, out, _ := run("", args...); strings.Contains(out, "hunter2") {
			t.Fatalf("%v shows the password: %s", args, out)
		}
	}
	// An edit of another field keeps the method and its secret.
	if code, _, errs := run("", "edit", "Box", "--folder", "/srv"); code != 0 {
		t.Fatalf("edit folder: code=%d stderr=%q", code, errs)
	}
	if got := sshMachines(t); got[0].Auth != "password" || got[0].Workspace != "/srv" {
		t.Fatalf("after edit: %+v", got[0])
	}
	if code, _, errs := run("", "edit", "Box", "--store-key", filepath.Join(t.TempDir(), "missing")); code != 1 || errs == "" {
		t.Fatalf("missing key file: code=%d stderr=%q", code, errs)
	}
	if code, _, errs := run("", "edit", "Box", "--key", ""); code != 0 {
		t.Fatalf("back to local: code=%d stderr=%q", code, errs)
	}
	if got := sshMachines(t); got[0].Auth != "local" {
		t.Fatalf("auth = %q", got[0].Auth)
	}
}
