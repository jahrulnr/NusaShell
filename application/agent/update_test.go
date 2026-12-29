package appagent

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
)

// updateRuntime scripts the three runtime verbs the update flow uses; the
// rest of the port is unused here.
type updateRuntime struct {
	dservice.AgentRuntime
	mu          sync.Mutex
	commands    map[string]string
	commandErr  error
	exclusive   func(ctx context.Context, executable string, fn func(context.Context) error) error
	warmed      []string
	signInCmd   dservice.ShellCommand
	signInError error
}

func (r *updateRuntime) Command(a *aggregate.Agent) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.commandErr != nil {
		return "", r.commandErr
	}
	if c, ok := r.commands[a.ID()]; ok {
		return c, nil
	}
	return "/usr/local/bin/" + a.Command(), nil
}

func (r *updateRuntime) Exclusive(ctx context.Context, executable string, fn func(context.Context) error) error {
	r.mu.Lock()
	f := r.exclusive
	r.mu.Unlock()
	if f != nil {
		return f(ctx, executable, fn)
	}
	return fn(ctx)
}

func (r *updateRuntime) Warm(_ context.Context, a *aggregate.Agent) error {
	r.mu.Lock()
	r.warmed = append(r.warmed, a.ID())
	r.mu.Unlock()
	return nil
}

func (r *updateRuntime) Reload(string) {}

func (r *updateRuntime) SignInCommand(context.Context, *aggregate.Agent, string) (dservice.ShellCommand, error) {
	return r.signInCmd, r.signInError
}

func (r *updateRuntime) warmedIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.warmed...)
}

// fakeInstallations answers Inspect from a mutable record.
type fakeInstallations struct {
	mu    sync.Mutex
	inst  drepo.AgentInstallation
	found bool
	err   error
	calls int
}

func (f *fakeInstallations) Inspect(string) (drepo.AgentInstallation, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.inst, f.found, f.err
}

func (f *fakeInstallations) set(inst drepo.AgentInstallation, found bool, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inst, f.found, f.err = inst, found, err
}

// fakePackages records Latest and Install calls and scripts their results.
type installCall struct{ prefix, pkg, version string }

type fakePackages struct {
	mu        sync.Mutex
	latestFn  func(ctx context.Context, pkg string) (string, error)
	installFn func(ctx context.Context, prefix, pkg, version string) error
	latestN   int
	installs  []installCall
}

func (f *fakePackages) Latest(ctx context.Context, pkg string) (string, error) {
	f.mu.Lock()
	f.latestN++
	fn := f.latestFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, pkg)
	}
	return "", errors.New("no latest scripted")
}

func (f *fakePackages) Install(ctx context.Context, prefix, pkg, version string) error {
	f.mu.Lock()
	f.installs = append(f.installs, installCall{prefix, pkg, version})
	fn := f.installFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, prefix, pkg, version)
	}
	return nil
}

func (f *fakePackages) latestCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.latestN
}

func (f *fakePackages) installCalls() []installCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]installCall(nil), f.installs...)
}

// fakeDetector scripts the version probe, the self-update verbs, host
// detection, and catalog installs.
type fakeDetector struct {
	versionFn    func(ctx context.Context, command string) (string, bool)
	selfFn       func(command string) (string, bool)
	runSelfFn    func(ctx context.Context, command string, onOutput func(percent int)) error
	detectFn     func() []dservice.AgentCandidate
	runInstallFn func(ctx context.Context, command string, onOutput func(percent int)) (string, error)
}

func (f fakeDetector) Detect() []dservice.AgentCandidate {
	if f.detectFn != nil {
		return f.detectFn()
	}
	return nil
}

func (f fakeDetector) Version(ctx context.Context, command string) (string, bool) {
	if f.versionFn != nil {
		return f.versionFn(ctx, command)
	}
	return "", false
}

func (f fakeDetector) SelfUpdate(command string) (string, bool) {
	if f.selfFn != nil {
		return f.selfFn(command)
	}
	return "", false
}

func (f fakeDetector) RunSelfUpdate(ctx context.Context, command string, onOutput func(percent int)) error {
	if f.runSelfFn != nil {
		return f.runSelfFn(ctx, command, onOutput)
	}
	return errors.New("no self-update scripted")
}

func (f fakeDetector) RunInstall(ctx context.Context, command string, onOutput func(percent int)) (string, error) {
	if f.runInstallFn != nil {
		return f.runInstallFn(ctx, command, onOutput)
	}
	return "", errors.New("no install scripted")
}

