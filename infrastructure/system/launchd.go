package system

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// launchd is the Service over `launchctl` — per-user LaunchAgents under
// ~/Library/LaunchAgents, addressed through the gui/<uid> domain. It is
// the macOS analog of `systemctl --user`: registration is a plist file
// plus a bootstrap, and the control verbs are launchctl subcommands.
type launchd struct{}

func (launchd) Name() string { return "launchd" }

// serviceMarkerEnv is the env name a managed serve process carries —
// admin.EnvManaged's value, repeated here because system cannot import
// admin (admin imports system). The service spec already puts it in
// Spec.Env, so it lands in the plist's EnvironmentVariables through the
// ordinary render; a process launched outside the manager lacks it,
// which is how ActiveElsewhere tells "the service is up" from "the
// service is up and this process is not it".
const serviceMarkerEnv = "NUSASHELL_MANAGED"

func launchctl(args ...string) ([]byte, int, error) {
	return execCommand("launchctl", args...)
}

// launchdRun is a mutating launchctl call wrapped into an error that
// carries the command and its trimmed output. A -1 exit means launchctl
// itself could not run.
func launchdRun(args ...string) error {
	out, code, err := launchctl(args...)
	if err != nil {
		return fmt.Errorf("launchd: launchctl could not run: %w", err)
	}
	if code != 0 {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = fmt.Sprintf("exit %d", code)
		}
		return fmt.Errorf("launchctl %s: %s", strings.Join(args, " "), msg)
	}
	return nil
}

// Available probes the GUI domain — the runtime readiness check behind
// the mutating verbs. A plain SSH session has no gui/<uid> domain, so
// the error names the fix rather than repeating launchctl's wording.
func (launchd) Available() error {
	_, code, err := launchctl("print", launchdDomain())
	if err != nil {
		return fmt.Errorf("launchd: launchctl could not run: %w", err)
	}
	if code == 0 {
		return nil
	}
	return fmt.Errorf("launchd: no GUI session for your user (%s) — log in on the Mac's desktop; a plain SSH session has no LaunchAgent domain", launchdDomain())
}

