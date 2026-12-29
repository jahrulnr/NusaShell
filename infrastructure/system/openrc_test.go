//go:build linux

package system

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// itoa is strconv.Itoa, short enough for the pid fixtures below.
func itoa(n int) string { return strconv.Itoa(n) }

// stageOpenrc boots a scratch machine: the root seam points at rootDir
// (which holds the OpenRC run directory and the cgroup tree when booted),
// and PATH presence answers systemctl through the lookPath seam.
func stageOpenrc(t *testing.T, rootDir string, booted bool, systemctl bool) {
	t.Helper()
	prevRoot, prevLook := openrcRoot, lookPath
	t.Cleanup(func() { openrcRoot, lookPath = prevRoot, prevLook })
	openrcRoot = rootDir
	if booted {
		mustWriteFile(t, filepath.Join(rootDir, "run/openrc/softlevel"), "default\n")
	}
	lookPath = func(name string) (string, error) {
		if name == "systemctl" && systemctl {
			return "/usr/bin/systemctl", nil
		}
		return "", errors.New("not found")
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// openrcFixture is a scratch OpenRC-booted machine with an init.d and
// runlevels tree, a temp HOME, and the identity and elevation seams fixed:
// nsuser runs the service and root decides whether the steps run.
func openrcFixture(t *testing.T, root bool) (Spec, string, string) {
	t.Helper()
	rootDir := t.TempDir()
	for _, dir := range []string{"etc/init.d", "etc/runlevels/default", "run/openrc/options/nusashell", "sys/fs/cgroup", "sbin"} {
		if err := os.MkdirAll(filepath.Join(rootDir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWriteFile(t, filepath.Join(rootDir, "run/openrc/softlevel"), "default\n")
	mustWriteFile(t, filepath.Join(rootDir, "sbin/rc-service"), "#!/bin/sh\n")
	mustWriteFile(t, filepath.Join(rootDir, "sbin/rc-update"), "#!/bin/sh\n")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	prevRoot, prevLook, prevID, prevElev := openrcRoot, lookPath, openrcIdentityOf, openrcElevated
	t.Cleanup(func() {
		openrcRoot, lookPath, openrcIdentityOf, openrcElevated = prevRoot, prevLook, prevID, prevElev
	})
	openrcRoot = rootDir
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	openrcIdentityOf = func() (openrcIdentity, error) {
		return openrcIdentity{User: "nsuser", Home: "/home/nsuser", Shell: "/bin/sh"}, nil
	}
	openrcElevated = func() Elevated {
		return Elevated{Root: root, AllowSudo: func([][]string) bool { return false }}
	}
	spec := Spec{
		Name:        "nusashell",
		Description: "NusaShell",
		Exec:        "/home/nsuser/.local/bin/nusashell",
		Args:        []string{"serve"},
		WorkingDir:  filepath.Join(home, "data"),
		Env:         map[string]string{"CONFIG_PATH": filepath.Join(home, ".config", "nusashell", "config.json")},
	}
	return spec, rootDir, home
}

// renderedScript is fixtureSpec's script as Register renders it.
func renderedScript(t *testing.T, spec Spec, home string) string {
	t.Helper()
	text, err := renderOpenrcScript(spec, openrcScript{
		User:  "nsuser",
		Home:  "/home/nsuser",
		Shell: "/bin/sh",
		Log:   filepath.Join(home, ".local/state/nusashell/nusashell.log"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// liveChild starts a sleep this test owns and answers its pid — a pid that
// is alive for MainPID and takes the SIGTERM a Restart sends.
func liveChild(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a child process: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})
	return cmd.Process.Pid
}

// scriptedOpenrc answers the OpenRC tools by action: statusCode is the
// exit rc-service status answers, everything else succeeds.
func scriptedOpenrc(t *testing.T, statusCode int) *[]string {
	t.Helper()
	return withExec(t, func(name string, args []string) ([]byte, int, error) {
		if len(args) >= 2 && args[len(args)-1] == "status" {
			return []byte(" * status: stopped\n"), statusCode, nil
		}
		return nil, 0, nil
	})
}

// openrc-operated calls are the ones that change anything; status reads and
// the lookPath probe are not.
func mutations(calls []string) []string {
	var out []string
	for _, c := range calls {
		if strings.HasSuffix(c, " status") {
			continue
		}
		out = append(out, c)
	}
	return out
}

func TestOpenrcSelection(t *testing.T) {
	t.Run("systemctl present but OpenRC booted picks openrc", func(t *testing.T) {
		rootDir := t.TempDir()
		stageOpenrc(t, rootDir, true, true)
		if _, ok := New().(openrc); !ok {
			t.Fatalf("New() = %T, want openrc on an OpenRC-booted machine", New())
		}
	})
	t.Run("systemctl present and OpenRC did not boot picks systemd", func(t *testing.T) {
		stageOpenrc(t, t.TempDir(), false, true)
		if _, ok := New().(systemd); !ok {
			t.Fatalf("New() = %T, want systemd", New())
		}
	})
	t.Run("OpenRC booted without systemctl picks openrc", func(t *testing.T) {
		stageOpenrc(t, t.TempDir(), true, false)
		if _, ok := New().(openrc); !ok {
			t.Fatalf("New() = %T, want openrc", New())
		}
	})
	t.Run("neither present is unavailable", func(t *testing.T) {
		stageOpenrc(t, t.TempDir(), false, false)
		if _, ok := New().(unavailable); !ok {
			t.Fatalf("New() = %T, want unavailable", New())
		}
	})
	t.Run("override names openrc", func(t *testing.T) {
		stageOpenrc(t, t.TempDir(), true, true)
		t.Setenv(BackendEnv, "openrc")
		if _, ok := New().(openrc); !ok {
			t.Fatalf("New() = %T, want the named openrc backend", New())
		}
	})
	t.Run("override systemd on an OpenRC-booted machine is unavailable", func(t *testing.T) {
		stageOpenrc(t, t.TempDir(), true, true)
		t.Setenv(BackendEnv, "systemd")
		svc := New()
		if _, ok := svc.(unavailable); !ok {
			t.Fatalf("New() = %T, want unavailable: systemd did not boot this machine", svc)
		}
		if err := svc.Available(); err == nil || !strings.Contains(err.Error(), BackendEnv) {
			t.Fatalf("Available() = %v, want the override named", err)
		}
	})
}

func TestOpenrcScriptGolden(t *testing.T) {
	spec := Spec{
		Name:        "nusashell",
		Description: "NusaShell",
		Exec:        "/home/nsuser/.local/bin/nusashell",
		Args:        []string{"serve"},
		WorkingDir:  "/home/nsuser/data",
		Env: map[string]string{
			"Z_LAST":      "z",
			"CONFIG_PATH": "/home/nsuser/.config/nusashell/config.json",
		},
	}
	got, err := renderOpenrcScript(spec, openrcScript{
		User:  "nsuser",
		Home:  "/home/nsuser",
		Shell: "/bin/sh",
		Log:   "/home/nsuser/.local/state/nusashell/nusashell.log",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `#!/sbin/openrc-run
# Written by "nusashell serve install", which replaces this file.
# Put your own settings in /etc/conf.d/nusashell.

name="NusaShell"
description="NusaShell"
supervisor=supervise-daemon
command="/home/nsuser/.local/bin/nusashell"
command_args="serve"
command_user="nsuser"
directory="/home/nsuser/data"
output_log="/home/nsuser/.local/state/nusashell/nusashell.log"
error_log="/home/nsuser/.local/state/nusashell/nusashell.log"
respawn_delay=2
respawn_max=5
respawn_period=60
retry="TERM/30/KILL/5"
rc_cgroup_cleanup="yes"

export HOME="/home/nsuser" LOGNAME="nsuser" SHELL="/bin/sh" USER="nsuser"
export CONFIG_PATH="/home/nsuser/.config/nusashell/config.json"
export Z_LAST="z"

depend() {
	need localmount
	want cgroups
	use net dns logger
	after firewall
}

# Give this service's own cgroup to the user, so NusaShell can limit the
# commands it runs, and start the server in the part without limits.
start_pre() {
	local cg="/sys/fs/cgroup/openrc.${RC_SVCNAME}" dir file
	[ -f "$cg/cgroup.procs" ] || return 0
	mkdir -p "$cg/nusashellcore" || return 0
	for dir in "$cg" "$cg/nusashellcore"; do
		chown "$command_user" "$dir"
		for file in cgroup.procs cgroup.threads cgroup.subtree_control; do
			chown "$command_user" "$dir/$file"
		done
	done
	echo 0 > "$cg/nusashellcore/cgroup.procs"
	return 0
}

stop_post() {
	local cg="/sys/fs/cgroup/openrc.${RC_SVCNAME}"
	[ -d "$cg" ] && find "$cg" -mindepth 1 -depth -type d -exec rmdir {} \; 2>/dev/null
	return 0
}
`
	if got != want {
		t.Fatalf("script =\n%s\nwant\n%s", got, want)
	}
	if strings.Index(got, "export CONFIG_PATH") > strings.Index(got, "export Z_LAST") {
		t.Fatalf("env exports are not sorted:\n%s", got)
	}
}

func TestOpenrcScriptRejectsBadValues(t *testing.T) {
	spec := Spec{Name: "nusashell", Description: "NusaShell", Exec: "/bin/x", Args: []string{"serve"}, WorkingDir: "/data"}
	script := openrcScript{User: "u", Home: "/h", Shell: "/bin/sh", Log: "/l"}
	for _, tc := range []struct {
		name string
		edit func(*Spec)
	}{
		{"line break in Exec", func(s *Spec) { s.Exec = "/bin/x\nrm -rf /" }},
		{"control character in an argument", func(s *Spec) { s.Args = []string{"serve\n"} }},
		{"line break in an env value", func(s *Spec) { s.Env = map[string]string{"A": "b\nc"} }},
		{"env key that is not a variable name", func(s *Spec) { s.Env = map[string]string{"A-B": "c"} }},
		{"relative Exec", func(s *Spec) { s.Exec = "nusashell" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := spec
			tc.edit(&s)
			if _, err := renderOpenrcScript(s, script); err == nil {
				t.Fatal("bad value rendered")
			}
		})
	}
}

// The fields supervise-daemon.sh passes through `eval` survive a path with
// a space, a single quote and a dollar sign: the same eval the manager runs
// reads back the exact argv in a real sh.
func TestOpenrcEvalKeepsWeirdPathsWhole(t *testing.T) {
	weird := "/tmp/we ird/o'brien/$HOME dir"
	execPath := weird + "/nusashell"
	workDir := weird + "/data"
	logPath := weird + "/nusashell.log"
	spec := Spec{
		Name:        "nusashell",
		Description: "NusaShell",
		Exec:        execPath,
		Args:        []string{"serve", "--flag", "a b", "it's"},
		WorkingDir:  workDir,
		Env:         map[string]string{"CONFIG_PATH": weird + "/config.json"},
	}
	text, err := renderOpenrcScript(spec, openrcScript{User: "nsuser", Home: "/home/nsuser", Shell: "/bin/sh", Log: logPath})
	if err != nil {
		t.Fatal(err)
	}
	header, _, ok := strings.Cut(text, "\ndepend() {")
	if !ok {
		t.Fatalf("script has no depend() section:\n%s", text)
	}
	// the eval line is supervise-daemon.sh's own, with the binary's name
	// standing in for the real supervise-daemon so a shell function can
	// print the argv it receives (dashes are not a valid function name).
	script := header + `
stdin_args() {
	for a in "$@"; do printf '%s\n' "$a"; done
}
eval stdin_args "${RC_SVCNAME}" --start ` +
		`${retry:+--retry} $retry ${directory:+--chdir} $directory ` +
		`${output_log+--stdout} ${output_log} ${error_log+--stderr} $error_log ` +
		`${respawn_delay:+--respawn-delay} $respawn_delay ${respawn_max:+--respawn-max} $respawn_max ` +
		`${respawn_period:+--respawn-period} $respawn_period ` +
		`${command_user+--user} $command_user $command -- $command_args
`
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "RC_SVCNAME=nusashell")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sh: %v\n%s", err, out)
	}
	fields := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	want := []string{
		"nusashell", "--start", "--retry", "TERM/30/KILL/5",
		"--chdir", workDir,
		"--stdout", logPath, "--stderr", logPath,
		"--respawn-delay", "2", "--respawn-max", "5", "--respawn-period", "60",
		"--user", "nsuser",
		execPath, "--", "serve", "--flag", "a b", "it's",
	}
	if len(fields) != len(want) {
		t.Fatalf("argv = %q\nwant %q", fields, want)
	}
	for i := range want {
		if fields[i] != want[i] {
			t.Fatalf("argv[%d] = %q, want %q\nall: %q", i, fields[i], want[i], fields)
		}
	}
}

func TestOpenrcRegisterFreshAsRoot(t *testing.T) {
	spec, rootDir, home := openrcFixture(t, true)
	calls := scriptedOpenrc(t, 3)
	if err := (openrc{}).Register(spec); err != nil {
		t.Fatalf("Register = %v", err)
	}
	staged := filepath.Join(home, ".config", "nusashell", "nusashell.openrc")
	raw, err := os.ReadFile(staged)
	if err != nil {
		t.Fatalf("staged script: %v", err)
	}
	if string(raw) != renderedScript(t, spec, home) {
		t.Fatalf("staged script differs from the render:\n%s", raw)
	}
	if fi, err := os.Stat(filepath.Join(home, ".local", "state", "nusashell")); err != nil || !fi.IsDir() {
		t.Fatalf("log directory was not created: %v", err)
	}
	want := []string{
		"/usr/bin/install -m 755 " + staged + " " + filepath.Join(rootDir, "etc/init.d/nusashell"),
		filepath.Join(rootDir, "sbin/rc-update") + " add nusashell default",
		filepath.Join(rootDir, "sbin/rc-service") + " nusashell restart",
	}
	got := mutations(*calls)
	if len(got) != len(want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("command %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestOpenrcRegisterFreshWithoutRoot(t *testing.T) {
	spec, rootDir, home := openrcFixture(t, false)
	calls := scriptedOpenrc(t, 3)
	err := (openrc{}).Register(spec)
	var rootErr *NeedsRootError
	if !errors.As(err, &rootErr) {
		t.Fatalf("Register = %v, want a NeedsRootError", err)
	}
	if rootErr.Manager != "OpenRC" || rootErr.What != "install" || rootErr.Restarted {
		t.Fatalf("refusal = %+v", rootErr)
	}
	staged := filepath.Join(home, ".config", "nusashell", "nusashell.openrc")
	wantCmds := []string{
		"install -m 755 " + staged + " " + filepath.Join(rootDir, "etc/init.d/nusashell"),
		"rc-update add nusashell default",
		"rc-service nusashell restart",
	}
	if strings.Join(rootErr.Commands, "\n") != strings.Join(wantCmds, "\n") {
		t.Fatalf("commands = %q, want %q", rootErr.Commands, wantCmds)
	}
	if got := mutations(*calls); len(got) != 0 {
		t.Fatalf("commands ran without root: %q", got)
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatalf("the staged script must exist for the commands to copy: %v", err)
	}
}

func TestOpenrcRegisterUnchangedRunningRestarts(t *testing.T) {
	spec, rootDir, home := openrcFixture(t, false)
	mustWriteFile(t, filepath.Join(rootDir, "etc/init.d/nusashell"), renderedScript(t, spec, home))
	link := filepath.Join(rootDir, "etc/runlevels/default/nusashell")
	if err := os.Symlink("../init.d/nusashell", link); err != nil {
		t.Fatal(err)
	}
	pid := liveChild(t)
	mustWriteFile(t, filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid"), itoa(pid)+"\n")
	calls := scriptedOpenrc(t, 0)
	if err := (openrc{}).Register(spec); err != nil {
		t.Fatalf("Register = %v", err)
	}
	if got := mutations(*calls); len(got) != 0 {
		t.Fatalf("an unchanged running service needed root steps: %q", got)
	}
	waitChildExit(t, pid)
}

func TestOpenrcRegisterChangedRunningWithoutRootRestartsThenAsks(t *testing.T) {
	spec, rootDir, home := openrcFixture(t, false)
	old := renderedScript(t, spec, home)
	old = strings.Replace(old, `command="/home/nsuser/.local/bin/nusashell"`, `command="/old/place/nusashell"`, 1)
	mustWriteFile(t, filepath.Join(rootDir, "etc/init.d/nusashell"), old)
	if err := os.Symlink("../init.d/nusashell", filepath.Join(rootDir, "etc/runlevels/default/nusashell")); err != nil {
		t.Fatal(err)
	}
	pid := liveChild(t)
	mustWriteFile(t, filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid"), itoa(pid)+"\n")
	calls := scriptedOpenrc(t, 0)
	err := (openrc{}).Register(spec)
	var rootErr *NeedsRootError
	if !errors.As(err, &rootErr) {
		t.Fatalf("Register = %v, want a NeedsRootError", err)
	}
	if !rootErr.Restarted || rootErr.What != "install" || rootErr.Manager != "OpenRC" {
		t.Fatalf("refusal = %+v, want Restarted with What install", rootErr)
	}
	if len(rootErr.Commands) != 3 {
		t.Fatalf("commands = %q, want the three definition steps", rootErr.Commands)
	}
	if got := mutations(*calls); len(got) != 0 {
		t.Fatalf("root steps ran without root: %q", got)
	}
	waitChildExit(t, pid)
	staged, err := os.ReadFile(filepath.Join(home, ".config", "nusashell", "nusashell.openrc"))
	if err != nil || string(staged) != renderedScript(t, spec, home) {
		t.Fatalf("staged script was not updated: %v\n%s", err, staged)
	}
}

func TestOpenrcRegisterAnotherUsersServiceRefused(t *testing.T) {
	spec, rootDir, home := openrcFixture(t, true)
	other := strings.Replace(renderedScript(t, spec, home), `command_user="nsuser"`, `command_user="otheruser"`, 1)
	mustWriteFile(t, filepath.Join(rootDir, "etc/init.d/nusashell"), other)
	scriptedOpenrc(t, 3)
	err := (openrc{}).Register(spec)
	if err == nil || err.Error() != "the NusaShell service on this machine belongs to otheruser; OpenRC runs one per machine" {
		t.Fatalf("Register = %v", err)
	}
}

func TestOpenrcRegisterForeignFileRefused(t *testing.T) {
	spec, rootDir, _ := openrcFixture(t, true)
	scriptPath := filepath.Join(rootDir, "etc/init.d/nusashell")
	mustWriteFile(t, scriptPath, "#!/sbin/openrc-run\nexec /usr/bin/nusashell\n")
	scriptedOpenrc(t, 3)
	err := (openrc{}).Register(spec)
	if err == nil || err.Error() != scriptPath+" exists and NusaShell did not write it" {
		t.Fatalf("Register = %v", err)
	}
}

func TestOpenrcRegisterUnchangedStoppedRunsOnlyMissingSteps(t *testing.T) {
	spec, rootDir, home := openrcFixture(t, true)
	mustWriteFile(t, filepath.Join(rootDir, "etc/init.d/nusashell"), renderedScript(t, spec, home))
	// stopped and not enabled: enable and start are the only steps
	calls := scriptedOpenrc(t, 3)
	if err := (openrc{}).Register(spec); err != nil {
		t.Fatalf("Register = %v", err)
	}
	got := mutations(*calls)
	want := []string{
		filepath.Join(rootDir, "sbin/rc-update") + " add nusashell default",
		filepath.Join(rootDir, "sbin/rc-service") + " nusashell start",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

func TestOpenrcDeregisterWithoutRootChangesNothing(t *testing.T) {
	spec, rootDir, home := openrcFixture(t, false)
	scriptPath := filepath.Join(rootDir, "etc/init.d/nusashell")
	mustWriteFile(t, scriptPath, renderedScript(t, spec, home))
	mustWriteFile(t, filepath.Join(home, ".config", "nusashell", "nusashell.openrc"), "staged")
	calls := scriptedOpenrc(t, 0)
	_, err := (openrc{}).Deregister("nusashell")
	var rootErr *NeedsRootError
	if !errors.As(err, &rootErr) {
		t.Fatalf("Deregister = %v, want a NeedsRootError", err)
	}
	if rootErr.What != "remove" || rootErr.Manager != "OpenRC" || rootErr.Restarted {
		t.Fatalf("refusal = %+v", rootErr)
	}
	want := []string{
		"rc-service nusashell stop",
		"rc-update del nusashell default",
		"rm " + scriptPath,
	}
	if strings.Join(rootErr.Commands, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commands = %q, want %q", rootErr.Commands, want)
	}
	if got := mutations(*calls); len(got) != 0 {
		t.Fatalf("commands ran without root: %q", got)
	}
	if _, statErr := os.Stat(scriptPath); statErr != nil {
		t.Fatalf("the init script changed without root: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(home, ".config", "nusashell", "nusashell.openrc")); statErr != nil {
		t.Fatalf("the staged script went without root: %v", statErr)
	}
}

func TestOpenrcDeregisterAsRootRemovesEverything(t *testing.T) {
	spec, rootDir, home := openrcFixture(t, true)
	mustWriteFile(t, filepath.Join(rootDir, "etc/init.d/nusashell"), renderedScript(t, spec, home))
	staged := filepath.Join(home, ".config", "nusashell", "nusashell.openrc")
	mustWriteFile(t, staged, "staged")
	calls := scriptedOpenrc(t, 0)
	if _, err := (openrc{}).Deregister("nusashell"); err != nil {
		t.Fatalf("Deregister = %v", err)
	}
	got := mutations(*calls)
	want := []string{
		filepath.Join(rootDir, "sbin/rc-service") + " nusashell stop",
		filepath.Join(rootDir, "sbin/rc-update") + " del nusashell default",
		"/bin/rm " + filepath.Join(rootDir, "etc/init.d/nusashell"),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged script still there: %v", err)
	}
}

func TestOpenrcDeregisterWithoutScriptRemovesStagedOnly(t *testing.T) {
	_, rootDir, home := openrcFixture(t, false)
	staged := filepath.Join(home, ".config", "nusashell", "nusashell.openrc")
	mustWriteFile(t, staged, "staged")
	calls := scriptedOpenrc(t, 0)
	if _, err := (openrc{}).Deregister("nusashell"); err != nil {
		t.Fatalf("Deregister = %v", err)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged script still there: %v", err)
	}
	if got := mutations(*calls); len(got) != 0 {
		t.Fatalf("commands ran with no service installed: %q", got)
	}
	_ = rootDir
}

func TestOpenrcDeregisterForeignFileRefused(t *testing.T) {
	_, rootDir, _ := openrcFixture(t, true)
	scriptPath := filepath.Join(rootDir, "etc/init.d/nusashell")
	mustWriteFile(t, scriptPath, "#!/sbin/openrc-run\nexec /usr/bin/nusashell\n")
	scriptedOpenrc(t, 0)
	if _, err := (openrc{}).Deregister("nusashell"); err == nil || err.Error() != scriptPath+" exists and NusaShell did not write it" {
		t.Fatalf("Deregister = %v", err)
	}
}

func TestOpenrcStart(t *testing.T) {
	t.Run("a crashed service is restarted", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, true)
		calls := scriptedOpenrc(t, 32)
		if err := (openrc{}).Start("nusashell"); err != nil {
			t.Fatalf("Start = %v", err)
		}
		want := filepath.Join(rootDir, "sbin/rc-service") + " nusashell restart"
		if got := mutations(*calls); len(got) != 1 || got[0] != want {
			t.Fatalf("commands = %q, want %q", got, want)
		}
	})
	t.Run("a stopped service is started", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, true)
		calls := scriptedOpenrc(t, 3)
		if err := (openrc{}).Start("nusashell"); err != nil {
			t.Fatalf("Start = %v", err)
		}
		want := filepath.Join(rootDir, "sbin/rc-service") + " nusashell start"
		if got := mutations(*calls); len(got) != 1 || got[0] != want {
			t.Fatalf("commands = %q, want %q", got, want)
		}
	})
	t.Run("an active service needs nothing", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, true)
		pid := liveChild(t)
		mustWriteFile(t, filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid"), itoa(pid))
		calls := scriptedOpenrc(t, 0)
		if err := (openrc{}).Start("nusashell"); err != nil {
			t.Fatalf("Start = %v", err)
		}
		if got := mutations(*calls); len(got) != 0 {
			t.Fatalf("an active service ran commands: %q", got)
		}
	})
	t.Run("without root the refusal names the command", func(t *testing.T) {
		openrcFixture(t, false)
		scriptedOpenrc(t, 3)
		err := (openrc{}).Start("nusashell")
		var rootErr *NeedsRootError
		if !errors.As(err, &rootErr) || rootErr.What != "start" || len(rootErr.Commands) != 1 || rootErr.Commands[0] != "rc-service nusashell start" {
			t.Fatalf("Start = %v (%+v)", err, rootErr)
		}
	})
}

func TestOpenrcStop(t *testing.T) {
	t.Run("a stopped service is already stopped", func(t *testing.T) {
		openrcFixture(t, false)
		calls := scriptedOpenrc(t, 3)
		if err := (openrc{}).Stop("nusashell"); err != nil {
			t.Fatalf("Stop = %v", err)
		}
		if got := mutations(*calls); len(got) != 0 {
			t.Fatalf("a stopped service ran commands: %q", got)
		}
	})
	t.Run("a running service is stopped through rc-service", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, true)
		pid := liveChild(t)
		mustWriteFile(t, filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid"), itoa(pid))
		calls := scriptedOpenrc(t, 0)
		if err := (openrc{}).Stop("nusashell"); err != nil {
			t.Fatalf("Stop = %v", err)
		}
		want := filepath.Join(rootDir, "sbin/rc-service") + " nusashell stop"
		if got := mutations(*calls); len(got) != 1 || got[0] != want {
			t.Fatalf("commands = %q, want %q", got, want)
		}
	})
	t.Run("a crashed service gets a real stop", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, true)
		calls := scriptedOpenrc(t, 32)
		if err := (openrc{}).Stop("nusashell"); err != nil {
			t.Fatalf("Stop = %v", err)
		}
		want := filepath.Join(rootDir, "sbin/rc-service") + " nusashell stop"
		if got := mutations(*calls); len(got) != 1 || got[0] != want {
			t.Fatalf("commands = %q, want %q", got, want)
		}
	})
	t.Run("a service in respawn_delay is still stopped", func(t *testing.T) {
		// status says started while the daemon has no child yet: stopping it
		// is a real stop, not a no-op.
		_, rootDir, _ := openrcFixture(t, true)
		calls := scriptedOpenrc(t, 0)
		if err := (openrc{}).Stop("nusashell"); err != nil {
			t.Fatalf("Stop = %v", err)
		}
		want := filepath.Join(rootDir, "sbin/rc-service") + " nusashell stop"
		if got := mutations(*calls); len(got) != 1 || got[0] != want {
			t.Fatalf("commands = %q, want %q", got, want)
		}
	})
	t.Run("without root the refusal names the command", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, false)
		pid := liveChild(t)
		mustWriteFile(t, filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid"), itoa(pid))
		scriptedOpenrc(t, 0)
		err := (openrc{}).Stop("nusashell")
		var rootErr *NeedsRootError
		if !errors.As(err, &rootErr) || rootErr.What != "stop" || len(rootErr.Commands) != 1 || rootErr.Commands[0] != "rc-service nusashell stop" {
			t.Fatalf("Stop = %v (%+v)", err, rootErr)
		}
	})
}

func TestOpenrcStatusCodes(t *testing.T) {
	openrcFixture(t, true)
	for _, tc := range []struct {
		code int
		want State
	}{
		{0, StateRunning},
		{32, StateFailed},
		{64, StateFailed},
		{3, StateStopped},
		{1, StateStopped},
		{8, StateStopped},
	} {
		withExec(t, func(string, []string) ([]byte, int, error) {
			return []byte(" * status: x\n"), tc.code, nil
		})
		report, state, err := (openrc{}).Status("nusashell")
		if err != nil {
			t.Fatalf("status %d: err = %v", tc.code, err)
		}
		if state != tc.want {
			t.Fatalf("status %d = %v, want %v", tc.code, state, tc.want)
		}
		if report != " * status: x" {
			t.Fatalf("report = %q", report)
		}
	}
	withExec(t, func(string, []string) ([]byte, int, error) {
		return nil, -1, errors.New("exec: not found")
	})
	if _, _, err := (openrc{}).Status("nusashell"); err == nil {
		t.Fatal("a tool that cannot run must be an error")
	}
}

func TestOpenrcMainPID(t *testing.T) {
	_, rootDir, _ := openrcFixture(t, true)
	pidPath := filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid")
	if got := (openrc{}).MainPID("nusashell"); got != 0 {
		t.Fatalf("MainPID without a saved pid = %d, want 0", got)
	}
	pid := liveChild(t)
	mustWriteFile(t, pidPath, itoa(pid)+"\n")
	if got := (openrc{}).MainPID("nusashell"); got != pid {
		t.Fatalf("MainPID = %d, want the live child %d", got, pid)
	}
	// a pid that has exited is no main process
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, pidPath, itoa(gone.Process.Pid)+"\n")
	if got := (openrc{}).MainPID("nusashell"); got != 0 {
		t.Fatalf("MainPID of a dead pid = %d, want 0", got)
	}
	mustWriteFile(t, pidPath, "not-a-pid\n")
	if got := (openrc{}).MainPID("nusashell"); got != 0 {
		t.Fatalf("MainPID of garbage = %d, want 0", got)
	}
}

func TestOpenrcRestartAndRestartsOnExit(t *testing.T) {
	t.Run("RestartsOnExit follows the running status, not the pid", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			code int
			pid  bool
			want bool
		}{
			{"running with a live child", 0, true, true},
			// during respawn_delay child_pid is empty while the service is still started
			{"running in respawn_delay", 0, false, true},
			{"stopped", 3, false, false},
			{"crashed", 32, false, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, rootDir, _ := openrcFixture(t, true)
				if tc.pid {
					pid := liveChild(t)
					mustWriteFile(t, filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid"), itoa(pid))
				}
				scriptedOpenrc(t, tc.code)
				if got := (openrc{}).RestartsOnExit("nusashell"); got != tc.want {
					t.Fatalf("RestartsOnExit = %v, want %v", got, tc.want)
				}
			})
		}
	})
	t.Run("Restart signals a live child", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, true)
		pid := liveChild(t)
		mustWriteFile(t, filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid"), itoa(pid))
		scriptedOpenrc(t, 0)
		if err := (openrc{}).Restart("nusashell"); err != nil {
			t.Fatalf("Restart = %v", err)
		}
		waitChildExit(t, pid)
	})
	t.Run("Restart in respawn_delay leaves it to the daemon", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, true)
		_ = rootDir
		scriptedOpenrc(t, 0)
		if err := (openrc{}).Restart("nusashell"); err != nil {
			t.Fatalf("Restart while running without a child = %v, want nil", err)
		}
	})
	t.Run("Restart of a service that is not running refuses", func(t *testing.T) {
		openrcFixture(t, true)
		scriptedOpenrc(t, 3)
		if err := (openrc{}).Restart("nusashell"); err == nil || err.Error() != "the service is not running" {
			t.Fatalf("Restart while stopped = %v, want the not-running error", err)
		}
		scriptedOpenrc(t, 32)
		if err := (openrc{}).Restart("nusashell"); err == nil || err.Error() != "the service is not running" {
			t.Fatalf("Restart while crashed = %v, want the not-running error", err)
		}
	})
}