// fakeShell is a sign-in terminal the test ends explicitly.
type fakeShell struct {
	waitOnce  sync.Once
	closeOnce sync.Once
	waitCh    chan struct{}
	closeCh   chan struct{}
}

func newFakeShell() *fakeShell {
	return &fakeShell{waitCh: make(chan struct{}), closeCh: make(chan struct{})}
}

func (s *fakeShell) Read([]byte) (int, error)    { return 0, io.EOF }
func (s *fakeShell) Write(p []byte) (int, error) { return len(p), nil }
func (s *fakeShell) Resize(int, int) error       { return nil }
func (s *fakeShell) Wait() error {
	s.waitOnce.Do(func() { close(s.waitCh) })
	return nil
}
func (s *fakeShell) Close() error {
	s.closeOnce.Do(func() { close(s.closeCh) })
	return nil
}

type fakeShells struct{ shell *fakeShell }

func (f *fakeShells) Open(context.Context, dservice.ShellCommand, int, int) (dservice.Shell, error) {
	return f.shell, nil
}

// updateFixture wires an AgentApp with every update port faked. A real
// secret store backs env literals, as the other agent tests do.
func updateFixture(t *testing.T, detector dservice.AgentDetector, opts ...Option) (*AgentApp, *updateRuntime, *fakeInstallations, *fakePackages) {
	t.Helper()
	rt := &updateRuntime{}
	insts := &fakeInstallations{}
	pkgs := &fakePackages{}
	secrets, err := reposecret.New(t.TempDir() + "/secrets.db")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	all := append([]Option{WithUpdates(insts, pkgs)}, opts...)
	return New(repoagent.New(dir+"/agents", secrets), rt, detector, nil, all...), rt, insts, pkgs
}

// recognizedInstall is the npm layout the fakes agree on.
func recognizedInstall(version string) drepo.AgentInstallation {
	return drepo.AgentInstallation{
		Package:    "@agentclientprotocol/claude-agent-acp",
		Version:    version,
		Prefix:     "/usr/local",
		Executable: "/usr/local/bin/claude-agent-acp",
	}
}

