package appagent

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoagent "github.com/jahrulnr/nusashell/infrastructure/repository/agent"
)

// installFixture wires an AgentApp with only the ports catalog installs
// touch: the agent store and a scripted detector.
func installFixture(t *testing.T, det dservice.AgentDetector, opts ...Option) *AgentApp {
	t.Helper()
	return New(repoagent.New(t.TempDir(), nil), nil, det, nil, opts...)
}

// waitInstall polls the install state until it reaches want.
func waitInstall(t *testing.T, app *AgentApp, id, want string) InstallStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st := app.installs.view(id)
		if st.State == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("install %s state = %q (%+v), want %q", id, st.State, st, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// installedDetector answers Detect with the agy candidate once installed
// flips, and runs the given installer script.
func installedDetector(installed *atomic.Bool, run func(ctx context.Context, command string, onOutput func(int)) (string, error)) fakeDetector {
	return fakeDetector{
		detectFn: func() []dservice.AgentCandidate {
			if !installed.Load() {
				return nil
			}
			return []dservice.AgentCandidate{{ID: "agy", Command: "/home/u/.local/bin/agy"}}
		},
		runInstallFn: run,
	}
}

// Catalog fills Command from the detector's candidates, matched by id —
// empty for a harness the detector does not find, for ids outside the
// catalog, and for every entry without a detector.
func TestCatalogFillsDetectedCommand(t *testing.T) {
	det := fakeDetector{detectFn: func() []dservice.AgentCandidate {
		return []dservice.AgentCandidate{
			{ID: "agy", Command: "/home/u/.local/bin/agy"},
			{ID: "not-in-catalog", Command: "/x/not-in-catalog"},
		}
	}}
	cat := installFixture(t, det).Catalog()
	byID := map[string]CatalogEntry{}
	for _, e := range cat.Entries {
		byID[e.ID] = e
	}
	if byID["agy"].Command != "/home/u/.local/bin/agy" {
		t.Fatalf("agy Command = %q", byID["agy"].Command)
	}
	if byID["opencode"].Command != "" || byID["kiro"].Command != "" {
		t.Fatalf("undetected commands = %q, %q", byID["opencode"].Command, byID["kiro"].Command)
	}
	// A nil detector leaves every Command empty but still serves the catalog.
	cat = installFixture(t, nil).Catalog()
	for _, e := range cat.Entries {
		if e.Command != "" {
			t.Fatalf("%s Command = %q with a nil detector", e.ID, e.Command)
		}
		if e.Status.State != installIdle {
			t.Fatalf("%s Status = %+v, want idle", e.ID, e.Status)
		}
	}
}

// StartInstall's ordered refusals: unknown id, no detector, already
// installed, and an install already running — the last answers the present
// status rather than an error.
func TestStartInstallRefusals(t *testing.T) {
	ctx := context.Background()

	t.Run("unknown id", func(t *testing.T) {
		app := installFixture(t, fakeDetector{})
		_, err := app.StartInstall(ctx, "not-an-agent")
		if err == nil || apperror.As(err).StatusCode() != 404 {
			t.Fatalf("err = %v, want 404", err)
		}
	})

	t.Run("no detector", func(t *testing.T) {
		app := installFixture(t, nil)
		_, err := app.StartInstall(ctx, "agy")
		if err == nil || apperror.As(err).StatusCode() != 503 {
			t.Fatalf("err = %v, want 503", err)
		}
	})

	t.Run("already installed", func(t *testing.T) {
		det := fakeDetector{detectFn: func() []dservice.AgentCandidate {
			return []dservice.AgentCandidate{{ID: "agy", Command: "/usr/local/bin/agy"}}
		}}
		app := installFixture(t, det)
		_, err := app.StartInstall(ctx, "agy")
		if code, name := updateCode(t, err); code != 409 || name != "agent_installed" {
			t.Fatalf("err = %d/%s, want 409/agent_installed", code, name)
		}
	})

	t.Run("already running answers the present status", func(t *testing.T) {
		hold := make(chan struct{})
		var closeOnce sync.Once
		release := func() { closeOnce.Do(func() { close(hold) }) }
		defer release()
		det := fakeDetector{runInstallFn: func(ctx context.Context, command string, onOutput func(int)) (string, error) {
			select {
			case <-hold:
			case <-ctx.Done():
			}
			return "", errors.New("stopped")
		}}
		app := installFixture(t, det)
		st, err := app.StartInstall(ctx, "agy")
		if err != nil || st.State != installRunning {
			t.Fatalf("first StartInstall = %+v, %v", st, err)
		}
		st, err = app.StartInstall(ctx, "agy")
		if err != nil || st.State != installRunning {
			t.Fatalf("second StartInstall = %+v, %v, want the running status", st, err)
		}
	})
}

// A started install runs exactly the command the catalog gives this
// host's platform — here Windows's PowerShell line whatever the test
// host is — and a verified install ends idle.
func TestStartInstallRunsThePlatformCommand(t *testing.T) {
	var gotCommand string
	installed := &atomic.Bool{}
	det := installedDetector(installed, func(ctx context.Context, command string, onOutput func(int)) (string, error) {
		gotCommand = command
		installed.Store(true)
		return "", nil
	})
	app := installFixture(t, det, WithHostOS("windows"))
	st, err := app.StartInstall(context.Background(), "agy")
	if err != nil || st.State != installRunning {
		t.Fatalf("StartInstall = %+v, %v", st, err)
	}
	waitInstall(t, app, "agy", installIdle)
	want := "irm https://antigravity.google/cli/install.ps1 | iex"
	if gotCommand != want {
		t.Fatalf("installer ran %q, want %q", gotCommand, want)
	}
}

// Two concurrent StartInstall calls claim the id once: every caller gets
// the installing status and the installer runs a single time.
func TestStartInstallConcurrentCallsRunOnce(t *testing.T) {
	entered := make(chan struct{})
	hold := make(chan struct{})
	var runs atomic.Int32
	var once, closeOnce sync.Once
	release := func() { closeOnce.Do(func() { close(hold) }) }
	defer release()
	det := fakeDetector{runInstallFn: func(ctx context.Context, command string, onOutput func(int)) (string, error) {
		if runs.Add(1) == 1 {
			once.Do(func() { close(entered) })
		}
		select {
		case <-hold:
		case <-ctx.Done():
		}
		return "", errors.New("stopped")
	}}
	app := installFixture(t, det)

	var wg sync.WaitGroup
	errs := make([]error, 8)
	states := make([]string, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			st, err := app.StartInstall(context.Background(), "agy")
			states[i], errs[i] = st.State, err
		}(i)
	}
	wg.Wait()
	<-entered
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("call %d err = %v", i, errs[i])
		}
		if states[i] != installRunning {
			t.Fatalf("call %d state = %q, want installing", i, states[i])
		}
	}
	release()
	waitInstall(t, app, "agy", installFailed)
	if n := runs.Load(); n != 1 {
		t.Fatalf("installer ran %d times, want 1", n)
	}
}

