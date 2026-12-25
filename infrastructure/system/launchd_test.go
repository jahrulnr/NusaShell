package system

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeLaunchctl replaces the execCommand seam and records every call as
// ["launchctl", args...]. The handler answers by argument list; a nil
// error with a non-zero code is a normal launchctl failure.
func fakeLaunchctl(t *testing.T, handler func(args []string) (string, int, error)) *[][]string {
	t.Helper()
	calls := &[][]string{}
	prev := execCommand
	t.Cleanup(func() { execCommand = prev })
	execCommand = func(name string, args ...string) ([]byte, int, error) {
		*calls = append(*calls, append([]string{name}, args...))
		out, code, err := handler(args)
		return []byte(out), code, err
	}
	return calls
}

func equalLaunchctlCalls(a, b [][]string) bool {
	return slices.EqualFunc(a, b, func(x, y []string) bool { return slices.Equal(x, y) })
}

func launchdHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func launchdTestSpec() Spec {
	return Spec{
		Name:        "nusashell",
		Description: "NusaShell",
		Exec:        "/home/u/.local/bin/nusashell",
		Args:        []string{"serve"},
		WorkingDir:  "/home/u",
		Env:         map[string]string{"CONFIG_PATH": "/home/u/.config/nusashell/config.json"},
	}
}

func serviceTarget() string {
	return launchdDomain() + "/ai.nusashell.agent"
}

func plistArg(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", "ai.nusashell.agent.plist")
}

func TestLaunchdRegisterSequence(t *testing.T) {
	home := launchdHome(t)
	calls := fakeLaunchctl(t, func(args []string) (string, int, error) { return "", 0, nil })
	if err := (launchd{}).Register(launchdTestSpec()); err != nil {
		t.Fatalf("Register: %v", err)
	}
	want := [][]string{
		{"launchctl", "bootout", serviceTarget()},
		{"launchctl", "bootstrap", launchdDomain(), plistArg(home)},
	}
	if !equalLaunchctlCalls(*calls, want) {
		t.Fatalf("calls = %q, want %q", *calls, want)
	}
	if _, err := os.Stat(plistArg(home)); err != nil {
		t.Fatalf("plist not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "Library", "Logs", "NusaShell")); err != nil {
		t.Fatalf("log dir not created: %v", err)
	}
}

func TestLaunchdRegisterBootoutFailureIgnored(t *testing.T) {
	launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		if args[0] == "bootout" {
			return "Could not find service", 113, nil
		}
		return "", 0, nil
	})
	if err := (launchd{}).Register(launchdTestSpec()); err != nil {
		t.Fatalf("Register with failing bootout: %v", err)
	}
}

func TestLaunchdRegisterBootstrapFailure(t *testing.T) {
	launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		if args[0] == "bootstrap" {
			return "bootstrap: service is disabled", 1, nil
		}
		return "", 0, nil
	})
	err := (launchd{}).Register(launchdTestSpec())
	if err == nil || !strings.Contains(err.Error(), "service is disabled") {
		t.Fatalf("Register error = %v, want launchctl output", err)
	}
}

func TestLaunchdRegisterRejectsBeforeWriting(t *testing.T) {
	home := launchdHome(t)
	calls := fakeLaunchctl(t, func(args []string) (string, int, error) { return "", 0, nil })
	spec := launchdTestSpec()
	spec.Exec = "relative/nusashell"
	if err := (launchd{}).Register(spec); err == nil {
		t.Fatal("Register with relative Exec succeeded")
	}
	spec = launchdTestSpec()
	spec.Env = map[string]string{"BAD\nKEY": "x"}
	if err := (launchd{}).Register(spec); err == nil {
		t.Fatal("Register with control-char env key succeeded")
	}
	if len(*calls) != 0 {
		t.Fatalf("launchctl called %d times on rejected specs", len(*calls))
	}
	if _, err := os.Stat(filepath.Join(home, "Library")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected Register left files behind: %v", err)
	}
}

