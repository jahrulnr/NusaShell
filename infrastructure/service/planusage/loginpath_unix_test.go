//go:build !windows

package planusage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func writeLoginCommand(t *testing.T, home, name, body string) string {
	t.Helper()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(bin, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunCommandFindsACommandOnTheFreshLoginPath(t *testing.T) {
	home := t.TempDir()
	writeLoginCommand(t, home, "planusage-login-only", "#!/bin/sh\necho login-ok\n")
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	stdout, stderr, err := RunCommand(context.Background(), nil, "", "planusage-login-only")
	if err != nil {
		t.Fatalf("RunCommand: %v (stderr %s)", err, stderr)
	}
	if strings.TrimSpace(string(stdout)) != "login-ok" {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestResolveAgentCommandUsesTheFreshLoginPath(t *testing.T) {
	home := t.TempDir()
	want := writeLoginCommand(t, home, "agent-login-only", "#!/bin/sh\n")
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	a, err := aggregate.NewAgent("agent", "Agent", "agent-login-only", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolveAgentCommand(&a)
	if err != nil || got != want {
		t.Fatalf("resolveAgentCommand() = %q, %v; want %q", got, err, want)
	}
}
