package appagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// probeRuntime answers Probe with a scripted result and records every
// runtime call — a probe must reach Probe and nothing else.
type probeRuntime struct {
	dservice.AgentRuntime
	result dservice.AgentProbe
	err    error
	// hang makes Probe wait on the caller's context like a harness that
	// never answers initialize — the deadline tests' stuck agent.
	hang bool

	calls []string
	agent *aggregate.Agent
}

func (p *probeRuntime) record(name string) {
	p.calls = append(p.calls, name)
}

func (p *probeRuntime) Probe(ctx context.Context, a *aggregate.Agent) (dservice.AgentProbe, error) {
	p.calls = append(p.calls, "Probe")
	cp := *a
	p.agent = &cp
	if p.hang {
		<-ctx.Done()
		return dservice.AgentProbe{}, ctx.Err()
	}
	return p.result, p.err
}

func (p *probeRuntime) Warm(context.Context, *aggregate.Agent) error {
	p.record("Warm")
	return nil
}
func (p *probeRuntime) Reload(string) { p.record("Reload") }

func (p *probeRuntime) Exclusive(ctx context.Context, _ string, fn func(context.Context) error) error {
	return fn(ctx)
}
func (p *probeRuntime) Prompt(context.Context, dservice.AgentPrompt, event.TurnEventHandler, dservice.Approver) error {
	p.record("Prompt")
	return nil
}

// countingRepo wraps the file store and counts the record operations a
// probe must never reach.
type countingRepo struct {
	drepo.Agent
	saves    int
	inspects int
	loads    int
}

func (r *countingRepo) Save(ctx context.Context, a *aggregate.Agent) error {
	r.saves++
	return r.Agent.Save(ctx, a)
}

func (r *countingRepo) Inspect(ctx context.Context, id string) (*aggregate.Agent, error) {
	r.inspects++
	return r.Agent.Inspect(ctx, id)
}

func (r *countingRepo) Load(ctx context.Context, id string) (*aggregate.Agent, error) {
	r.loads++
	return r.Agent.Load(ctx, id)
}

func probeFixture(t *testing.T, rt *probeRuntime) (*AgentApp, *countingRepo) {
	t.Helper()
	repo := &countingRepo{Agent: repoagent.New(t.TempDir(), nil)}
	return New(repo, rt, nil, nil), repo
}