func TestOpenrcActiveAndElsewhere(t *testing.T) {
	_, rootDir, _ := openrcFixture(t, true)
	mustWriteFile(t, filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid"), itoa(os.Getpid()))
	withExec(t, func(string, []string) ([]byte, int, error) { return []byte("started\n"), 0, nil })
	if !(openrc{}).Active("nusashell") {
		t.Fatal("Active must be true for a running service with a live pid")
	}
	if (openrc{}).ActiveElsewhere("nusashell") {
		t.Fatal("this process IS the service: ActiveElsewhere must be false")
	}
	other := liveChild(t)
	mustWriteFile(t, filepath.Join(rootDir, "run/openrc/options/nusashell/child_pid"), itoa(other))
	if !(openrc{}).ActiveElsewhere("nusashell") {
		t.Fatal("another pid runs the service: ActiveElsewhere must be true")
	}
	withExec(t, func(string, []string) ([]byte, int, error) { return []byte("stopped\n"), 3, nil })
	if (openrc{}).Active("nusashell") {
		t.Fatal("a stopped service is not active")
	}
}

func TestOpenrcWorkloadBlock(t *testing.T) {
	openrcFixture(t, true)
	t.Run("cgroup v1 is named with the rc.conf fix", func(t *testing.T) {
		block := openrc{}.WorkloadBlock()
		if block == nil || block.Code != dservice.WorkloadBlockNoUserManager {
			t.Fatalf("block = %+v", block)
		}
		if block.Note != `NusaShell needs cgroup v2. In /etc/rc.conf, set rc_cgroup_mode="unified", then restart the machine.` {
			t.Fatalf("note = %q", block.Note)
		}
	})
	t.Run("a unified cgroup root with cpu and memory is no block", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, true)
		mustWriteFile(t, filepath.Join(rootDir, "sys/fs/cgroup/cgroup.controllers"), "cpu memory pids\n")
		if block := (openrc{}).WorkloadBlock(); block != nil {
			t.Fatalf("block = %+v, want nil", block)
		}
	})
	t.Run("a root without the memory controller is still named", func(t *testing.T) {
		_, rootDir, _ := openrcFixture(t, true)
		mustWriteFile(t, filepath.Join(rootDir, "sys/fs/cgroup/cgroup.controllers"), "cpu pids\n")
		if block := (openrc{}).WorkloadBlock(); block == nil {
			t.Fatal("a root without memory must carry the diagnosis")
		}
	})
}

