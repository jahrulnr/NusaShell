package appagent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// selfInstallKey is the installation key a devin-shaped self-update
// record carries into Exclusive.
const selfInstallKey = "/home/tester/.local/share/devin/cli/_versions/*/bin/devin"

// selfCtl is the mutable script a self-update fixture's detector reads.
type selfCtl struct {
	version    string
	key        string
	selfOK     bool
	runErr     error
	unreadable bool
	run        func(ctx context.Context, onOutput func(percent int)) error
}

// selfFixture wires an AgentApp whose detector reports every command as
// the same self-updating installation; the check finds no npm layout.
func selfFixture(t *testing.T, ctl *selfCtl) (*AgentApp, *updateRuntime, *fakeInstallations, *fakePackages) {
	t.Helper()
	det := fakeDetector{
		versionFn: func(context.Context, string) (string, bool) {
			if ctl.unreadable {
				return "", true
			}
			return ctl.version, true
		},
		selfFn: func(string) (string, bool) { return ctl.key, ctl.selfOK },
		runSelfFn: func(ctx context.Context, _ string, onOutput func(percent int)) error {
			if ctl.run != nil {
				return ctl.run(ctx, onOutput)
			}
			return ctl.runErr
		},
	}
	return updateFixture(t, det)
}

func newSelfCtl() *selfCtl {
	return &selfCtl{version: "1.0.0", key: selfInstallKey, selfOK: true}
}

func saveSelfAgent(t *testing.T, app *AgentApp, id, command string) {
	t.Helper()
	saveUpdateAgent(t, app, Input{ID: id, Command: command})
}

// F6: a self-updating CLI checks to unchecked — installed version, the
// own-updater message, no latest — and never touches the registry.
func TestUpdateStatusUnchecked(t *testing.T) {
	ctl := newSelfCtl()
	app, _, insts, pkgs := selfFixture(t, ctl)
	saveSelfAgent(t, app, "devin", "devin")

	st := waitUpdate(t, app, "devin", updateUnchecked)
	if st.InstalledVersion != "1.0.0" || st.LatestVersion != "" {
		t.Fatalf("unchecked = %+v", st)
	}
	want := "Update runs the agent's own updater, which installs a newer version if there is one."
	if st.Message != want {
		t.Fatalf("message = %q, want %q", st.Message, want)
	}
	if n := pkgs.latestCalls(); n != 0 {
		t.Fatalf("Latest calls = %d, want 0", n)
	}
	if n := len(pkgs.installCalls()); n != 0 {
		t.Fatalf("Install calls = %d, want 0", n)
	}
	_ = insts
}

// F6: a self-update whose version probe reads nothing is an error, not
// an unchecked offer.
func TestUpdateStatusUncheckedUnreadableVersion(t *testing.T) {
	ctl := newSelfCtl()
	ctl.version = ""
	app, _, _, _ := selfFixture(t, ctl)
	saveSelfAgent(t, app, "devin", "devin")
	st := waitUpdate(t, app, "devin", updateError)
	if st.Message != "Could not read the agent's version." {
		t.Fatalf("result = %+v", st)
	}
}

// F6: POST on unchecked runs the CLI's own updater inside Exclusive and
// reports updated when the version moved.
func TestStartUpdateSelfUpdated(t *testing.T) {
	ctl := newSelfCtl()
	ctl.run = func(context.Context, func(int)) error {
		ctl.version = "2.0.0"
		return nil
	}
	app, rt, _, pkgs := selfFixture(t, ctl)
	saveSelfAgent(t, app, "devin", "devin")
	waitUpdate(t, app, "devin", updateUnchecked)

	var gotExe string
	rt.mu.Lock()
	rt.exclusive = func(ctx context.Context, executable string, fn func(context.Context) error) error {
		gotExe = executable
		return fn(ctx)
	}
	rt.mu.Unlock()

	st, err := app.StartUpdate(context.Background(), "devin")
	if err != nil {
		t.Fatalf("StartUpdate: %v", err)
	}
	if st.State != updateWaiting {
		t.Fatalf("POST = %+v, want waiting", st)
	}
	st = waitUpdate(t, app, "devin", updateUpdated)
	if st.InstalledVersion != "2.0.0" || st.LatestVersion != "" ||
		st.Message != "The next message starts the new version." {
		t.Fatalf("updated = %+v", st)
	}
	if gotExe != selfInstallKey {
		t.Fatalf("Exclusive executable = %q, want the installation key %q", gotExe, selfInstallKey)
	}
	if n := len(pkgs.installCalls()); n != 0 {
		t.Fatalf("Install calls = %d, want 0 — the npm path must not run", n)
	}
}

