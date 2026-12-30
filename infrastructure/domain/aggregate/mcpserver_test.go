package aggregate

import (
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// threadEnv is a stdio-only opt-in: it names one environment variable,
// survives a stdio relaunch, and a move to a remote transport clears it.
func TestMCPServerThreadEnv(t *testing.T) {
	s, err := NewMCPServer("", "bridge", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetStdio("run", []string{"serve"}, map[string]string{"BASE": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetThreadEnv("VIRDES_SESSION"); err != nil {
		t.Fatal(err)
	}
	if s.ThreadEnv() != "VIRDES_SESSION" {
		t.Fatalf("threadEnv = %q", s.ThreadEnv())
	}
	// A stdio relaunch keeps the opt-in.
	if err := s.SetStdio("run2", nil, nil); err != nil {
		t.Fatal(err)
	}
	if s.ThreadEnv() != "VIRDES_SESSION" {
		t.Fatalf("threadEnv after stdio relaunch = %q", s.ThreadEnv())
	}
	// Names that are not environment variables are refused.
	for _, bad := range []string{"9BAD", "HAS-DASH", "HAS SPACE", "A=B"} {
		if err := s.SetThreadEnv(bad); err == nil {
			t.Fatalf("SetThreadEnv(%q) accepted", bad)
		}
	}
	if s.ThreadEnv() != "VIRDES_SESSION" {
		t.Fatalf("a refused name changed threadEnv to %q", s.ThreadEnv())
	}
	// A remote transport has no process environment: the opt-in clears.
	if err := s.SetRemote(enum.MCPHTTP, "https://example.com/mcp", nil); err != nil {
		t.Fatal(err)
	}
	if s.ThreadEnv() != "" {
		t.Fatalf("threadEnv after SetRemote = %q", s.ThreadEnv())
	}
	// And it cannot be set on the remote server.
	if err := s.SetThreadEnv("VIRDES_SESSION"); err == nil {
		t.Fatal("SetThreadEnv accepted on a remote server")
	}
}

func TestMCPServerBuiltin(t *testing.T) {
	now := time.Now()
	owner, err := NewMCPServer("", "docs", now)
	if err != nil {
		t.Fatal(err)
	}
	if owner.Builtin() {
		t.Fatal("an owner server is not builtin")
	}
	contributed, err := NewContributedMCPServer("", "computer", now)
	if err != nil {
		t.Fatal(err)
	}
	if !contributed.Builtin() {
		t.Fatal("a contributed server is builtin")
	}
}