func saveUpdateAgent(t *testing.T, app *AgentApp, in Input) {
	t.Helper()
	if in.ID == "" {
		in.ID = "claude"
	}
	if in.Command == "" {
		in.Command = "claude-agent-acp"
	}
	if _, err := app.Upsert(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

// waitUpdate polls GET until the record reaches want; every read of an
// in-progress or fresh result answers as it is, so polling never restarts
// the check.
func waitUpdate(t *testing.T, app *AgentApp, id, want string) UpdateStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := app.UpdateStatus(context.Background(), id)
		if err != nil {
			t.Fatalf("UpdateStatus: %v", err)
		}
		if st.State == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("state = %q (%+v), want %q", st.State, st, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func updateCode(t *testing.T, err error) (int, string) {
	t.Helper()
	e := apperror.As(err)
	if e == nil {
		t.Fatalf("err = %v, want an apperror", err)
	}
	return e.StatusCode(), e.Code()
}

// Rule 3 + test 1: the first GET starts one check; later GETs poll it and
// a finished result stays fresh — ten quick reads cause one Latest call.
func TestUpdateStatusChecksOnceAndReportsAvailable(t *testing.T) {
	app, _, insts, pkgs := updateFixture(t, nil)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	saveUpdateAgent(t, app, Input{})

	gate := make(chan struct{})
	var gateOnce sync.Once
	release := func() { gateOnce.Do(func() { close(gate) }) }
	defer release()
	pkgs.mu.Lock()
	inner := pkgs.latestFn
	pkgs.latestFn = func(ctx context.Context, pkg string) (string, error) {
		<-gate
		return inner(ctx, pkg)
	}
	pkgs.mu.Unlock()

	st, err := app.UpdateStatus(context.Background(), "claude")
	if err != nil || st.State != updateChecking {
		t.Fatalf("first GET = %+v, %v; want checking", st, err)
	}
	// Reads during the check return it as it is and never restart it.
	for i := 0; i < 5; i++ {
		st, err = app.UpdateStatus(context.Background(), "claude")
		if err != nil || st.State != updateChecking {
			t.Fatalf("GET during check = %+v, %v", st, err)
		}
	}
	release()

	st = waitUpdate(t, app, "claude", updateAvailable)
	if st.InstalledVersion != "1.0.0" || st.LatestVersion != "2.0.0" {
		t.Fatalf("available = %+v", st)
	}
	// A finished result answers as it is: ten quick reads, one Latest.
	for i := 0; i < 10; i++ {
		st, err = app.UpdateStatus(context.Background(), "claude")
		if err != nil || st.State != updateAvailable {
			t.Fatalf("fresh GET = %+v, %v", st, err)
		}
	}
	if n := pkgs.latestCalls(); n != 1 {
		t.Fatalf("Latest calls = %d, want 1", n)
	}
}

// Test 2: every finished check state with its exact message.
func TestUpdateStatusFinishedStates(t *testing.T) {
	ctx := context.Background()

	t.Run("current", func(t *testing.T) {
		app, _, insts, pkgs := updateFixture(t, nil)
		insts.set(recognizedInstall("2.0.0"), true, nil)
		pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
		saveUpdateAgent(t, app, Input{})
		st := waitUpdate(t, app, "claude", updateCurrent)
		if st.InstalledVersion != "2.0.0" || st.LatestVersion != "2.0.0" || st.Message != "" {
			t.Fatalf("current = %+v", st)
		}
	})

	t.Run("unknown known cli", func(t *testing.T) {
		det := fakeDetector{versionFn: func(context.Context, string) (string, bool) { return "1.4.2", true }}
		app, _, insts, _ := updateFixture(t, det)
		insts.set(drepo.AgentInstallation{}, false, nil)
		saveUpdateAgent(t, app, Input{})
		st := waitUpdate(t, app, "claude", updateUnknown)
		if st.InstalledVersion != "1.4.2" ||
			st.Message != "NusaShell can't update this agent yet. Use the agent's own update command." {
			t.Fatalf("unknown known = %+v", st)
		}
	})

	t.Run("unknown unknown command", func(t *testing.T) {
		det := fakeDetector{versionFn: func(context.Context, string) (string, bool) { return "", false }}
		app, _, insts, _ := updateFixture(t, det)
		insts.set(drepo.AgentInstallation{}, false, nil)
		saveUpdateAgent(t, app, Input{})
		st := waitUpdate(t, app, "claude", updateUnknown)
		if st.InstalledVersion != "" || st.Message != "NusaShell can't tell how this agent was installed." {
			t.Fatalf("unknown unknown = %+v", st)
		}
	})

	t.Run("registry failure", func(t *testing.T) {
		app, _, insts, pkgs := updateFixture(t, nil)
		insts.set(recognizedInstall("1.0.0"), true, nil)
		pkgs.latestFn = func(context.Context, string) (string, error) { return "", errors.New("dial tcp: refused") }
		saveUpdateAgent(t, app, Input{})
		st := waitUpdate(t, app, "claude", updateError)
		if st.InstalledVersion != "1.0.0" || st.Message != "Could not reach the npm registry." {
			t.Fatalf("registry failure = %+v", st)
		}
	})

	t.Run("missing command", func(t *testing.T) {
		app, rt, _, _ := updateFixture(t, nil)
		rt.mu.Lock()
		rt.commandErr = errors.New(" LookPath: executable file not found")
		rt.mu.Unlock()
		saveUpdateAgent(t, app, Input{})
		st := waitUpdate(t, app, "claude", updateError)
		if st.Message != "The agent's command was not found." {
			t.Fatalf("missing command = %+v", st)
		}
	})

	t.Run("unreadable installation", func(t *testing.T) {
		app, _, insts, _ := updateFixture(t, nil)
		insts.set(drepo.AgentInstallation{}, false, errors.New("permission denied"))
		saveUpdateAgent(t, app, Input{})
		st := waitUpdate(t, app, "claude", updateError)
		if st.Message != "Could not read the agent's installation." {
			t.Fatalf("unreadable = %+v", st)
		}
	})

	// An unknown agent id is the store's own 404, not an update state.
	app, _, _, _ := updateFixture(t, nil)
	if _, err := app.UpdateStatus(ctx, "missing"); err == nil || apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown agent GET err = %v, want 404", err)
	}
}

// Test 3: the adapter-only message names the variable, never its value.
func TestUpdateStatusAdapterOnlyMessage(t *testing.T) {
	app, _, insts, pkgs := updateFixture(t, nil)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	saveUpdateAgent(t, app, Input{Env: map[string]string{"CLAUDE_CODE_EXECUTABLE": "/secret/path/to/claude"}})

	st := waitUpdate(t, app, "claude", updateAvailable)
	want := "This updates the ACP adapter only. The agent itself runs from CLAUDE_CODE_EXECUTABLE."
	if st.Message != want {
		t.Fatalf("message = %q, want %q", st.Message, want)
	}
	if strings.Contains(st.Message, "/secret/path/to/claude") {
		t.Fatalf("message leaks the env value: %q", st.Message)
	}
}

// Test 4: POST claims the update; waiting shows while Exclusive has not
// run fn, updating inside Install, updated after — with exact install args.
func TestStartUpdateRunsThroughTheBarrier(t *testing.T) {
	app, rt, insts, pkgs := updateFixture(t, nil)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	saveUpdateAgent(t, app, Input{})
	waitUpdate(t, app, "claude", updateAvailable)

	enterExclusive := make(chan struct{})
	releaseExclusive := make(chan struct{})
	enterInstall := make(chan struct{})
	releaseInstall := make(chan struct{})
	var once, relExOnce, relInOnce sync.Once
	releaseEx := func() { relExOnce.Do(func() { close(releaseExclusive) }) }
	releaseIn := func() { relInOnce.Do(func() { close(releaseInstall) }) }
	defer func() { releaseEx(); releaseIn() }()
	rt.mu.Lock()
	rt.exclusive = func(ctx context.Context, executable string, fn func(context.Context) error) error {
		if executable != "/usr/local/bin/claude-agent-acp" {
			t.Errorf("Exclusive executable = %q", executable)
		}
		once.Do(func() { close(enterExclusive) })
		<-releaseExclusive
		return fn(ctx)
	}
	rt.mu.Unlock()
	pkgs.mu.Lock()
	pkgs.installFn = func(ctx context.Context, prefix, pkg, version string) error {
		close(enterInstall)
		<-releaseInstall
		insts.set(recognizedInstall("2.0.0"), true, nil)
		return nil
	}
	pkgs.mu.Unlock()

	st, err := app.StartUpdate(context.Background(), "claude")
	if err != nil {
		t.Fatalf("StartUpdate: %v", err)
	}
	if st.State != updateWaiting {
		t.Fatalf("POST = %+v, want waiting", st)
	}
	<-enterExclusive
	// The barrier is held but fn has not run: still waiting.
	if st, _ := app.UpdateStatus(context.Background(), "claude"); st.State != updateWaiting {
		t.Fatalf("inside Exclusive before fn = %q, want waiting", st.State)
	}
	releaseEx()
	<-enterInstall
	if st, _ := app.UpdateStatus(context.Background(), "claude"); st.State != updateUpdating {
		t.Fatalf("inside Install = %q, want updating", st.State)
	}
	releaseIn()

	st = waitUpdate(t, app, "claude", updateUpdated)
	if st.InstalledVersion != "2.0.0" || st.LatestVersion != "2.0.0" ||
		st.Message != "The next message starts the new version." {
		t.Fatalf("updated = %+v", st)
	}
	calls := pkgs.installCalls()
	if len(calls) != 1 || calls[0] != (installCall{"/usr/local", "@agentclientprotocol/claude-agent-acp", "2.0.0"}) {
		t.Fatalf("Install calls = %+v", calls)
	}
}

// Test 5: every terminal result rule 9 and 10 name.
func TestStartUpdateTerminalResults(t *testing.T) {
	ctx := context.Background()
	pkg := "@agentclientprotocol/claude-agent-acp"

	setup := func(t *testing.T) (*AgentApp, *fakeInstallations, *fakePackages) {
		app, rt, insts, pkgs := updateFixture(t, nil)
		insts.set(recognizedInstall("1.0.0"), true, nil)
		pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
		pkgs.installFn = func(context.Context, string, string, string) error { return nil }
		saveUpdateAgent(t, app, Input{})
		waitUpdate(t, app, "claude", updateAvailable)
		// Let the update run to its end without a held barrier.
		rt.mu.Lock()
		rt.exclusive = func(ctx context.Context, _ string, fn func(context.Context) error) error { return fn(ctx) }
		rt.mu.Unlock()
		return app, insts, pkgs
	}

	t.Run("install failed still recognized", func(t *testing.T) {
		app, insts, pkgs := setup(t)
		pkgs.mu.Lock()
		pkgs.installFn = func(context.Context, string, string, string) error { return errors.New("npm error E403") }
		pkgs.mu.Unlock()
		if _, err := app.StartUpdate(ctx, "claude"); err != nil {
			t.Fatal(err)
		}
		st := waitUpdate(t, app, "claude", updateError)
		want := "The update failed: npm error E403. Version 1.0.0 is still installed."
		if st.Message != want || st.InstalledVersion != "1.0.0" {
			t.Fatalf("result = %+v, want message %q", st, want)
		}
		_ = insts
	})

	t.Run("install succeeded wrong version", func(t *testing.T) {
		app, insts, pkgs := setup(t)
		pkgs.mu.Lock()
		pkgs.installFn = func(context.Context, string, string, string) error {
			insts.set(recognizedInstall("1.5.0"), true, nil)
			return nil
		}
		pkgs.mu.Unlock()
		if _, err := app.StartUpdate(ctx, "claude"); err != nil {
			t.Fatal(err)
		}
		st := waitUpdate(t, app, "claude", updateError)
		want := "npm finished, but version 1.5.0 is installed."
		if st.Message != want || st.InstalledVersion != "1.5.0" {
			t.Fatalf("result = %+v, want message %q", st, want)
		}
	})

	t.Run("agent missing after install", func(t *testing.T) {
		app, insts, pkgs := setup(t)
		pkgs.mu.Lock()
		pkgs.installFn = func(context.Context, string, string, string) error {
			insts.set(drepo.AgentInstallation{}, false, nil)
			return nil
		}
		pkgs.mu.Unlock()
		if _, err := app.StartUpdate(ctx, "claude"); err != nil {
			t.Fatal(err)
		}
		st := waitUpdate(t, app, "claude", updateError)
		want := "The update failed and the agent is missing. Run: npm install -g " + pkg + "@2.0.0"
		if st.Message != want || st.InstalledVersion != "" {
			t.Fatalf("result = %+v, want message %q", st, want)
		}
	})

	t.Run("exclusive failed", func(t *testing.T) {
		app, rt, insts, pkgs := updateFixture(t, nil)
		insts.set(recognizedInstall("1.0.0"), true, nil)
		pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
		saveUpdateAgent(t, app, Input{})
		waitUpdate(t, app, "claude", updateAvailable)
		rt.mu.Lock()
		rt.exclusive = func(context.Context, string, func(context.Context) error) error {
			return errors.New("runtime is shut down.")
		}
		rt.mu.Unlock()
		if _, err := app.StartUpdate(ctx, "claude"); err != nil {
			t.Fatal(err)
		}
		st := waitUpdate(t, app, "claude", updateError)
		want := "The update did not run: runtime is shut down"
		if st.Message != want {
			t.Fatalf("result = %+v, want message %q", st, want)
		}
	})

	t.Run("install failed but target on disk", func(t *testing.T) {
		app, insts, pkgs := setup(t)
		pkgs.mu.Lock()
		pkgs.installFn = func(context.Context, string, string, string) error {
			insts.set(recognizedInstall("2.0.0"), true, nil)
			return errors.New("npm warn weird exit")
		}
		pkgs.mu.Unlock()
		if _, err := app.StartUpdate(ctx, "claude"); err != nil {
			t.Fatal(err)
		}
		// Rule 10: the disk version is the target, so this is updated.
		st := waitUpdate(t, app, "claude", updateUpdated)
		if st.InstalledVersion != "2.0.0" {
			t.Fatalf("result = %+v", st)
		}
	})
}

// Test 6: two agents on one installation share the record; the second
// POST conflicts, and a burst of simultaneous POSTs installs once.
func TestStartUpdateSharedInstallation(t *testing.T) {
	ctx := context.Background()
	app, _, insts, pkgs := updateFixture(t, nil)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	saveUpdateAgent(t, app, Input{ID: "first", Command: "claude-agent-acp"})
	saveUpdateAgent(t, app, Input{ID: "second", Command: "other-acp"})

	// Both checks see the same installation executable.
	waitUpdate(t, app, "first", updateAvailable)
	waitUpdate(t, app, "second", updateAvailable)

	enterInstall := make(chan struct{})
	releaseInstall := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseInstall) }) }
	defer release()
	pkgs.mu.Lock()
	pkgs.installFn = func(context.Context, string, string, string) error {
		close(enterInstall)
		<-releaseInstall
		insts.set(recognizedInstall("2.0.0"), true, nil)
		return nil
	}
	pkgs.mu.Unlock()

	if _, err := app.StartUpdate(ctx, "first"); err != nil {
		t.Fatalf("first POST: %v", err)
	}
	// The second agent's record is the shared one — waiting before fn
	// runs, updating inside Install; both are the same progress.
	deadline := time.Now().Add(2 * time.Second)
	for {
		st, err := app.UpdateStatus(ctx, "second")
		if err != nil {
			t.Fatal(err)
		}
		if st.State == updateWaiting || st.State == updateUpdating {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("second GET = %+v, want waiting or updating", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := app.StartUpdate(ctx, "second"); err == nil {
		t.Fatal("second POST succeeded")
	} else if code, name := updateCode(t, err); code != 409 || name != "agent_update_running" {
		t.Fatalf("second POST = %d/%s, want 409/agent_update_running", code, name)
	}
	<-enterInstall
	release()
	waitUpdate(t, app, "first", updateUpdated)
	waitUpdate(t, app, "second", updateUpdated)
	if n := len(pkgs.installCalls()); n != 1 {
		t.Fatalf("Install calls = %d, want 1", n)
	}
}

// Two simultaneous POSTs on one available record claim it once. The
// barrier holds so every loser sees the shared waiting record.
func TestStartUpdateSimultaneousPostsInstallOnce(t *testing.T) {
	ctx := context.Background()
	app, rt, insts, pkgs := updateFixture(t, nil)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	saveUpdateAgent(t, app, Input{})
	waitUpdate(t, app, "claude", updateAvailable)

	enter := make(chan struct{})
	release := make(chan struct{})
	var once, releaseOnce sync.Once
	releaseGate := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseGate()
	rt.mu.Lock()
	rt.exclusive = func(ctx context.Context, _ string, fn func(context.Context) error) error {
		once.Do(func() { close(enter) })
		<-release
		return fn(ctx)
	}
	rt.mu.Unlock()

	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = app.StartUpdate(ctx, "claude")
		}(i)
	}
	wg.Wait()
	<-enter
	wins := 0
	for _, err := range errs {
		if err == nil {
			wins++
			continue
		}
		if code, name := updateCode(t, err); code != 409 || name != "agent_update_running" {
			t.Fatalf("POST err = %d/%s, want 409/agent_update_running", code, name)
		}
	}
	if wins != 1 {
		t.Fatalf("winning POSTs = %d, want 1", wins)
	}
	releaseGate()
	// The fake install leaves 1.0.0 on disk, so the result is the
	// version-mismatch error — what matters is Install ran once.
	waitUpdate(t, app, "claude", updateError)
	if n := len(pkgs.installCalls()); n != 1 {
		t.Fatalf("Install calls = %d, want 1", n)
	}
}