// F6: an updater that leaves the same version installed reports current.
func TestStartUpdateSelfCurrent(t *testing.T) {
	ctl := newSelfCtl()
	app, _, _, _ := selfFixture(t, ctl)
	saveSelfAgent(t, app, "devin", "devin")
	waitUpdate(t, app, "devin", updateUnchecked)

	if _, err := app.StartUpdate(context.Background(), "devin"); err != nil {
		t.Fatalf("StartUpdate: %v", err)
	}
	st := waitUpdate(t, app, "devin", updateCurrent)
	if st.InstalledVersion != "1.0.0" || st.LatestVersion != "" || st.Message != "" {
		t.Fatalf("current = %+v", st)
	}
}

// F6: updater failures — the version unchanged says "still installed",
// a moved version says "is installed".
func TestStartUpdateSelfFailures(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		move    string // version the updater leaves behind; "" keeps 1.0.0
		runErr  error
		wantMsg string
	}{
		{"unchanged", "", errors.New("the updater ended with an error"),
			"The update failed: the updater ended with an error. Version 1.0.0 is still installed."},
		{"changed", "1.5.0", errors.New("download failed"),
			"The update failed: download failed. Version 1.5.0 is installed."},
		{"timeout", "", errors.New("the updater did not finish in time"),
			"The update failed: the updater did not finish in time. Version 1.0.0 is still installed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctl := newSelfCtl()
			ctl.runErr = tc.runErr
			ctl.run = func(context.Context, func(int)) error {
				if tc.move != "" {
					ctl.version = tc.move
				}
				return tc.runErr
			}
			app, _, _, _ := selfFixture(t, ctl)
			saveSelfAgent(t, app, "devin", "devin")
			waitUpdate(t, app, "devin", updateUnchecked)
			if _, err := app.StartUpdate(ctx, "devin"); err != nil {
				t.Fatalf("StartUpdate: %v", err)
			}
			st := waitUpdate(t, app, "devin", updateError)
			if st.Message != tc.wantMsg {
				t.Fatalf("result = %+v, want message %q", st, tc.wantMsg)
			}
			wantInstalled := tc.move
			if wantInstalled == "" {
				wantInstalled = "1.0.0"
			}
			if st.InstalledVersion != wantInstalled || st.LatestVersion != "" {
				t.Fatalf("result = %+v, want installed %q and empty latest", st, wantInstalled)
			}
		})
	}
}

// A version probe that reads nothing before the updater runs falls back
// to the checked version, so a successful run that changes nothing
// reports current — never updated.
func TestStartUpdateSelfUnreadableBeforeRun(t *testing.T) {
	ctl := newSelfCtl()
	app, _, _, _ := selfFixture(t, ctl)
	saveSelfAgent(t, app, "devin", "devin")
	waitUpdate(t, app, "devin", updateUnchecked)

	ctl.unreadable = true
	ctl.run = func(context.Context, func(int)) error {
		ctl.unreadable = false
		return nil
	}
	if _, err := app.StartUpdate(context.Background(), "devin"); err != nil {
		t.Fatalf("StartUpdate: %v", err)
	}
	st := waitUpdate(t, app, "devin", updateCurrent)
	if st.InstalledVersion != "1.0.0" || st.LatestVersion != "" || st.Message != "" {
		t.Fatalf("current = %+v", st)
	}
}

// F6: an agent that no longer starts after the run is an error carrying
// no installed version.
func TestStartUpdateSelfUnreadableAfter(t *testing.T) {
	ctl := newSelfCtl()
	ctl.run = func(context.Context, func(int)) error {
		ctl.version = ""
		return nil
	}
	app, _, _, _ := selfFixture(t, ctl)
	saveSelfAgent(t, app, "devin", "devin")
	waitUpdate(t, app, "devin", updateUnchecked)
	if _, err := app.StartUpdate(context.Background(), "devin"); err != nil {
		t.Fatalf("StartUpdate: %v", err)
	}
	st := waitUpdate(t, app, "devin", updateError)
	want := "The update ran, but the agent no longer starts. Reinstall it with its own installer."
	if st.Message != want || st.InstalledVersion != "" {
		t.Fatalf("result = %+v, want message %q", st, want)
	}
}

