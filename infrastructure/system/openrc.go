//go:build linux

package system

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// openrc is the Service over rc-service and rc-update — one system service
// per machine: /etc/init.d/<name> runs NusaShell as the user who installed
// it, supervise-daemon restarts it after any exit, and OpenRC starts it at
// boot. Root owns the init script, so install, start, stop and uninstall
// plan their steps through Elevated and refuse with the commands when this
// host cannot run them; a restart needs no root — the daemon starts the
// process again on its own. Before the server starts, the script hands the
// service's cgroup to the user so commands can be limited (#503).
type openrc struct{}

func (openrc) Name() string { return "OpenRC service" }

// openrcManager is the manager's name in the root refusals a person reads.
const openrcManager = "OpenRC"

// openrcServiceCgroup is the cgroup OpenRC gives the NusaShell service —
// the only cgroup NusaShell may use as its workload base on a machine
// OpenRC booted. OpenRC owns every other one: openrc.sshd holds sshd and
// every login shell it starts, openrc.<other> another service, and the root
// and /openrc are OpenRC's own.
const openrcServiceCgroup = "openrc.nusashell"

// openrcRoot is the filesystem root the OpenRC adapter reads and writes
// under — /etc/init.d, /etc/runlevels, /run/openrc and /sys/fs/cgroup.
// Tests point it at a scratch tree; the host leaves it "/".
var openrcRoot = "/"

// openrcHost joins an absolute host path under openrcRoot.
func openrcHost(path string) string {
	if openrcRoot == "/" {
		return path
	}
	return filepath.Join(openrcRoot, path)
}

// openrcBooted reports a machine OpenRC booted: its run directory holds the
// softlevel file an OpenRC boot writes.
func openrcBooted() bool {
	_, err := os.Stat(openrcHost("/run/openrc/softlevel"))
	return err == nil
}

// openrcTool resolves one OpenRC tool: on PATH, else the sbin dirs a plain
// user PATH usually leaves out.
func openrcTool(name string) string {
	if path, err := lookPath(name); err == nil {
		return path
	}
	for _, dir := range []string{"/sbin", "/usr/sbin"} {
		path := openrcHost(filepath.Join(dir, name))
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return name
}

// hostTool resolves a system tool (install, rm): on PATH, else its usual
// absolute path.
func hostTool(name, fallback string) string {
	if path, err := lookPath(name); err == nil {
		return path
	}
	return fallback
}

func openrcScriptPath(name string) string {
	return openrcHost(filepath.Join("/etc/init.d", name))
}

func openrcRunlevelPath(name string) string {
	return openrcHost(filepath.Join("/etc/runlevels/default", name))
}

// openrcChildPIDPath is where supervise-daemon saves the service process's
// pid: OpenRC's saved service values, options/<name>/child_pid under the
// svcdir. The daemon clears it when the child exits.
func openrcChildPIDPath(name string) string {
	return openrcHost(filepath.Join("/run/openrc/options", name, "child_pid"))
}

// openrcEnabled reports whether the service is in OpenRC's default runlevel:
// rc-update add makes /etc/runlevels/default/<name> a symlink to the script.
func openrcEnabled(name string) bool {
	_, err := os.Lstat(openrcRunlevelPath(name))
	return err == nil
}

// openrcStagedPath is where the rendered init script waits for the install
// command to copy it to /etc/init.d — the user's own config dir, writable
// without root.
func openrcStagedPath(name string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "nusashell", name+".openrc"), nil
}

// openrcLogPath is the file the service's stdout and stderr both append to:
// Alpine has no journal, so the service logs to a file the user can read.
func openrcLogPath(name string) (string, error) {
	if !validName(name) {
		return "", errBadName(name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "nusashell", name+".log"), nil
}

// openrcIdentity is the user the service runs as and the home and shell the
// init script exports — an OpenRC init script starts with almost no
// environment of its own.
type openrcIdentity struct {
	User  string
	Home  string
	Shell string
}

// currentOpenrcIdentity reads this process's user: the name the script's
// command_user takes, the home it exports, and the login shell /etc/passwd
// names (else /bin/sh).
func currentOpenrcIdentity() (openrcIdentity, error) {
	u, err := user.Current()
	if err != nil {
		return openrcIdentity{}, err
	}
	id := openrcIdentity{User: u.Username, Home: u.HomeDir, Shell: "/bin/sh"}
	if shell := passwdShell(u.Username); shell != "" {
		id.Shell = shell
	}
	return id, nil
}

// passwdShell answers the login shell /etc/passwd names for user, "" when
// the file or the account is missing.
func passwdShell(name string) string {
	raw, err := os.ReadFile(openrcHost("/etc/passwd"))
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) >= 7 && fields[0] == name && fields[6] != "" {
			return fields[6]
		}
	}
	return ""
}