// Test 7: POST conflicts by record state, and Install never runs.
func TestStartUpdateConflicts(t *testing.T) {
	ctx := context.Background()
	app, _, insts, pkgs := updateFixture(t, nil)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	saveUpdateAgent(t, app, Input{ID: "claude", Command: "claude-agent-acp"})
	saveUpdateAgent(t, app, Input{ID: "other", Command: "other-acp"})
	// "other" never gets a check: its installation is unrecognized.
	insts.set(drepo.AgentInstallation{}, false, nil)
	waitUpdate(t, app, "other", updateUnknown)

	// No record at all.
	if _, err := app.StartUpdate(ctx, "missing-record"); err == nil {
		t.Fatal("POST on an unchecked agent succeeded")
	} else if code, _ := updateCode(t, err); code != 404 {
		t.Fatalf("unknown agent = %d, want the store's 404", code)
	}

	// current: recognized and up to date.
	insts.set(recognizedInstall("2.0.0"), true, nil)
	waitUpdate(t, app, "claude", updateCurrent)
	if _, err := app.StartUpdate(ctx, "claude"); err == nil {
		t.Fatal("POST on current succeeded")
	} else if code, name := updateCode(t, err); code != 409 || name != "agent_update_unavailable" {
		t.Fatalf("current POST = %d/%s", code, name)
	}

	// checking: seed an in-progress record directly — a finished result
	// stays fresh for updateResultFresh, so a real check cannot be
	// restarted this soon after the current one.
	app.updates.mu.Lock()
	app.updates.records["claude"] = &updateRecord{state: updateChecking}
	app.updates.mu.Unlock()
	if _, err := app.StartUpdate(ctx, "claude"); err == nil {
		t.Fatal("POST while checking succeeded")
	} else if code, name := updateCode(t, err); code != 409 || name != "agent_update_running" {
		t.Fatalf("checking POST = %d/%s", code, name)
	}
	// Drop the seed and let a real check finish the flow.
	app.updates.mu.Lock()
	delete(app.updates.records, "claude")
	app.updates.mu.Unlock()
	insts.set(recognizedInstall("1.0.0"), true, nil)
	waitUpdate(t, app, "claude", updateAvailable)

	if n := len(pkgs.installCalls()); n != 0 {
		t.Fatalf("Install ran %d times on refused POSTs", n)
	}
}