// F6: the installation moving between check and run fails before the
// updater starts.
func TestStartUpdateSelfInstallationChanged(t *testing.T) {
	ctl := newSelfCtl()
	app, rt, _, _ := selfFixture(t, ctl)
	saveSelfAgent(t, app, "devin", "devin")
	waitUpdate(t, app, "devin", updateUnchecked)

	ran := false
	rt.mu.Lock()
	rt.exclusive = func(ctx context.Context, _ string, fn func(context.Context) error) error {
		ctl.key = "/other/installation"
		ran = true
		return fn(ctx)
	}
	rt.mu.Unlock()
	if _, err := app.StartUpdate(context.Background(), "devin"); err != nil {
		t.Fatal(err)
	}
	st := waitUpdate(t, app, "devin", updateError)
	if st.Message != "The installation changed. Check again." {
		t.Fatalf("result = %+v", st)
	}
	if !ran {
		t.Fatal("Exclusive never ran")
	}
}

// F6: two stored agents on one self-updating installation share the
// progress; the second POST conflicts and both end updated.
func TestStartUpdateSelfSharedInstallation(t *testing.T) {
	ctx := context.Background()
	ctl := newSelfCtl()
	enterRun := make(chan struct{})
	releaseRun := make(chan struct{})
	var once, releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseRun) }) }
	defer release()
	ctl.run = func(context.Context, func(int)) error {
		once.Do(func() { close(enterRun) })
		<-releaseRun
		ctl.version = "2.0.0"
		return nil
	}
	app, _, _, _ := selfFixture(t, ctl)
	saveSelfAgent(t, app, "first", "devin")
	saveSelfAgent(t, app, "second", "opencode")

	waitUpdate(t, app, "first", updateUnchecked)
	waitUpdate(t, app, "second", updateUnchecked)

	if _, err := app.StartUpdate(ctx, "first"); err != nil {
		t.Fatalf("first POST: %v", err)
	}
	// The second agent's record is the shared one — waiting before the
	// updater runs, updating inside it; both are the same progress.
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
	<-enterRun
	release()
	waitUpdate(t, app, "first", updateUpdated)
	waitUpdate(t, app, "second", updateUpdated)
}

// F6: an npm-managed agent is untouched by the self-update path — the
// detector is present but its SelfUpdate refuses, and the check still
// goes through the registry.
func TestStartUpdateNpmPathWithDetector(t *testing.T) {
	ctx := context.Background()
	det := fakeDetector{selfFn: func(string) (string, bool) { return "", false }}
	app, _, insts, pkgs := updateFixture(t, det)
	insts.set(recognizedInstall("1.0.0"), true, nil)
	pkgs.latestFn = func(context.Context, string) (string, error) { return "2.0.0", nil }
	pkgs.installFn = func(context.Context, string, string, string) error {
		insts.set(recognizedInstall("2.0.0"), true, nil)
		return nil
	}
	saveUpdateAgent(t, app, Input{})
	waitUpdate(t, app, "claude", updateAvailable)
	if _, err := app.StartUpdate(ctx, "claude"); err != nil {
		t.Fatal(err)
	}
	st := waitUpdate(t, app, "claude", updateUpdated)
	if st.InstalledVersion != "2.0.0" || st.LatestVersion != "2.0.0" {
		t.Fatalf("updated = %+v", st)
	}
	calls := pkgs.installCalls()
	if len(calls) != 1 || calls[0].pkg != "@agentclientprotocol/claude-agent-acp" || calls[0].version != "2.0.0" {
		t.Fatalf("Install calls = %+v", calls)
	}
}

