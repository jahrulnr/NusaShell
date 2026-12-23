package agent

import (
	"context"
	"errors"
	"testing"
)

// runFunc records the probe's shape and answers a canned stdout.
type probeRun struct {
	calls int
	env   []string
	dir   string
	name  string
	args  []string
	out   string
	err   error
}

func (p *probeRun) run(_ context.Context, env []string, dir, name string, args ...string) ([]byte, []byte, error) {
	p.calls++
	p.env = env
	p.dir = dir
	p.name = name
	p.args = append([]string(nil), args...)
	return []byte(p.out), nil, p.err
}

func TestDetectorVersionParsesKnownCLIs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		stdout  string
		want    string
	}{
		{"devin dated build", "/usr/local/bin/devin", "2026.12.01-2cce722\n", "2026.12.01-2cce722"},
		{"devin release line", "devin", "devin 3000.18.2 (b22fc24837bd)\n", "3000.18.2"},
		{"opencode prefixed", "/opt/bin/opencode", "opencode v2.4.3\n", "2.4.3"},
		{"plain semver", "/usr/bin/gemini", "1.6.3\n", "1.6.3"},
		{"package banner", "/usr/bin/codex-acp", "@agentclientprotocol/codex-acp 2.14.1\n", "2.14.1"},
		{"cmd suffix", "/opt/bin/devin.cmd", "devin 3000.18.2\n", "3000.18.2"},
		{"bat suffix", "/opt/bin/opencode.bat", "opencode v2.4.3\n", "2.4.3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &probeRun{out: tc.stdout}
			d := Detector{Run: p.run, LoginPath: func() string { return "/login/bin" }}
			got, known := d.Version(context.Background(), tc.command)
			if !known || got != tc.want {
				t.Fatalf("Version = %q, %v; want %q, true", got, known, tc.want)
			}
			if p.calls != 1 {
				t.Fatalf("probe ran %d times", p.calls)
			}
			if p.name != tc.command || len(p.args) != 1 || p.args[0] != "--version" {
				t.Fatalf("probe ran %q %q", p.name, p.args)
			}
			if p.dir != "" {
				t.Fatalf("probe dir = %q, want empty", p.dir)
			}
			wantEnv := []string{"PATH=/login/bin"}
			if len(p.env) != 1 || p.env[0] != wantEnv[0] {
				t.Fatalf("probe env = %q, want %q", p.env, wantEnv)
			}
		})
	}
}

// A command that is not a known CLI's binary is never run.
func TestDetectorVersionUnknownCommandNeverRuns(t *testing.T) {
	p := &probeRun{}
	d := Detector{Run: p.run}
	for _, command := range []string{"/usr/bin/not-an-agent", "mytool.sh", ""} {
		got, known := d.Version(context.Background(), command)
		if known || got != "" {
			t.Fatalf("Version(%q) = %q, %v; want \"\", false", command, got, known)
		}
	}
	if p.calls != 0 {
		t.Fatalf("unknown commands ran %d probes", p.calls)
	}
}

// A failed probe or output with no version-shaped token is known-but-
// versionless.
func TestDetectorVersionFailureAndNoMatch(t *testing.T) {
	p := &probeRun{err: errors.New("exit status 1")}
	d := Detector{Run: p.run}
	if got, known := d.Version(context.Background(), "devin"); !known || got != "" {
		t.Fatalf("failed probe = %q, %v; want \"\", true", got, known)
	}
	p.err, p.out = nil, "no version here\n"
	if got, known := d.Version(context.Background(), "devin"); !known || got != "" {
		t.Fatalf("no-match probe = %q, %v; want \"\", true", got, known)
	}
}

// A nil Run reports known without executing anything.
func TestDetectorVersionNilRun(t *testing.T) {
	d := Detector{}
	if got, known := d.Version(context.Background(), "devin"); !known || got != "" {
		t.Fatalf("nil Run = %q, %v; want \"\", true", got, known)
	}
}