// openrcIdentityOf answers the identity a Register renders; tests replace it
// so the script carries a fixed name.
var openrcIdentityOf = currentOpenrcIdentity

// openrcElevated answers this host's elevation rule for the OpenRC steps; a
// test replaces it so no sudo probe runs.
var openrcElevated = func() Elevated {
	return HostElevated(lookPath, func(sudo string, steps [][]string) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return SudoAllows(ctx, sudo, steps)
	})
}

// Available probes what OpenRC booted: rc-service cannot drive a service on
// a machine OpenRC did not start.
func (openrc) Available() error {
	if !openrcBooted() {
		return errors.New("OpenRC did not start this machine")
	}
	return nil
}

// openrcRCService is the rc-service command for one action.
func openrcRCService(action, name string) Command {
	return Command{Name: "rc-service", Args: []string{name, action}, Argv: []string{openrcTool("rc-service"), name, action}}
}

// openrcRCUpdate is the rc-update command adding or removing the default
// runlevel link.
func openrcRCUpdate(action, name string) Command {
	return Command{Name: "rc-update", Args: []string{action, name, "default"}, Argv: []string{openrcTool("rc-update"), action, name, "default"}}
}

// openrcInstallCommand copies the staged script into /etc/init.d. The
// displayed args shell-quote the paths — a home with a space in it must
// still read as one copyable command — while the argv carries them raw.
func openrcInstallCommand(staged, scriptPath string) Command {
	raw := []string{"-m", "755", staged, scriptPath}
	shown := []string{"-m", "755", openrcShellWord(staged), openrcShellWord(scriptPath)}
	return Command{Name: "install", Args: shown, Argv: append([]string{hostTool("install", "/usr/bin/install")}, raw...)}
}

// openrcRemoveCommand removes the installed init script; its displayed
// path is shell-quoted the same way.
func openrcRemoveCommand(scriptPath string) Command {
	return Command{Name: "rm", Args: []string{openrcShellWord(scriptPath)}, Argv: []string{hostTool("rm", "/bin/rm"), scriptPath}}
}

// runCommands runs the resolved administrator steps in order and stops at
// the first failure, naming the command and its output.
func runCommands(steps [][]string) error {
	for _, step := range steps {
		out, code, err := execCommand(step[0], step[1:]...)
		if err != nil {
			return fmt.Errorf("%s: %w", strings.Join(step, " "), err)
		}
		if code != 0 {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = fmt.Sprintf("exit %d", code)
			}
			return fmt.Errorf("%s: %s", strings.Join(step, " "), msg)
		}
	}
	return nil
}

// finishUnchanged is Register's branch for an installed script that
// already matches the rendered one: autostart and the running process are
// the only things left. A running, enabled service is restarted without
// root — the daemon starts the process again after its shutdown. Anything
// else runs the missing steps through Elevated, or names them.
func (s openrc) finishUnchanged(name string, enabled, running bool) error {
	if enabled && running {
		return s.Restart(name)
	}
	cmds := make([]Command, 0, 2)
	if !enabled {
		cmds = append(cmds, openrcRCUpdate("add", name))
	}
	if !running {
		cmds = append(cmds, openrcRCService("start", name))
	}
	run, commands := openrcElevated().PlanCommands(cmds)
	if run == nil {
		return &NeedsRootError{Manager: openrcManager, What: "install", Commands: commands}
	}
	return runCommands(run)
}