func TestProbeProvesACandidateWithoutStoringIt(t *testing.T) {
	rt := &probeRuntime{result: dservice.AgentProbe{Models: []string{"m1", "m2"}}}
	app, repo := probeFixture(t, rt)
	out, err := app.Probe(context.Background(), ProbeInput{
		Command: "cursor-agent", Args: []string{"--acp"}, Env: map[string]string{"API_KEY": "literal"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.AuthNeeded || len(out.Models) != 2 || out.Models[0] != "m1" || out.Error != "" {
		t.Fatalf("result = %+v", out)
	}
	if repo.saves != 0 || repo.inspects != 0 {
		t.Fatalf("probe touched the store: saves=%d inspects=%d", repo.saves, repo.inspects)
	}
	if len(rt.calls) != 1 || rt.calls[0] != "Probe" {
		t.Fatalf("runtime calls = %v, want only Probe", rt.calls)
	}
	a := rt.agent
	if a == nil || a.Command() != "cursor-agent" || !slices.Equal(a.Args(), []string{"--acp"}) {
		t.Fatalf("probed agent = %+v", a)
	}
	if !strings.HasPrefix(a.ID(), "probe-") {
		t.Fatalf("probe id = %q, want a probe- handle that cannot collide with a record", a.ID())
	}
	if got := a.Env()["API_KEY"]; got != "literal" {
		t.Fatalf("probe env API_KEY = %q, want the literal the launch would get", got)
	}
}

func TestProbeReportsAuthNeededWithItsMethods(t *testing.T) {
	rt := &probeRuntime{result: dservice.AgentProbe{
		AuthNeeded: true,
		AuthMethods: []dservice.AgentAuthMethod{
			{ID: "oauth", Name: "OAuth", Type: "oauth"},
			{ID: "term", Name: "Terminal", Type: "terminal",
				Command: []string{"agent", "login"}, Env: map[string]string{"TOKEN": "***"}},
		},
	}}
	app, repo := probeFixture(t, rt)
	out, err := app.Probe(context.Background(), ProbeInput{Command: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || !out.AuthNeeded {
		t.Fatalf("result = %+v, want ok=false authNeeded=true", out)
	}
	if len(out.AuthMethods) != 2 || out.AuthMethods[0].ID != "oauth" || out.AuthMethods[1].Type != "terminal" {
		t.Fatalf("auth methods = %+v", out.AuthMethods)
	}
	if out.AuthMethods[1].Env == nil || (*out.AuthMethods[1].Env)["TOKEN"] != "***" {
		t.Fatalf("terminal env = %+v", out.AuthMethods[1].Env)
	}
	if repo.saves != 0 || repo.inspects != 0 {
		t.Fatalf("probe touched the store: saves=%d inspects=%d", repo.saves, repo.inspects)
	}
}

func TestProbeRefusesAnEmptyModelList(t *testing.T) {
	rt := &probeRuntime{result: dservice.AgentProbe{}}
	app, _ := probeFixture(t, rt)
	out, err := app.Probe(context.Background(), ProbeInput{Command: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK || out.AuthNeeded {
		t.Fatalf("result = %+v, want ok=false", out)
	}
	if !strings.Contains(out.Error, "no models") {
		t.Fatalf("error = %q, want it to name the missing models", out.Error)
	}
}

func TestProbeReportsARuntimeFailureAsAnAnswer(t *testing.T) {
	rt := &probeRuntime{err: apperror.New(502, "agent failed to start",
		errors.New(`exec: "cursor-agent": executable file not found in $PATH`))}
	app, _ := probeFixture(t, rt)
	out, err := app.Probe(context.Background(), ProbeInput{Command: "cursor-agent"})
	if err != nil {
		t.Fatalf("a failed probe is an answer, not a Go error: %v", err)
	}
	if out.OK || out.Error == "" {
		t.Fatalf("result = %+v", out)
	}
	if !strings.Contains(out.Error, "agent failed to start") || !strings.Contains(out.Error, "not found") {
		t.Fatalf("error = %q, want the cause chain the owner can act on", out.Error)
	}
}

func TestProbeRejectsAnEmptyCommand(t *testing.T) {
	rt := &probeRuntime{}
	app, _ := probeFixture(t, rt)
	_, err := app.Probe(context.Background(), ProbeInput{Command: "  "})
	if err == nil || apperror.As(err).StatusCode() != 400 {
		t.Fatalf("err = %v, want a 400 like Upsert", err)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime calls = %v, want none for invalid input", rt.calls)
	}
}

func TestProbeNeedsARuntime(t *testing.T) {
	app := New(repoagent.New(t.TempDir(), nil), nil, nil, nil)
	_, err := app.Probe(context.Background(), ProbeInput{Command: "agent"})
	if err == nil || apperror.As(err).StatusCode() != 503 {
		t.Fatalf("err = %v, want a 503", err)
	}
}

// A stored id probes the stored definition: the runtime sees the stored
// command and args and the environment resolved from the vault — the same
// launch a turn would make — under a disposable probe- id, and the verdict
// passes through unchanged.
func TestProbeLoadsAStoredAgentWithResolvedEnv(t *testing.T) {
	dir := t.TempDir()
	secrets, err := reposecret.New(dir + "/secrets.db")
	if err != nil {
		t.Fatal(err)
	}
	rt := &probeRuntime{result: dservice.AgentProbe{Models: []string{"m1"}}}
	app := New(repoagent.New(dir+"/agents", secrets), rt, nil, nil)
	if _, err := app.Upsert(context.Background(), Input{
		ID: "fake", Name: "Fake", Command: "fake", Args: []string{"acp"},
		Env: map[string]string{"API_KEY": "s3cret"},
	}); err != nil {
		t.Fatal(err)
	}
	out, err := app.Probe(context.Background(), ProbeInput{ID: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.OK || len(out.Models) != 1 || out.Models[0] != "m1" {
		t.Fatalf("result = %+v, want the runtime's verdict passed through", out)
	}
	a := rt.agent
	if a == nil || a.Command() != "fake" || !slices.Equal(a.Args(), []string{"acp"}) {
		t.Fatalf("probed agent = %+v", a)
	}
	if !strings.HasPrefix(a.ID(), "probe-") {
		t.Fatalf("probe id = %q, want a probe- handle", a.ID())
	}
	if got := a.Env()["API_KEY"]; got != "s3cret" {
		t.Fatalf("probe env API_KEY = %q, want the vaulted value resolved", got)
	}
}

// An id mixed with any candidate field is refused before the store or the
// runtime is touched — exactly one form per probe.
func TestProbeRejectsIDMixedWithCandidateFields(t *testing.T) {
	rt := &probeRuntime{}
	app, repo := probeFixture(t, rt)
	for _, in := range []ProbeInput{
		{ID: "x", Command: "c"},
		{ID: "x", Args: []string{"a"}},
		{ID: "x", Env: map[string]string{"K": "v"}},
	} {
		_, err := app.Probe(context.Background(), in)
		if err == nil || apperror.As(err).StatusCode() != 400 ||
			!strings.Contains(err.Error(), "probe takes either id or command, args, and env, not both") {
			t.Fatalf("in %+v: err = %v, want the 400 both-forms refusal", in, err)
		}
	}
	if repo.loads != 0 || repo.inspects != 0 || repo.saves != 0 {
		t.Fatalf("mixed probe touched the store: loads=%d inspects=%d saves=%d", repo.loads, repo.inspects, repo.saves)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime calls = %v, want none", rt.calls)
	}
}

// An unknown id is the repository's own 404, not a probe failure — and the
// runtime is never asked.
func TestProbeUnknownIDIsTheRepositories404(t *testing.T) {
	rt := &probeRuntime{}
	app, repo := probeFixture(t, rt)
	_, err := app.Probe(context.Background(), ProbeInput{ID: "ghost"})
	if err == nil || apperror.As(err).StatusCode() != 404 {
		t.Fatalf("err = %v, want the repository's 404", err)
	}
	if repo.loads != 1 {
		t.Fatalf("loads = %d, want 1", repo.loads)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("runtime calls = %v, want none", rt.calls)
	}
}

// No runtime answers before any repository read, stored id or not.
func TestProbeStoredIDNeedsARuntime(t *testing.T) {
	repo := &countingRepo{Agent: repoagent.New(t.TempDir(), nil)}
	app := New(repo, nil, nil, nil)
	_, err := app.Probe(context.Background(), ProbeInput{ID: "x"})
	if err == nil || apperror.As(err).StatusCode() != 503 {
		t.Fatalf("err = %v, want a 503", err)
	}
	if repo.loads != 0 {
		t.Fatal("no runtime must answer 503 before any repository read")
	}
}

// A stored-id probe hangs on the same deadline a candidate does: the
// verdict is the server's own timeout, not a different path.
func TestProbeStoredIDTimesOutLikeACandidate(t *testing.T) {
	rt := &probeRuntime{hang: true}
	repo := &countingRepo{Agent: repoagent.New(t.TempDir(), nil)}
	app := New(repo, rt, nil, nil, WithProbeDeadline(50*time.Millisecond))
	if _, err := app.Upsert(context.Background(), Input{ID: "hang", Name: "Hang", Command: "agent"}); err != nil {
		t.Fatal(err)
	}
	out, err := app.Probe(context.Background(), ProbeInput{ID: "hang"})
	if err != nil {
		t.Fatal(err)
	}
	if !out.TimedOut || out.OK {
		t.Fatalf("result = %+v, want timedOut=true ok=false", out)
	}
	if !strings.Contains(out.Error, "did not answer within") {
		t.Fatalf("error = %q, want it to name the deadline", out.Error)
	}
}

// The probe proves a command; it must never become a way to run an
// installer. The app and HTTP packages spawn nothing — the runtime owns
// the one exec path.
func TestProbeAddsNoInstallPath(t *testing.T) {
	for _, dir := range []string{".", "../../infrastructure/delivery/http/agent"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			src, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			for _, needle := range []string{"exec.Command", "os.StartProcess", `"os/exec"`} {
				if strings.Contains(string(src), needle) {
					t.Errorf("%s/%s spawns a process (%s) — the probe must not add an install path", dir, name, needle)
				}
			}
		}
	}
}

// The deadline is the ACP client's own initialize budget: a harness that a
// normal cold start would already have given up on cannot hold the wizard
// longer than that.
func TestProbeDeadlineIsTheColdStartBudget(t *testing.T) {
	if ProbeDeadline != 90*time.Second {
		t.Fatalf("ProbeDeadline = %v, want 90s — the acp initialize budget", ProbeDeadline)
	}
}

// A harness that never answers is the server's own verdict, not the
// harness's failure: TimedOut names our deadline, the error says how long
// we waited, and nothing was saved while it hung.
func TestProbeTimedOutIsTheServersOwnVerdict(t *testing.T) {
	rt := &probeRuntime{hang: true}
	repo := &countingRepo{Agent: repoagent.New(t.TempDir(), nil)}
	app := New(repo, rt, nil, nil, WithProbeDeadline(50*time.Millisecond))
	start := time.Now()
	out, err := app.Probe(context.Background(), ProbeInput{Command: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("probe took %v — the deadline did not bound it", elapsed)
	}
	if !out.TimedOut || out.OK {
		t.Fatalf("result = %+v, want timedOut=true ok=false", out)
	}
	if !strings.Contains(out.Error, "did not answer within") {
		t.Fatalf("error = %q, want it to name the deadline", out.Error)
	}
	if repo.saves != 0 || repo.inspects != 0 {
		t.Fatalf("probe touched the store: saves=%d inspects=%d", repo.saves, repo.inspects)
	}
}

// A caller that goes away is not a timeout: its cancellation is the
// ordinary failure path, chained like any other runtime error.
func TestProbeAfterCallerCancellationIsNotATimeout(t *testing.T) {
	rt := &probeRuntime{hang: true}
	app, _ := probeFixture(t, rt)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, err := app.Probe(ctx, ProbeInput{Command: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if out.TimedOut {
		t.Fatalf("result = %+v — a caller cancel must not read as the server deadline", out)
	}
	if out.OK || !strings.Contains(out.Error, "canceled") {
		t.Fatalf("result = %+v, want the chained cancellation as the error", out)
	}
}

// A caller that brings a shorter deadline is not the server's timeout
// either: the harness may simply have been slower than the caller's budget,
// so the answer is the chained context error, not "did not answer within".
func TestProbeAfterACallerDeadlineIsNotATimeout(t *testing.T) {
	rt := &probeRuntime{hang: true}
	app := New(nil, rt, nil, nil, WithProbeDeadline(5*time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	out, err := app.Probe(ctx, ProbeInput{Command: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if out.TimedOut || out.OK {
		t.Fatalf("result = %+v — a caller deadline must not read as the server timeout", out)
	}
	if !strings.Contains(out.Error, "deadline exceeded") || strings.Contains(out.Error, "did not answer within") {
		t.Fatalf("error = %q, want the chained caller deadline", out.Error)
	}
}