// Test 8: a sign-in terminal blocks the update; the count releases once on
// Wait or Close, whichever comes first.
func TestStartUpdateSignInGate(t *testing.T) {
	ctx := context.Background()
	newApp := func(t *testing.T) (*AgentApp, *fakeShell) {
		app, rt, insts, pkgs := updateFixture(t, nil)
		insts.set(recognizedInstall("1.0.0"), true, nil)
		pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
		saveUpdateAgent(t, app, Input{})
		waitUpdate(t, app, "claude", updateAvailable)
		shell := newFakeShell()
		app.UseShells(&fakeShells{shell: shell})
		rt.mu.Lock()
		rt.signInCmd = dservice.ShellCommand{Argv: []string{"claude", "auth"}}
		rt.mu.Unlock()
		return app, shell
	}

	postCode := func(t *testing.T, app *AgentApp) (int, string, error) {
		t.Helper()
		_, err := app.StartUpdate(ctx, "claude")
		if err == nil {
			return 0, "", nil
		}
		code, name := updateCode(t, err)
		return code, name, err
	}

	t.Run("open sign-in refuses", func(t *testing.T) {
		app, shell := newApp(t)
		sh, err := app.SignIn(ctx, "claude", "terminal", 80, 24)
		if err != nil {
			t.Fatalf("SignIn: %v", err)
		}
		code, name, _ := postCode(t, app)
		if code != 409 || name != "agent_signing_in" {
			t.Fatalf("POST during sign-in = %d/%s", code, name)
		}
		// Wait releases the count; the update may now start.
		if err := sh.Wait(); err != nil {
			t.Fatal(err)
		}
		<-shell.waitCh
		if code, name, err := postCode(t, app); err != nil || code != 0 {
			t.Fatalf("POST after Wait = %d/%s, %v", code, name, err)
		}
	})

	t.Run("close without wait releases", func(t *testing.T) {
		app, _ := newApp(t)
		sh, err := app.SignIn(ctx, "claude", "terminal", 80, 24)
		if err != nil {
			t.Fatalf("SignIn: %v", err)
		}
		if err := sh.Close(); err != nil {
			t.Fatal(err)
		}
		if code, name, err := postCode(t, app); err != nil || code != 0 {
			t.Fatalf("POST after Close = %d/%s, %v", code, name, err)
		}
	})

	t.Run("sign-in during waiting refused", func(t *testing.T) {
		app, _, insts, pkgs := updateFixture(t, nil)
		insts.set(recognizedInstall("1.0.0"), true, nil)
		pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
		saveUpdateAgent(t, app, Input{})
		waitUpdate(t, app, "claude", updateAvailable)
		shell := newFakeShell()
		app.UseShells(&fakeShells{shell: shell})
		rt := app.runtime.(*updateRuntime)
		rt.mu.Lock()
		rt.signInCmd = dservice.ShellCommand{Argv: []string{"claude", "auth"}}
		enter := make(chan struct{})
		release := make(chan struct{})
		rt.exclusive = func(ctx context.Context, _ string, fn func(context.Context) error) error {
			close(enter)
			<-release
			return fn(ctx)
		}
		rt.mu.Unlock()
		defer close(release)
		if _, err := app.StartUpdate(ctx, "claude"); err != nil {
			t.Fatalf("POST: %v", err)
		}
		<-enter
		_, err := app.SignIn(ctx, "claude", "terminal", 80, 24)
		if err == nil {
			t.Fatal("SignIn during update succeeded")
		} else if code, name := updateCode(t, err); code != 409 || name != "agent_update_running" {
			t.Fatalf("SignIn during waiting = %d/%s", code, name)
		}
	})
}