// Register installs or updates the service. The rendered script is staged
// under the user's config dir; an unchanged script only needs what is
// missing, a new or changed one is written into /etc/init.d, enabled at
// boot and restarted as one root plan. Without root the running service is
// still restarted onto the new binary (OpenRC starts the process again) and
// the refusal carries the commands that finish the definition.
func (s openrc) Register(spec Spec) error {
	if !validName(spec.Name) {
		return errBadName(spec.Name)
	}
	if spec.Exec == "" {
		return fmt.Errorf("openrc: Spec.Exec is required")
	}
	if err := s.Available(); err != nil {
		return err
	}
	id, err := openrcIdentityOf()
	if err != nil {
		return err
	}
	logPath, err := openrcLogPath(spec.Name)
	if err != nil {
		return err
	}
	text, err := renderOpenrcScript(spec, openrcScript{User: id.User, Home: id.Home, Shell: id.Shell, Log: logPath})
	if err != nil {
		return err
	}
	scriptPath := openrcScriptPath(spec.Name)
	existing, readErr := os.ReadFile(scriptPath)
	ours := readErr == nil
	if ours {
		if !openrcScriptIsOurs(string(existing)) {
			return fmt.Errorf("%s exists and NusaShell did not write it", scriptPath)
		}
		if owner := openrcScriptUser(string(existing)); owner != "" && owner != id.User {
			return fmt.Errorf("the NusaShell service on this machine belongs to %s; OpenRC runs one per machine", owner)
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}
	// The log directory is the user's: created before the service ever
	// writes to it.
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	enabled := openrcEnabled(spec.Name)
	// "running" is OpenRC's record, not a live pid: during respawn_delay
	// the daemon has no child yet and the service is still started.
	_, state, statusErr := s.Status(spec.Name)
	running := statusErr == nil && state == StateRunning
	if ours && strings.TrimRight(string(existing), "\n") == strings.TrimRight(text, "\n") {
		return s.finishUnchanged(spec.Name, enabled, running)
	}
	staged, err := openrcStagedPath(spec.Name)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(staged, []byte(text), 0o644); err != nil {
		return err
	}
	cmds := []Command{
		openrcInstallCommand(staged, scriptPath),
		openrcRCUpdate("add", spec.Name),
		openrcRCService("restart", spec.Name),
	}
	run, commands := openrcElevated().PlanCommands(cmds)
	if run == nil {
		// The definition is root's. A running service still moves onto the
		// new binary: the daemon starts the process again after its
		// shutdown, so only the service file waits for root.
		restarted := false
		if running {
			if err := s.Restart(spec.Name); err != nil {
				return err
			}
			restarted = true
		}
		return &NeedsRootError{Manager: openrcManager, What: "install", Commands: commands, Restarted: restarted}
	}
	return runCommands(run)
}

// Deregister stops the service, removes its runlevel link and its init
// script — one root plan; without root nothing is changed and the refusal
// names the commands. A machine with no script has nothing to remove: its
// staged copy goes and the call succeeds.
func (s openrc) Deregister(name string) (string, error) {
	if !validName(name) {
		return "", errBadName(name)
	}
	staged, err := openrcStagedPath(name)
	if err != nil {
		return "", err
	}
	scriptPath := openrcScriptPath(name)
	existing, readErr := os.ReadFile(scriptPath)
	if errors.Is(readErr, os.ErrNotExist) {
		if err := os.Remove(staged); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return "", nil
	}
	if readErr != nil {
		return "", readErr
	}
	if !openrcScriptIsOurs(string(existing)) {
		return "", fmt.Errorf("%s exists and NusaShell did not write it", scriptPath)
	}
	if owner := openrcScriptUser(string(existing)); owner != "" {
		id, err := openrcIdentityOf()
		if err != nil {
			return "", err
		}
		if owner != id.User {
			return "", fmt.Errorf("the NusaShell service on this machine belongs to %s; OpenRC runs one per machine", owner)
		}
	}
	cmds := []Command{
		openrcRCService("stop", name),
		openrcRCUpdate("del", name),
		openrcRemoveCommand(scriptPath),
	}
	run, commands := openrcElevated().PlanCommands(cmds)
	if run == nil {
		return "", &NeedsRootError{Manager: openrcManager, What: "remove", Commands: commands}
	}
	if err := runCommands(run); err != nil {
		return "", err
	}
	if err := os.Remove(staged); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return "", nil
}

// Start starts the service through rc-service, which needs root. An active
// service is already up; one OpenRC records as crashed is restarted so the
// stale crash state does not keep it down.
func (s openrc) Start(name string) error {
	if !validName(name) {
		return errBadName(name)
	}
	_, state, err := s.Status(name)
	if err != nil {
		return err
	}
	if state == StateRunning && s.MainPID(name) != 0 {
		return nil
	}
	action := "start"
	if state == StateFailed {
		action = "restart"
	}
	run, commands := openrcElevated().PlanCommands([]Command{openrcRCService(action, name)})
	if run == nil {
		return &NeedsRootError{Manager: openrcManager, What: "start", Commands: commands}
	}
	return runCommands(run)
}

// Stop stops the service through rc-service, which needs root. Only a
// service OpenRC records as stopped needs nothing: a crashed one — or one
// the daemon is between respawns on — gets a real stop.
func (s openrc) Stop(name string) error {
	if !validName(name) {
		return errBadName(name)
	}
	_, state, err := s.Status(name)
	if err != nil {
		return err
	}
	if state == StateStopped {
		return nil
	}
	run, commands := openrcElevated().PlanCommands([]Command{openrcRCService("stop", name)})
	if run == nil {
		return &NeedsRootError{Manager: openrcManager, What: "stop", Commands: commands}
	}
	return runCommands(run)
}

// Restart ends the service's process with SIGTERM — the graceful drain —
// and the daemon starts the installed binary again. No root: the process
// runs as the user. A service OpenRC records as running with no live pid
// is inside respawn_delay: the daemon is about to start the installed
// binary by itself, so there is nothing left to do. Any other service
// without a process is not running.
func (s openrc) Restart(name string) error {
	if !validName(name) {
		return errBadName(name)
	}
	_, state, err := s.Status(name)
	if err != nil {
		return err
	}
	pid := s.MainPID(name)
	if pid == 0 {
		if state == StateRunning {
			return nil
		}
		return errors.New("the service is not running")
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return fmt.Errorf("signal the service (pid %d): %w", pid, err)
	}
	return nil
}

// Status runs rc-service status and reads its exit code: 0 started, 32 or
// 64 a failed service — crashed — and anything else stopped. err is non-nil
// only when rc-service itself could not run.
func (s openrc) Status(name string) (string, State, error) {
	if !validName(name) {
		return "", StateUnknown, errBadName(name)
	}
	out, code, err := execCommand(openrcTool("rc-service"), name, "status")
	report := strings.TrimRight(string(out), "\n")
	if err != nil {
		return report, StateUnknown, err
	}
	switch code {
	case 0:
		return report, StateRunning, nil
	case 32, 64:
		return report, StateFailed, nil
	default:
		return report, StateStopped, nil
	}
}

// Active is Status running with a live process behind it: a running record
// whose child_pid is gone is a service on its way down, not one to restart.
func (s openrc) Active(name string) bool {
	_, state, err := s.Status(name)
	return err == nil && state == StateRunning && s.MainPID(name) != 0
}

// ActiveElsewhere answers "the service is up and this process is not it":
// the saved child_pid is the service process OpenRC started.
func (s openrc) ActiveElsewhere(name string) bool {
	if !validName(name) || !s.Active(name) {
		return false
	}
	return s.MainPID(name) != os.Getpid()
}

// MainPID reads child_pid from OpenRC's saved service values — the
// supervise-daemon child, which execs the server — and answers it only when
// that pid is alive; 0 otherwise.
func (s openrc) MainPID(name string) int {
	if !validName(name) {
		return 0
	}
	raw, err := os.ReadFile(openrcChildPIDPath(name))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0
	}
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return 0
	}
	return pid
}