// Register writes or rewrites the plist, then bootstraps the agent into
// the gui domain — install and update are the same call. The bootout
// ahead of bootstrap clears a previous registration; "not loaded" is
// the common case on first install, so every bootout failure is
// ignored. RunAtLoad in the plist starts the service immediately.
func (launchd) Register(spec Spec) error {
	label, err := launchdLabel(spec.Name)
	if err != nil {
		return err
	}
	plistPath, err := launchdPlistPath(spec.Name)
	if err != nil {
		return err
	}
	logPath, err := launchdLogPath(spec.Name)
	if err != nil {
		return err
	}
	// Render before touching the filesystem — a rejected spec must not
	// leave half-created state behind.
	text, err := renderLaunchdPlist(spec, logPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	if err := writeLaunchdAtomic(plistPath, []byte(text), 0o644); err != nil {
		return err
	}
	service := launchdDomain() + "/" + label
	_, _, _ = launchctl("bootout", service)
	return launchdRun("bootstrap", launchdDomain(), plistPath)
}

// Deregister unloads the agent and removes its plist. A missing
// registration is success; the log file stays — it is the owner's
// record of the service's last runs. When launchctl itself cannot run,
// the file is still removed and the degradation comes back as a note.
func (launchd) Deregister(name string) (string, error) {
	label, err := launchdLabel(name)
	if err != nil {
		return "", err
	}
	plistPath, err := launchdPlistPath(name)
	if err != nil {
		return "", err
	}
	service := launchdDomain() + "/" + label
	note := ""
	var bootErr error
	out, code, runErr := launchctl("bootout", service)
	switch {
	case runErr != nil:
		note = fmt.Sprintf("launchd could not be told to unload %s (%v); the registration file was removed anyway", service, runErr)
	case code != 0 && !launchdNotLoaded(code, out):
		bootErr = launchdRunError("bootout", service, out, code)
	}
	if err := os.Remove(plistPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if bootErr != nil {
		return "", bootErr
	}
	return note, nil
}

// launchdRunError renders a failed launchctl call without re-running it —
// Deregister already holds the output.
func launchdRunError(verb, service string, out []byte, code int) error {
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		msg = fmt.Sprintf("exit %d", code)
	}
	return fmt.Errorf("launchctl %s %s: %s", verb, service, msg)
}

// Start makes sure the agent is loaded, then kickstarts it. Stop is a
// bootout — which also unloads — with "not loaded" counting as success.
// Restart kickstarts with -k so a running instance is replaced; when the
// agent is not loaded it degrades to the Start sequence. None of them
// wait for the new process: a caller running inside the service is
// stopped by its own restart and must be able to return first.
func (l launchd) Start(name string) error {
	return l.start(name, false)
}

func (l launchd) Stop(name string) error {
	label, err := launchdLabel(name)
	if err != nil {
		return err
	}
	service := launchdDomain() + "/" + label
	out, code, err := launchctl("bootout", service)
	if err != nil {
		return fmt.Errorf("launchd: launchctl could not run: %w", err)
	}
	if code != 0 && !launchdNotLoaded(code, out) {
		return launchdRunError("bootout", service, out, code)
	}
	return nil
}

func (l launchd) Restart(name string) error {
	return l.start(name, true)
}

func (l launchd) start(name string, restart bool) error {
	label, err := launchdLabel(name)
	if err != nil {
		return err
	}
	plistPath, err := launchdPlistPath(name)
	if err != nil {
		return err
	}
	service := launchdDomain() + "/" + label
	_, code, runErr := launchctl("print", service)
	if runErr != nil {
		return fmt.Errorf("launchd: launchctl could not run: %w", runErr)
	}
	if code != 0 {
		// Not loaded — bootstrap the plist first; RunAtLoad brings it
		// up, and a plain kickstart is the Start behavior Restart
		// degrades to here.
		if err := launchdRun("bootstrap", launchdDomain(), plistPath); err != nil {
			return err
		}
		restart = false
	}
	args := []string{"kickstart"}
	if restart {
		args = append(args, "-k")
	}
	args = append(args, service)
	return launchdRun(args...)
}

// Status renders a short report and maps launchd's state onto the
// portable State. "running" is the only live answer; a loaded service
// whose last exit was non-zero reports the failure, anything else is
// stopped. A missing label is StateStopped with a "not loaded" report —
// never an error, matching the other managers' idempotent reads.
func (launchd) Status(name string) (string, State, error) {
	label, err := launchdLabel(name)
	if err != nil {
		return "", StateUnknown, err
	}
	service := launchdDomain() + "/" + label
	out, code, runErr := launchctl("print", service)
	if runErr != nil {
		return "", StateUnknown, fmt.Errorf("launchd: launchctl could not run: %w", runErr)
	}
	if code != 0 {
		if launchdNotLoaded(code, out) {
			return "launchd: not loaded", StateStopped, nil
		}
		return strings.TrimSpace(string(out)), StateUnknown, nil
	}
	info := parseLaunchdPrint(string(out))
	switch {
	case info.state == "running":
		if info.hasPID {
			return fmt.Sprintf("launchd: running (pid %d)", info.pid), StateRunning, nil
		}
		return "launchd: running", StateRunning, nil
	case info.hasLastExit && info.lastExit != 0:
		return fmt.Sprintf("launchd: stopped (last exit status %d)", info.lastExit), StateFailed, nil
	default:
		if info.hasLastExit {
			return fmt.Sprintf("launchd: stopped (last exit status %d)", info.lastExit), StateStopped, nil
		}
		return "launchd: stopped", StateStopped, nil
	}
}

func (launchd) Active(name string) bool {
	if !validName(name) {
		return false
	}
	_, state, err := (launchd{}).Status(name)
	return err == nil && state == StateRunning
}

// ActiveElsewhere distinguishes "the agent is up" from "the agent is up
// and this process is not it" through the managed marker: a process the
// service manager launched carries NUSASHELL_MANAGED in its environment,
// and so does everything the service spawns — the same degraded answer
// systemd's invocation id gives for the service's own children.
func (launchd) ActiveElsewhere(name string) bool {
	if !validName(name) || !(launchd{}).Active(name) {
		return false
	}
	return os.Getenv(serviceMarkerEnv) == ""
}

// MainPID is the pid launchctl reports for a running agent — 0 when the
// service is not running or launchd cannot say.
func (launchd) MainPID(name string) int {
	if !validName(name) {
		return 0
	}
	label, err := launchdLabel(name)
	if err != nil {
		return 0
	}
	out, code, runErr := launchctl("print", launchdDomain()+"/"+label)
	if runErr != nil || code != 0 {
		return 0
	}
	info := parseLaunchdPrint(string(out))
	if info.state == "running" && info.hasPID {
		return info.pid
	}
	return 0
}

// PersistAcrossLogout: a LaunchAgent lives and dies with the user's GUI
// login session — launchd has no linger equivalent for it.
func (launchd) PersistAcrossLogout() error {
	return fmt.Errorf("%w: launchd", ErrUnsupported)
}

// StartsAt: a LaunchAgent loads when the user's GUI session logs in.
func (launchd) StartsAt() string { return "login" }

// RestartsOnExit: the plist's KeepAlive asks for a relaunch only on an
// unsuccessful exit (SuccessfulExit false), so a clean exit stays stopped.
func (launchd) RestartsOnExit(string) bool { return false }

// WorkloadBlock: launchd has no cgroup delegation to diagnose.
func (launchd) WorkloadBlock() *dservice.WorkloadBlock { return nil }

// writeLaunchdAtomic writes path through a same-directory temp file and
// rename — a plist bootstrap reads must never be a partial file.
func writeLaunchdAtomic(path string, raw []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".launchd-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
