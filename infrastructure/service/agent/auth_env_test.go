package agent

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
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
	if st.AuthMethods[0].Env != nil {
		t.Fatalf("non-terminal env = %v, want absent", st.AuthMethods[0].Env)
	}
	term := st.AuthMethods[1]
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