// F7: while a self-update runs, the status carries the updater's
// reported percentage and the download note; a finished update reports
// no progress and no elapsed time.
func TestStartUpdateSelfProgress(t *testing.T) {
	ctl := newSelfCtl()
	reported := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	defer finish()
	ctl.run = func(_ context.Context, onOutput func(int)) error {
		onOutput(34)
		close(reported)
		<-release
		ctl.version = "2.0.0"
		return nil
	}
	app, _, _, _ := selfFixture(t, ctl)
	saveSelfAgent(t, app, "devin", "devin")
	waitUpdate(t, app, "devin", updateUnchecked)

	if _, err := app.StartUpdate(context.Background(), "devin"); err != nil {
		t.Fatalf("StartUpdate: %v", err)
	}
	<-reported
	st, err := app.UpdateStatus(context.Background(), "devin")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != updateUpdating {
		t.Fatalf("state = %q, want updating", st.State)
	}
	if st.Progress == nil || *st.Progress != 34 {
		t.Fatalf("progress = %v, want 34", st.Progress)
	}
	want := "The download can take several minutes. You can close this window."
	if st.Message != want {
		t.Fatalf("message = %q, want %q", st.Message, want)
	}
	if st.ElapsedSeconds < 0 {
		t.Fatalf("elapsedSeconds = %d", st.ElapsedSeconds)
	}
	finish()
	st = waitUpdate(t, app, "devin", updateUpdated)
	if st.Progress != nil || st.ElapsedSeconds != 0 {
		t.Fatalf("finished = %+v, want no progress and zero elapsed", st)
	}
}

// F7: output that names no percentage — onOutput's -1 — leaves the last
// reported progress in place.
func TestStartUpdateSelfProgressUnchanged(t *testing.T) {
	ctl := newSelfCtl()
	reported := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	defer finish()
	ctl.run = func(_ context.Context, onOutput func(int)) error {
		onOutput(34)
		onOutput(-1)
		onOutput(-1)
		close(reported)
		<-release
		ctl.version = "2.0.0"
		return nil
	}
	app, _, _, _ := selfFixture(t, ctl)
	saveSelfAgent(t, app, "devin", "devin")
	waitUpdate(t, app, "devin", updateUnchecked)

	if _, err := app.StartUpdate(context.Background(), "devin"); err != nil {
		t.Fatalf("StartUpdate: %v", err)
	}
	<-reported
	st, err := app.UpdateStatus(context.Background(), "devin")
	if err != nil {
		t.Fatal(err)
	}
	if st.Progress == nil || *st.Progress != 34 {
		t.Fatalf("progress = %v, want the earlier 34", st.Progress)
	}
	finish()
	waitUpdate(t, app, "devin", updateUpdated)
}

// F7: an updater silent for selfIdle is stopped and reports the real
// detector's deadline text; one that keeps printing is not. The fakes
// return the same error text Detector.RunSelfUpdate produces, since the
// port hands the application only the finished error.
func TestStartUpdateSelfIdle(t *testing.T) {
	t.Run("silent updater stopped", func(t *testing.T) {
		ctl := newSelfCtl()
		ctl.run = func(ctx context.Context, _ func(int)) error {
			<-ctx.Done()
			return errors.New("the updater did not finish in time")
		}
		app, _, _, _ := selfFixture(t, ctl)
		app.updates.selfIdle = 50 * time.Millisecond
		saveSelfAgent(t, app, "devin", "devin")
		waitUpdate(t, app, "devin", updateUnchecked)
		if _, err := app.StartUpdate(context.Background(), "devin"); err != nil {
			t.Fatalf("StartUpdate: %v", err)
		}
		st := waitUpdate(t, app, "devin", updateError)
		if !strings.Contains(st.Message, "the updater did not finish in time") {
			t.Fatalf("result = %+v", st)
		}
	})

	t.Run("chatty updater survives", func(t *testing.T) {
		ctl := newSelfCtl()
		ctl.run = func(ctx context.Context, onOutput func(int)) error {
			// Runs for longer than selfIdle in total, with each gap far
			// below it, so a slow machine cannot open an idle gap.
			for range 30 {
				onOutput(50)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(50 * time.Millisecond):
				}
			}
			ctl.version = "2.0.0"
			return nil
		}
		app, _, _, _ := selfFixture(t, ctl)
		app.updates.selfIdle = time.Second
		saveSelfAgent(t, app, "devin", "devin")
		waitUpdate(t, app, "devin", updateUnchecked)
		if _, err := app.StartUpdate(context.Background(), "devin"); err != nil {
			t.Fatalf("StartUpdate: %v", err)
		}
		st := waitUpdate(t, app, "devin", updateUpdated)
		if st.InstalledVersion != "2.0.0" {
			t.Fatalf("result = %+v", st)
		}
	})
}