// Test 9: the request's cancellation does not reach the background update.
func TestStartUpdateSurvivesRequestCancel(t *testing.T) {
	app, _, insts, pkgs := updateFixture(t, nil)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	pkgs.installFn = func(context.Context, string, string, string) error {
		insts.set(recognizedInstall("2.0.0"), true, nil)
		return nil
	}
	saveUpdateAgent(t, app, Input{})
	waitUpdate(t, app, "claude", updateAvailable)

	ctx, cancel := context.WithCancel(context.Background())
	if _, err := app.StartUpdate(ctx, "claude"); err != nil {
		t.Fatalf("StartUpdate: %v", err)
	}
	cancel()
	st := waitUpdate(t, app, "claude", updateUpdated)
	if st.State != updateUpdated {
		t.Fatalf("result = %+v", st)
	}
}

// Test 10: resident agents warm after the hold releases, on success and
// on failure alike.
func TestStartUpdateWarmsResidentAgents(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name      string
		installFn func(context.Context, string, string, string) error
	}{
		{"success", func(context.Context, string, string, string) error { return nil }},
		{"failure", func(context.Context, string, string, string) error { return errors.New("boom") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _, insts, pkgs := updateFixture(t, nil)
			insts.set(recognizedInstall("1.0.0"), true, nil)
			pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
			pkgs.installFn = tc.installFn
			if tc.name == "success" {
				pkgs.installFn = func(ctx context.Context, p, k, v string) error {
					err := tc.installFn(ctx, p, k, v)
					insts.set(recognizedInstall("2.0.0"), true, nil)
					return err
				}
			}
			saveUpdateAgent(t, app, Input{AutoStart: true})
			waitUpdate(t, app, "claude", updateAvailable)
			rt := app.runtime.(*updateRuntime)
			// Upsert itself warms a resident agent; count only the
			// warms the finished update adds.
			before := len(rt.warmedIDs())
			if _, err := app.StartUpdate(ctx, "claude"); err != nil {
				t.Fatal(err)
			}
			want := updateUpdated
			if tc.name == "failure" {
				want = updateError
			}
			waitUpdate(t, app, "claude", want)
			deadline := time.Now().Add(2 * time.Second)
			for len(rt.warmedIDs()) <= before && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if got := rt.warmedIDs(); len(got) != before+1 || got[len(got)-1] != "claude" {
				t.Fatalf("warmed = %v, want one more claude warm after %d", got, before)
			}
		})
	}
}

