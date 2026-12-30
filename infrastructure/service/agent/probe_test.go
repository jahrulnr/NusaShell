package agent

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func probeCandidate(t *testing.T, id string, env map[string]string) *aggregate.Agent {
	t.Helper()
	a, err := aggregate.NewAgent(id, id, buildFake(t), nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetEnv(env); err != nil {
		t.Fatal(err)
	}
	return &a
}

func TestProbeAnswersAndLeavesNothingBehind(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	a := probeCandidate(t, "candidate", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	probe, err := rt.Probe(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if probe.AuthNeeded {
		t.Fatalf("probe = %+v, want no sign-in needed", probe)
	}
	for _, want := range []string{"fake-fast", "fake-smart"} {
		if !slices.Contains(probe.Models, want) {
			t.Fatalf("models = %v, want %s among them", probe.Models, want)
		}
	}
	// The probe is a proof, not a registration: no process stays in the
	// table, no model list is cached, no status row appears.
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.procs) != 0 || len(rt.sessions) != 0 || len(rt.models) != 0 || len(rt.status) != 0 {
		t.Fatalf("probe left state behind: procs=%d sessions=%d models=%d status=%d",
			len(rt.procs), len(rt.sessions), len(rt.models), len(rt.status))
	}
}

func TestProbeReportsAuthNeededWithItsMethods(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	a := probeCandidate(t, "candidate", map[string]string{"FAKE_ACP_AUTH": "1"})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	probe, err := rt.Probe(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if !probe.AuthNeeded {
		t.Fatalf("probe = %+v, want authNeeded", probe)
	}
	if len(probe.AuthMethods) != 2 {
		t.Fatalf("auth methods = %+v", probe.AuthMethods)
	}
	var terminal bool
	for _, m := range probe.AuthMethods {
		if m.Type == "terminal" {
			terminal = true
			if !slices.Contains(m.Command, "--login") {
				t.Fatalf("terminal command = %v, want the method's args appended", m.Command)
			}
		}
	}
	if !terminal {
		t.Fatalf("auth methods = %+v, want the terminal one carried", probe.AuthMethods)
	}
	if len(probe.Models) != 0 {
		t.Fatalf("models = %v, want none behind a sign-in wall", probe.Models)
	}
}

// auth/status answering "unauthenticated" marks the probe even though the
// session opened and listed its models — the agent can say it is signed
// out while still showing a surface.
func TestProbeAuthStatusUnauthenticated(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	a := probeCandidate(t, "candidate", map[string]string{
		"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_OPEN": "1", "FAKE_ACP_AUTH_STATUS": "1",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	probe, err := rt.Probe(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if !probe.AuthNeeded {
		t.Fatalf("probe = %+v, want authNeeded", probe)
	}
	if len(probe.Models) == 0 {
		t.Fatalf("models = %v, want the opened session's list kept", probe.Models)
	}
	if len(probe.AuthMethods) == 0 {
		t.Fatalf("auth methods = %+v, want the sign-in methods kept", probe.AuthMethods)
	}
}

// Every auth/status answer but "unauthenticated" — another state, an
// unknown one, or a failed call — leaves the probe's verdict alone.
func TestProbeAuthStatusOtherAnswers(t *testing.T) {
	for name, extra := range map[string]map[string]string{
		"authenticated": {"FAKE_ACP_AUTH_STATE": "authenticated"},
		"unknown":       {"FAKE_ACP_AUTH_STATE": "unknown"},
		"error":         {"FAKE_ACP_AUTH_STATUS_ERR": "1"},
	} {
		t.Run(name, func(t *testing.T) {
			rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
			t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
			env := map[string]string{
				"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_OPEN": "1", "FAKE_ACP_AUTH_STATUS": "1",
			}
			for k, v := range extra {
				env[k] = v
			}
			a := probeCandidate(t, "candidate", env)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			probe, err := rt.Probe(ctx, a)
			if err != nil {
				t.Fatal(err)
			}
			if probe.AuthNeeded {
				t.Fatalf("probe = %+v, want no authNeeded", probe)
			}
		})
	}
}

// Without auth/status the probe falls back to the surface: sign-in methods
// with no model list means the agent hides itself until signed in; methods
// beside a model list, or neither, means nothing to sign in for.
func TestProbeAuthNeededWithoutAuthStatus(t *testing.T) {
	cases := []struct {
		name     string
		env      map[string]string
		wantNeed bool
	}{
		{"methods no models", map[string]string{
			"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_OPEN": "1", "FAKE_ACP_NO_MODELS": "1",
		}, true},
		{"no methods no models", map[string]string{
			"FAKE_ACP_NO_MODELS": "1",
		}, false},
		{"methods with models", map[string]string{
			"FAKE_ACP_AUTH": "1", "FAKE_ACP_AUTH_OPEN": "1",
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
			t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
			a := probeCandidate(t, "candidate", tc.env)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			probe, err := rt.Probe(ctx, a)
			if err != nil {
				t.Fatal(err)
			}
			if probe.AuthNeeded != tc.wantNeed {
				t.Fatalf("probe = %+v, want authNeeded %v", probe, tc.wantNeed)
			}
		})
	}
}

func TestProbeReportsAnUnlaunchableCommand(t *testing.T) {
	rt := New(Options{ClientName: "nusashell-test", ClientVersion: "0"})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	a, err := aggregate.NewAgent("bad", "Bad", "nushell-definitely-missing-binary", nil, enum.ApprovalPolicyAsk)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err = rt.Probe(ctx, &a)
	if err == nil || apperror.As(err).StatusCode() != 502 {
		t.Fatalf("err = %v, want a 502 the wizard can show", err)
	}
}