func TestLaunchdDeregister(t *testing.T) {
	home := launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) { return "", 0, nil })
	if err := (launchd{}).Register(launchdTestSpec()); err != nil {
		t.Fatalf("Register: %v", err)
	}
	note, err := (launchd{}).Deregister("nusashell")
	if err != nil || note != "" {
		t.Fatalf("Deregister = %q, %v", note, err)
	}
	if _, err := os.Stat(plistArg(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plist still present after Deregister: %v", err)
	}
	// Idempotent: nothing registered is success.
	if _, err := (launchd{}).Deregister("nusashell"); err != nil {
		t.Fatalf("second Deregister: %v", err)
	}
}

func TestLaunchdDeregisterIgnoresNotLoaded(t *testing.T) {
	launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return "Could not find service \"ai.nusashell.agent\" in domain for user gui: 501", 113, nil
	})
	note, err := (launchd{}).Deregister("nusashell")
	if err != nil || note != "" {
		t.Fatalf("Deregister not-loaded = %q, %v", note, err)
	}
}

func TestLaunchdDeregisterDegradedNote(t *testing.T) {
	home := launchdHome(t)
	// A plist on disk with launchctl unable to run.
	if err := os.MkdirAll(filepath.Dir(plistArg(home)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plistArg(home), []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return "", -1, errors.New("exec: launchctl not found")
	})
	note, err := (launchd{}).Deregister("nusashell")
	if err != nil {
		t.Fatalf("Deregister degraded: %v", err)
	}
	if note == "" || !strings.Contains(note, "removed") {
		t.Fatalf("note = %q, want degraded note", note)
	}
	if _, err := os.Stat(plistArg(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plist not removed in degraded Deregister: %v", err)
	}
}

func TestLaunchdStartNotLoaded(t *testing.T) {
	home := launchdHome(t)
	calls := fakeLaunchctl(t, func(args []string) (string, int, error) {
		if args[0] == "print" {
			return "Could not find service", 113, nil
		}
		return "", 0, nil
	})
	if err := (launchd{}).Start("nusashell"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	want := [][]string{
		{"launchctl", "print", serviceTarget()},
		{"launchctl", "bootstrap", launchdDomain(), plistArg(home)},
		{"launchctl", "kickstart", serviceTarget()},
	}
	if !equalLaunchctlCalls(*calls, want) {
		t.Fatalf("calls = %q, want %q", *calls, want)
	}
}

func TestLaunchdStartLoaded(t *testing.T) {
	launchdHome(t)
	calls := fakeLaunchctl(t, func(args []string) (string, int, error) { return "", 0, nil })
	if err := (launchd{}).Start("nusashell"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	want := [][]string{
		{"launchctl", "print", serviceTarget()},
		{"launchctl", "kickstart", serviceTarget()},
	}
	if !equalLaunchctlCalls(*calls, want) {
		t.Fatalf("calls = %q, want %q", *calls, want)
	}
}

func TestLaunchdRestartLoaded(t *testing.T) {
	launchdHome(t)
	calls := fakeLaunchctl(t, func(args []string) (string, int, error) { return "", 0, nil })
	if err := (launchd{}).Restart("nusashell"); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	want := [][]string{
		{"launchctl", "print", serviceTarget()},
		{"launchctl", "kickstart", "-k", serviceTarget()},
	}
	if !equalLaunchctlCalls(*calls, want) {
		t.Fatalf("calls = %q, want %q", *calls, want)
	}
}

func TestLaunchdRestartNotLoaded(t *testing.T) {
	launchdHome(t)
	calls := fakeLaunchctl(t, func(args []string) (string, int, error) {
		if args[0] == "print" {
			return "Could not find service", 113, nil
		}
		return "", 0, nil
	})
	if err := (launchd{}).Restart("nusashell"); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	got := *calls
	if len(got) != 3 || got[1][1] != "bootstrap" || got[2][1] != "kickstart" {
		t.Fatalf("Restart not-loaded calls = %q, want print/bootstrap/kickstart", got)
	}
	if slices.Contains(got[2], "-k") {
		t.Fatalf("Restart not-loaded used kickstart -k: %q", got[2])
	}
}

func TestLaunchdStop(t *testing.T) {
	launchdHome(t)
	calls := fakeLaunchctl(t, func(args []string) (string, int, error) { return "", 0, nil })
	if err := (launchd{}).Stop("nusashell"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	want := [][]string{{"launchctl", "bootout", serviceTarget()}}
	if !equalLaunchctlCalls(*calls, want) {
		t.Fatalf("calls = %q, want %q", *calls, want)
	}
}

func TestLaunchdStopNotLoadedIsSuccess(t *testing.T) {
	launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return "Could not find service", 113, nil
	})
	if err := (launchd{}).Stop("nusashell"); err != nil {
		t.Fatalf("Stop not-loaded: %v", err)
	}
}

func TestLaunchdStatusRunning(t *testing.T) {
	launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return launchctlPrintRunning, 0, nil
	})
	report, state, err := (launchd{}).Status("nusashell")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if state != StateRunning || report != "launchd: running (pid 4242)" {
		t.Fatalf("Status = %q, %v", report, state)
	}
	if pid := (launchd{}).MainPID("nusashell"); pid != 4242 {
		t.Fatalf("MainPID = %d, want 4242", pid)
	}
	if !(launchd{}).Active("nusashell") {
		t.Fatal("Active = false for a running service")
	}
}