// Every way an install can end, with the exact status it leaves.
func TestInstallFinishOutcomes(t *testing.T) {
	ctx := context.Background()

	t.Run("cancel ends idle", func(t *testing.T) {
		var sawErr error
		det := fakeDetector{runInstallFn: func(ctx context.Context, command string, onOutput func(int)) (string, error) {
			<-ctx.Done()
			sawErr = ctx.Err()
			return "", ctx.Err()
		}}
		app := installFixture(t, det)
		if _, err := app.StartInstall(ctx, "agy"); err != nil {
			t.Fatal(err)
		}
		st, err := app.CancelInstall(ctx, "agy")
		if err != nil {
			t.Fatal(err)
		}
		if st.State != installIdle {
			t.Fatalf("CancelInstall = %+v, want idle", st)
		}
		waitInstall(t, app, "agy", installIdle)
		if sawErr != context.Canceled {
			t.Fatalf("installer saw %v, want context.Canceled", sawErr)
		}
	})

	t.Run("deadline fails with the hour message", func(t *testing.T) {
		app := installFixture(t, fakeDetector{runInstallFn: func(ctx context.Context, command string, onOutput func(int)) (string, error) {
			<-ctx.Done()
			return "partial download", ctx.Err()
		}})
		app.installs.limit = 50 * time.Millisecond
		if _, err := app.StartInstall(ctx, "agy"); err != nil {
			t.Fatal(err)
		}
		st := waitInstall(t, app, "agy", installFailed)
		if st.Message != "The installer did not finish in an hour." || st.Output != "partial download" {
			t.Fatalf("result = %+v", st)
		}
	})

	t.Run("run error with output", func(t *testing.T) {
		app := installFixture(t, fakeDetector{runInstallFn: func(context.Context, string, func(int)) (string, error) {
			return "curl: (22) The requested URL returned error: 404", errors.New("exit status 1")
		}})
		if _, err := app.StartInstall(ctx, "agy"); err != nil {
			t.Fatal(err)
		}
		st := waitInstall(t, app, "agy", installFailed)
		if st.Message != "The installer failed." ||
			st.Output != "curl: (22) The requested URL returned error: 404" {
			t.Fatalf("result = %+v", st)
		}
	})

	t.Run("run error without output", func(t *testing.T) {
		app := installFixture(t, fakeDetector{runInstallFn: func(context.Context, string, func(int)) (string, error) {
			return "", errors.New("exit status 1")
		}})
		if _, err := app.StartInstall(ctx, "agy"); err != nil {
			t.Fatal(err)
		}
		st := waitInstall(t, app, "agy", installFailed)
		if st.Message != "The installer failed: exit status 1." || st.Output != "" {
			t.Fatalf("result = %+v", st)
		}
	})

	t.Run("finished but not detected", func(t *testing.T) {
		app := installFixture(t, fakeDetector{runInstallFn: func(context.Context, string, func(int)) (string, error) {
			return "installed to /tmp/agy", nil
		}})
		if _, err := app.StartInstall(ctx, "agy"); err != nil {
			t.Fatal(err)
		}
		st := waitInstall(t, app, "agy", installFailed)
		want := "The installer finished, but NusaShell cannot find Antigravity CLI (Google) on this machine."
		if st.Message != want || st.Output != "installed to /tmp/agy" {
			t.Fatalf("result = %+v, want message %q", st, want)
		}
	})

	t.Run("finished and detected ends idle", func(t *testing.T) {
		installed := &atomic.Bool{}
		det := installedDetector(installed, func(context.Context, string, func(int)) (string, error) {
			installed.Store(true)
			return "", nil
		})
		app := installFixture(t, det)
		if _, err := app.StartInstall(ctx, "agy"); err != nil {
			t.Fatal(err)
		}
		st := waitInstall(t, app, "agy", installIdle)
		if st.Message != "" || st.Output != "" {
			t.Fatalf("result = %+v, want a clean idle", st)
		}
	})
}