func TestOpenrcNamesAndEnvironmentFacts(t *testing.T) {
	if got := (openrc{}).Name(); got != "OpenRC service" {
		t.Fatalf("Name = %q", got)
	}
	if got := (openrc{}).StartsAt(); got != "boot" {
		t.Fatalf("StartsAt = %q", got)
	}
	if err := (openrc{}).PersistAcrossLogout(); err != nil {
		t.Fatalf("PersistAcrossLogout = %v, want nil (a boot service needs nothing extra)", err)
	}
	openrcFixture(t, true)
	if err := (openrc{}).Available(); err != nil {
		t.Fatalf("Available = %v", err)
	}
	// a machine OpenRC did not boot answers the refusal
	if err := os.Remove(filepath.Join(openrcRoot, "run/openrc/softlevel")); err != nil {
		t.Fatal(err)
	}
	if err := (openrc{}).Available(); err == nil || err.Error() != "OpenRC did not start this machine" {
		t.Fatalf("Available = %v", err)
	}
}

// waitChildExit fails the test when pid is still alive — a Restart's SIGTERM
// must have ended the child.
func waitChildExit(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("child %d still alive after the restart signal", pid)
}

// "running" is OpenRC's record: during respawn_delay the daemon has no
// child yet and the service is still started — an unchanged running
// service needs only the restart, and a changed one already restarted the
// binary before asking root.
func TestOpenrcRegisterCountsARespawnDelayServiceAsRunning(t *testing.T) {
	t.Run("unchanged and enabled: restart only", func(t *testing.T) {
		spec, rootDir, home := openrcFixture(t, false)
		mustWriteFile(t, filepath.Join(rootDir, "etc/init.d/nusashell"), renderedScript(t, spec, home))
		if err := os.Symlink("../init.d/nusashell", filepath.Join(rootDir, "etc/runlevels/default/nusashell")); err != nil {
			t.Fatal(err)
		}
		calls := scriptedOpenrc(t, 0) // started, no child_pid: respawn_delay
		if err := (openrc{}).Register(spec); err != nil {
			t.Fatalf("Register = %v", err)
		}
		if got := mutations(*calls); len(got) != 0 {
			t.Fatalf("commands = %q, want none (no child to signal; the daemon starts it)", got)
		}
	})
	t.Run("changed without root: restarted is true", func(t *testing.T) {
		spec, rootDir, home := openrcFixture(t, false)
		old := strings.Replace(renderedScript(t, spec, home), `command="/home/nsuser/.local/bin/nusashell"`, `command="/old/place/nusashell"`, 1)
		mustWriteFile(t, filepath.Join(rootDir, "etc/init.d/nusashell"), old)
		if err := os.Symlink("../init.d/nusashell", filepath.Join(rootDir, "etc/runlevels/default/nusashell")); err != nil {
			t.Fatal(err)
		}
		scriptedOpenrc(t, 0)
		err := (openrc{}).Register(spec)
		var rootErr *NeedsRootError
		if !errors.As(err, &rootErr) {
			t.Fatalf("Register = %v, want a NeedsRootError", err)
		}
		if !rootErr.Restarted {
			t.Fatalf("refusal = %+v, want Restarted: the daemon is already about to start the new binary", rootErr)
		}
	})
}