func TestLaunchdStatusFailedAndStopped(t *testing.T) {
	launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return launchctlPrintFailed, 0, nil
	})
	report, state, err := (launchd{}).Status("nusashell")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if state != StateFailed || report != "launchd: stopped (last exit status 1)" {
		t.Fatalf("Status failed = %q, %v", report, state)
	}
	if pid := (launchd{}).MainPID("nusashell"); pid != 0 {
		t.Fatalf("MainPID = %d for a stopped service", pid)
	}
}

func TestLaunchdStatusCleanExitIsStopped(t *testing.T) {
	launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return launchctlPrintStopped, 0, nil
	})
	_, state, err := (launchd{}).Status("nusashell")
	if err != nil || state != StateStopped {
		t.Fatalf("Status = %v, %v; want StateStopped", state, err)
	}
}

func TestLaunchdStatusNotLoaded(t *testing.T) {
	launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return "Bad request.\nCould not find service \"ai.nusashell.agent\" in domain for user gui: 501", 113, nil
	})
	report, state, err := (launchd{}).Status("nusashell")
	if err != nil {
		t.Fatalf("Status not-loaded: %v", err)
	}
	if state != StateStopped || report != "launchd: not loaded" {
		t.Fatalf("Status = %q, %v", report, state)
	}
}

func TestLaunchdAvailable(t *testing.T) {
	launchdHome(t)
	domain := launchdDomain()

	fakeLaunchctl(t, func(args []string) (string, int, error) { return "", 0, nil })
	if err := (launchd{}).Available(); err != nil {
		t.Fatalf("Available: %v", err)
	}

	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return "Could not find domain", 1, nil
	})
	err := (launchd{}).Available()
	want := "launchd: no GUI session for your user (" + domain + ") — log in on the Mac's desktop; a plain SSH session has no LaunchAgent domain"
	if err == nil || err.Error() != want {
		t.Fatalf("Available = %v, want %q", err, want)
	}

	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return "", -1, errors.New("fork/exec launchctl: not found")
	})
	err = (launchd{}).Available()
	if err == nil || !strings.Contains(err.Error(), "launchctl could not run") {
		t.Fatalf("Available = %v, want could-not-run", err)
	}
}

func TestLaunchdActiveElsewhere(t *testing.T) {
	launchdHome(t)
	fakeLaunchctl(t, func(args []string) (string, int, error) {
		return launchctlPrintRunning, 0, nil
	})
	t.Setenv(serviceMarkerEnv, "")
	if !(launchd{}).ActiveElsewhere("nusashell") {
		t.Fatal("ActiveElsewhere = false without the managed marker")
	}
	t.Setenv(serviceMarkerEnv, "1")
	if (launchd{}).ActiveElsewhere("nusashell") {
		t.Fatal("ActiveElsewhere = true for a managed process")
	}
}

func TestLaunchdPersistAcrossLogout(t *testing.T) {
	if err := (launchd{}).PersistAcrossLogout(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("PersistAcrossLogout = %v, want ErrUnsupported", err)
	}
}

func TestLaunchdName(t *testing.T) {
	if (launchd{}).Name() != "launchd" {
		t.Fatalf("Name = %q", (launchd{}).Name())
	}
}
