package agent

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/redact"
)

func buildAuthEnvAgent(t *testing.T) string {
	t.Helper()
	name := "auth-env-agent"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-o", path, "./testdata/authenvagent")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build auth env agent: %v\n%s", err, out)
	}
	return path
}

// A terminal auth method projects its env with credential material hidden and
// key names intact, while the sign-in command still receives the originals.
func TestTerminalAuthEnvProjectionAndLaunchValues(t *testing.T) {
	bin := buildAuthEnvAgent(t)
	a, err := aggregate.NewAgent("auth-env", "Auth Env", bin, []string{"serve"}, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd, err := rt.SignInCommand(ctx, &a, "terminal-login")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"PATH":         "/auth/bin:/usr/bin",
		"NODE_OPTIONS": "--require /auth/hook.js",
		"HTTPS_PROXY":  "http://127.0.0.1:8080",
		"API_TOKEN":    "raw-api-token",
		"SHAPED":       "sk-abcdefgh",
	} {
		if cmd.Env[key] != want {
			t.Errorf("launch env %s = %q, want the original %q", key, cmd.Env[key], want)
		}
	}
	if len(cmd.Argv) != 3 || cmd.Argv[0] != bin || cmd.Argv[1] != "serve" || cmd.Argv[2] != "--login" {
		t.Fatalf("argv = %v", cmd.Argv)
	}

	st := rt.Status("auth-env")
	if len(st.AuthMethods) != 2 {
		t.Fatalf("methods = %+v", st.AuthMethods)
	}
	index := map[string]int{}
	for i, m := range st.AuthMethods {
		index[m.ID] = i
	}
	if _, ok := index["oauth"]; !ok {
		t.Fatalf("methods = %+v, want oauth and terminal-login", st.AuthMethods)
	}
	if st.AuthMethods[index["oauth"]].Env != nil {
		t.Fatalf("non-terminal env = %v, want absent", st.AuthMethods[index["oauth"]].Env)
	}
	term := st.AuthMethods[index["terminal-login"]]
	if term.Env == nil {
		t.Fatal("terminal env is absent")
	}
	if term.Env["API_TOKEN"] != redact.Mask || term.Env["SHAPED"] != redact.Mask {
		t.Fatalf("credential values are not masked: %v", term.Env)
	}
	if term.Env["PATH"] != "/auth/bin:/usr/bin" || term.Env["NODE_OPTIONS"] != "--require /auth/hook.js" || term.Env["HTTPS_PROXY"] != "http://127.0.0.1:8080" {
		t.Fatalf("non-credential values changed: %v", term.Env)
	}
	for _, key := range []string{"PATH", "NODE_OPTIONS", "HTTPS_PROXY", "API_TOKEN", "SHAPED"} {
		if _, ok := term.Env[key]; !ok {
			t.Fatalf("key %s is missing from %v", key, term.Env)
		}
	}
	if len(term.Command) != 3 || term.Command[0] != bin || term.Command[1] != "serve" || term.Command[2] != "--login" {
		t.Fatalf("projected command = %v", term.Command)
	}
}

// The sign-in command starts the agent's executable as the login PATH resolves
// it. A bare command name is not left for the server's PATH to find, and the
// server may not have that PATH at all.
func TestSignInCommandResolvesAgentOnLoginPath(t *testing.T) {
	bin := buildAuthEnvAgent(t)
	t.Setenv("PATH", t.TempDir())
	a, err := aggregate.NewAgent("auth-env", "Auth Env", filepath.Base(bin), []string{"serve"}, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0", LoginPath: func() string { return filepath.Dir(bin) }})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd, err := rt.SignInCommand(ctx, &a, "terminal-login")
	if err != nil {
		t.Fatal(err)
	}
	if len(cmd.Argv) != 3 || cmd.Argv[0] != bin || cmd.Argv[1] != "serve" || cmd.Argv[2] != "--login" {
		t.Fatalf("argv = %v, want the resolved %s serve --login", cmd.Argv, bin)
	}
}

// A terminal method that advertises PATH in another case still gives the
// sign-in command exactly one PATH, carrying the method's value.
func TestSignInMethodPathUsesCanonicalKey(t *testing.T) {
	bin := buildAuthEnvAgent(t)
	a, err := aggregate.NewAgent("auth-env", "Auth Env", bin, []string{"serve"}, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetEnv(map[string]string{"AUTHENV_PATH_KEY": "Path"}); err != nil {
		t.Fatal(err)
	}
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd, err := rt.SignInCommand(ctx, &a, "terminal-login")
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Env["PATH"] != "/auth/bin:/usr/bin" {
		t.Fatalf("PATH = %q, want the method's value", cmd.Env["PATH"])
	}
	for key := range cmd.Env {
		if key != "PATH" && strings.EqualFold(key, "PATH") {
			t.Fatalf("sign-in env keeps a second PATH spelling %q", key)
		}
	}
}