// The displayed install command shell-quotes a staged path that holds a
// space; the argv that runs the install carries it raw.
func TestOpenrcInstallCommandQuotesTheStagedPathOnDisplay(t *testing.T) {
	staged := "/home/al ice/.config/nusashell/nusashell.openrc"
	scriptPath := "/etc/init.d/nusashell"
	cmd := openrcInstallCommand(staged, scriptPath)
	if got, want := strings.Join(cmd.Args, " "), `-m 755 '/home/al ice/.config/nusashell/nusashell.openrc' /etc/init.d/nusashell`; got != want {
		t.Fatalf("displayed args = %q, want %q", got, want)
	}
	if len(cmd.Argv) != 5 || cmd.Argv[3] != staged || cmd.Argv[4] != scriptPath {
		t.Fatalf("argv = %q, want the raw paths", cmd.Argv)
	}
	// a safe path stays bare so the common command reads plainly
	plain := openrcInstallCommand("/home/u/.config/nusashell/nusashell.openrc", scriptPath)
	if got := strings.Join(plain.Args, " "); got != "-m 755 /home/u/.config/nusashell/nusashell.openrc /etc/init.d/nusashell" {
		t.Fatalf("plain displayed args = %q", got)
	}
	// and a path with a space in the remove step too
	rm := openrcRemoveCommand("/etc/init.d/nusashell")
	if got := strings.Join(rm.Args, " "); got != "/etc/init.d/nusashell" {
		t.Fatalf("remove displayed args = %q", got)
	}
}