// CancelInstall on nothing running answers idle, a failed record clears
// to idle, and the next StartInstall replaces a failure with a new run.
func TestCancelInstall(t *testing.T) {
	ctx := context.Background()

	t.Run("nothing running answers idle", func(t *testing.T) {
		app := installFixture(t, fakeDetector{})
		st, err := app.CancelInstall(ctx, "agy")
		if err != nil || st.State != installIdle {
			t.Fatalf("CancelInstall = %+v, %v", st, err)
		}
	})

	t.Run("unknown id is 404", func(t *testing.T) {
		app := installFixture(t, fakeDetector{})
		_, err := app.CancelInstall(ctx, "not-an-agent")
		if err == nil || apperror.As(err).StatusCode() != 404 {
			t.Fatalf("err = %v, want 404", err)
		}
	})

	t.Run("a failed status clears to idle", func(t *testing.T) {
		app := installFixture(t, fakeDetector{runInstallFn: func(context.Context, string, func(int)) (string, error) {
			return "", errors.New("exit status 1")
		}})
		if _, err := app.StartInstall(ctx, "agy"); err != nil {
			t.Fatal(err)
		}
		waitInstall(t, app, "agy", installFailed)
		st, err := app.CancelInstall(ctx, "agy")
		if err != nil || st.State != installIdle {
			t.Fatalf("CancelInstall = %+v, %v, want idle", st, err)
		}
		if st := app.installs.view("agy"); st.State != installIdle {
			t.Fatalf("status after clear = %+v", st)
		}
	})

	t.Run("the next StartInstall clears a failure", func(t *testing.T) {
		var calls atomic.Int32
		installed := &atomic.Bool{}
		det := installedDetector(installed, func(context.Context, string, func(int)) (string, error) {
			if calls.Add(1) == 1 {
				return "", errors.New("exit status 1")
			}
			installed.Store(true)
			return "", nil
		})
		app := installFixture(t, det)
		if _, err := app.StartInstall(ctx, "agy"); err != nil {
			t.Fatal(err)
		}
		waitInstall(t, app, "agy", installFailed)
		st, err := app.StartInstall(ctx, "agy")
		if err != nil || st.State != installRunning {
			t.Fatalf("second StartInstall = %+v, %v, want a fresh installing", st, err)
		}
		waitInstall(t, app, "agy", installIdle)
	})
}

// The installer's reported percentage reaches the catalog entry's status;
// a -1 report leaves the last one in place.
func TestInstallProgress(t *testing.T) {
	reported := make(chan struct{})
	release := make(chan struct{})
	var closeOnce sync.Once
	finish := func() { closeOnce.Do(func() { close(release) }) }
	defer finish()
	installed := &atomic.Bool{}
	det := installedDetector(installed, func(ctx context.Context, command string, onOutput func(int)) (string, error) {
		onOutput(40)
		onOutput(-1)
		close(reported)
		select {
		case <-release:
		case <-ctx.Done():
		}
		installed.Store(true)
		return "", nil
	})
	app := installFixture(t, det)
	if _, err := app.StartInstall(context.Background(), "agy"); err != nil {
		t.Fatal(err)
	}
	<-reported
	cat := app.Catalog()
	var entry *CatalogEntry
	for i := range cat.Entries {
		if cat.Entries[i].ID == "agy" {
			entry = &cat.Entries[i]
		}
	}
	if entry == nil {
		t.Fatal("agy missing from the catalog")
	}
	if entry.Status.State != installRunning || entry.Status.Progress == nil || *entry.Status.Progress != 40 {
		t.Fatalf("status = %+v, want installing at 40%%", entry.Status)
	}
	finish()
	st := waitInstall(t, app, "agy", installIdle)
	if st.Progress != nil {
		t.Fatalf("finished status = %+v, want no progress", st)
	}
}