// PersistAcrossLogout: an OpenRC system service starts at boot whatever the
// login sessions do — there is nothing extra to keep.
func (openrc) PersistAcrossLogout() error { return nil }

// StartsAt: OpenRC starts the service when the machine boots.
func (openrc) StartsAt() string { return "boot" }

// RestartsOnExit: supervise-daemon starts the service again after every
// exit, a clean one included, so ending its process is not a stop. While
// the daemon holds the service OpenRC records it as started — even in the
// gap between respawns, when child_pid is already empty — so the status is
// the answer, not the pid.
func (s openrc) RestartsOnExit(name string) bool {
	if !validName(name) {
		return false
	}
	_, state, err := s.Status(name)
	return err == nil && state == StateRunning
}

// WorkloadBlock answers the machine's cgroup v2 state: with cpu and memory
// at the cgroup root the installed service can hand its cgroup to the user
// and limit commands; without them the install says what to switch.
func (openrc) WorkloadBlock() *dservice.WorkloadBlock {
	raw, err := os.ReadFile(openrcHost("/sys/fs/cgroup/cgroup.controllers"))
	controllers := strings.Fields(string(raw))
	if err == nil && slices.Contains(controllers, "cpu") && slices.Contains(controllers, "memory") {
		return nil
	}
	block := hostWorkloadFacts().blockFor(dservice.WorkloadBlockNoUserManager)
	block.Note = openrcUnifiedNote
	return block
}