// Test 11: an installation that changed during the barrier wait fails
// before Install runs.
func TestStartUpdateInstallationChanged(t *testing.T) {
	app, rt, insts, pkgs := updateFixture(t, nil)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	saveUpdateAgent(t, app, Input{})
	waitUpdate(t, app, "claude", updateAvailable)

	rt.mu.Lock()
	rt.exclusive = func(ctx context.Context, _ string, fn func(context.Context) error) error {
		// The package manager swaps the prefix while the barrier waits.
		changed := recognizedInstall("1.0.0")
		changed.Prefix = "/opt/homebrew"
		insts.set(changed, true, nil)
		return fn(ctx)
	}
	rt.mu.Unlock()
	if _, err := app.StartUpdate(context.Background(), "claude"); err != nil {
		t.Fatal(err)
	}
	st := waitUpdate(t, app, "claude", updateError)
	if st.Message != "The installation changed. Check again." {
		t.Fatalf("result = %+v", st)
	}
	if n := len(pkgs.installCalls()); n != 0 {
		t.Fatalf("Install ran %d times", n)
	}
}

// Test 12: an edit drops a finished record; the next POST has nothing.
func TestUpsertDropsFinishedUpdateRecord(t *testing.T) {
	app, _, insts, pkgs := updateFixture(t, nil)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	saveUpdateAgent(t, app, Input{})
	waitUpdate(t, app, "claude", updateAvailable)

	saveUpdateAgent(t, app, Input{Command: "claude-agent-acp"})
	if _, err := app.StartUpdate(context.Background(), "claude"); err == nil {
		t.Fatal("POST after Upsert succeeded")
	} else if code, name := updateCode(t, err); code != 409 || name != "agent_update_unavailable" {
		t.Fatalf("POST after Upsert = %d/%s", code, name)
	}
}

// Without WithUpdates both endpoints answer 503.
func TestUpdateUnavailableWithoutPorts(t *testing.T) {
	app, _, _, _ := updateFixture(t, nil)
	app.installations = nil
	app.packages = nil
	saveUpdateAgent(t, app, Input{})
	if _, err := app.UpdateStatus(context.Background(), "claude"); err == nil || apperror.As(err).StatusCode() != 503 {
		t.Fatalf("GET err = %v, want 503", err)
	}
	if _, err := app.StartUpdate(context.Background(), "claude"); err == nil || apperror.As(err).StatusCode() != 503 {
		t.Fatalf("POST err = %v, want 503", err)
	}
}
