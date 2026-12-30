//go:build linux

package system

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// factsIn builds the scratch tree the delegation preflight reads:
// user@<uid>.service's cgroup.controllers and the sockets named in
// sockets (relative to the runtime dir: "bus", "systemd/private"). The
// host is one systemd booted — the bus there is a manager — and helps
// tests opt out of that.
func factsIn(t *testing.T, uid int, sockets, controllers string) workloadHostFacts {
	t.Helper()
	root := t.TempDir()
	f := workloadHostFacts{uid: uid, username: "nsaudit", cgroupRoot: filepath.Join(root, "cgroup"), runtimeDir: filepath.Join(root, "run"), systemdBooted: true}
	for _, name := range strings.Fields(sockets) {
		sock := filepath.Join(f.runtimeDir, name)
		if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sock, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if controllers != "" {
		dir := filepath.Join(f.cgroupRoot, "user.slice", "user-1000.slice", "user@1000.service")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cgroup.controllers"), []byte(controllers+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestDelegationBlockFromCheapFacts(t *testing.T) {
	t.Run("no user manager bus", func(t *testing.T) {
		b := factsIn(t, 1000, "", "cpu memory pids").block()
		if b == nil || b.Code != dservice.WorkloadBlockNoUserManager {
			t.Fatalf("block = %+v, want no_user_manager", b)
		}
		if b.Message != "NusaShell found no systemd user manager for nsaudit and cannot manage cgroups itself here, so terminals and local agents cannot start. Exec, files, chat, and hosted models still work." {
			t.Fatalf("message = %q", b.Message)
		}
		if len(b.Commands) != 0 || b.Note != "" {
			t.Fatalf("a missing user manager has no verified fix: %+v", b)
		}
	})
	t.Run("a private socket alone is a manager", func(t *testing.T) {
		// Debian without dbus-user-session: the manager answers on
		// systemd/private and there is no bus socket.
		if b := factsIn(t, 1000, "systemd/private", "cpu memory pids").block(); b != nil {
			t.Fatalf("block = %+v, want nil with systemd/private present", b)
		}
		b := factsIn(t, 1000, "systemd/private", "memory pids").block()
		if b == nil || b.Code != dservice.WorkloadBlockCPUNotDelegated {
			t.Fatalf("block = %+v, want the delegation verdict with systemd/private present", b)
		}
	})
	t.Run("a session bus elsewhere leaves the verdict to the probe", func(t *testing.T) {
		f := factsIn(t, 1000, "", "memory pids")
		f.sessionBus = "unix:path=/tmp/other/bus"
		if b := f.block(); b != nil {
			t.Fatalf("block = %+v, want nil when DBUS_SESSION_BUS_ADDRESS names another bus", b)
		}
	})
	t.Run("stock centos stream 9 delegates memory pids only", func(t *testing.T) {
		b := factsIn(t, 1000, "bus", "memory pids").block()
		if b == nil || b.Code != dservice.WorkloadBlockCPUNotDelegated {
			t.Fatalf("block = %+v, want cpu_not_delegated", b)
		}
		if b.Message != "systemd does not let nsaudit's services limit CPU use, so terminals and local agents cannot start. Exec still works." {
			t.Fatalf("message = %q", b.Message)
		}
		want := []string{
			"sudo mkdir -p /etc/systemd/system/user@1000.service.d",
			`printf '[Service]\nDelegate=cpu memory pids\n' | sudo tee /etc/systemd/system/user@1000.service.d/nusashell.conf`,
			"sudo systemctl daemon-reload",
			"sudo systemctl restart user@1000.service",
		}
		if strings.Join(b.Commands, "\n") != strings.Join(want, "\n") {
			t.Fatalf("commands = %q, want %q", b.Commands, want)
		}
		if b.Note != "The last command restarts user@1000.service and ends everything nsaudit runs there, including a desktop session. Restarting the machine later works too." {
			t.Fatalf("note = %q", b.Note)
		}
	})
	t.Run("memory not delegated", func(t *testing.T) {
		b := factsIn(t, 1000, "bus", "cpu pids").block()
		if b == nil || b.Code != dservice.WorkloadBlockMemoryNotDelegated {
			t.Fatalf("block = %+v, want memory_not_delegated", b)
		}
		if b.Message != "systemd does not let nsaudit's services limit memory use, so terminals and local agents cannot start. Exec still works." {
			t.Fatalf("message = %q", b.Message)
		}
		if len(b.Commands) != 4 || !strings.Contains(b.Commands[1], "Delegate=cpu memory pids") {
			t.Fatalf("commands = %q, want the same drop-in that keeps every controller", b.Commands)
		}
	})
	t.Run("cpu wins when both are missing", func(t *testing.T) {
		b := factsIn(t, 1000, "bus", "pids").block()
		if b == nil || b.Code != dservice.WorkloadBlockCPUNotDelegated {
			t.Fatalf("block = %+v, want cpu_not_delegated first", b)
		}
	})
	t.Run("delegated looks right", func(t *testing.T) {
		if b := factsIn(t, 1000, "bus", "cpu memory pids").block(); b != nil {
			t.Fatalf("block = %+v, want nil", b)
		}
	})
	t.Run("unreadable controllers leaves the verdict to the probe", func(t *testing.T) {
		if b := factsIn(t, 1000, "bus", "").block(); b != nil {
			t.Fatalf("block = %+v, want nil without a readable controllers file", b)
		}
	})
}

// The block error carries the diagnosis for the API and the sentence a
// model relays, and stays an ErrWorkloadUnavailable for existing checks.
func TestWorkloadBlockErrorText(t *testing.T) {
	block := factsIn(t, 1000, "bus", "memory pids").block()
	err := &dservice.WorkloadBlockError{Block: *block}
	if !strings.Contains(err.Error(), "terminals and local agents cannot start. Exec still works.") ||
		!strings.HasSuffix(err.Error(), "An administrator can fix this; the Terminal tab shows the commands.") {
		t.Fatalf("error text = %q", err.Error())
	}
	if !errors.Is(err, dservice.ErrWorkloadUnavailable) {
		t.Fatal("the block error must unwrap to ErrWorkloadUnavailable")
	}
	if got := dservice.BlockedBy(err); got == nil || got.Code != dservice.WorkloadBlockCPUNotDelegated {
		t.Fatalf("BlockedBy = %+v", got)
	}
	noFix := &dservice.WorkloadBlockError{Block: dservice.WorkloadBlock{Code: dservice.WorkloadBlockNoUserManager, Message: "no manager"}}
	if noFix.Error() != "no manager" {
		t.Fatalf("a block without commands carries the sentence alone: %q", noFix.Error())
	}
}

// A bus on a host systemd did not boot is not a systemd manager, and a
// container's cgroup setup is named as its own diagnosis — not as a
// missing user manager on a bare host.
func TestCgroupBlockFromCheapFacts(t *testing.T) {
	t.Run("a container whose cgroups do not allow it", func(t *testing.T) {
		f := factsIn(t, 1000, "", "")
		f.systemdBooted = false
		f.container = true
		b := f.block()
		if b == nil || b.Code != dservice.WorkloadBlockContainerCgroup {
			t.Fatalf("block = %+v, want container_cgroup", b)
		}
		if b.Message != "This container does not let NusaShell limit supervised workloads, so terminals and local agents cannot start. Exec, files, chat, and hosted models still work." {
			t.Fatalf("message = %q", b.Message)
		}
		if b.Note != "To allow it, run NusaShell as root in the container and create the container with writable cgroups: --security-opt writable-cgroups=true on Docker 28 or newer, or --security-opt unmask=/sys/fs/cgroup on Podman. The host must use cgroup v2." {
			t.Fatalf("note = %q", b.Note)
		}
		if len(b.Commands) != 0 {
			t.Fatalf("a container's fix is on the container's side, not commands here: %q", b.Commands)
		}
	})
	t.Run("a bare host with no user manager and no cgroups of its own", func(t *testing.T) {
		f := factsIn(t, 1000, "", "")
		f.systemdBooted = false
		b := f.block()
		if b == nil || b.Code != dservice.WorkloadBlockNoUserManager {
			t.Fatalf("block = %+v, want no_user_manager", b)
		}
		if b.Note != "" {
			t.Fatalf("a bare host's missing manager carries no note: %q", b.Note)
		}
	})
	t.Run("no user manager but own cgroups work", func(t *testing.T) {
		_, root := scratchCgroup(t, "/app.slice/run-x.scope")
		f := factsIn(t, 1000, "", "")
		f.cgroupRoot = root
		f.selfCgroup = "/app.slice/run-x.scope"
		f.systemdBooted = false
		if b := f.block(); b != nil {
			t.Fatalf("block = %+v, want nil when the own cgroup preflight passes", b)
		}
	})
	t.Run("bus alone on a host systemd did not boot", func(t *testing.T) {
		f := factsIn(t, 1000, "bus", "")
		f.systemdBooted = false
		if b := f.block(); b == nil || b.Code != dservice.WorkloadBlockNoUserManager {
			t.Fatalf("block = %+v, want the own-cgroup verdict, not a systemd one", b)
		}
	})
}

// The preflight and scopeEnv read the same runtime dir: XDG_RUNTIME_DIR
// when set, /run/user/<uid> otherwise.
func TestUserRuntimeDirIsSharedWithScopeEnv(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/tmp/rt-test")
	if got := userRuntimeDir(); got != "/tmp/rt-test" {
		t.Fatalf("userRuntimeDir = %q, want XDG_RUNTIME_DIR", got)
	}
	t.Setenv("XDG_RUNTIME_DIR", "")
	want := "/run/user/" + strconv.Itoa(os.Getuid())
	if got := userRuntimeDir(); got != want {
		t.Fatalf("userRuntimeDir = %q, want %q", got, want)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	env := scopeEnv()
	if !containsEnv(env, "XDG_RUNTIME_DIR="+want) {
		t.Fatalf("scopeEnv lacks the runtime dir: %v", env)
	}
}

func containsEnv(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}

// On a machine OpenRC booted the no_user_manager block carries the fix a
// person can act on: switch the cgroup mode when there is no cgroup v2,
// else run NusaShell as its OpenRC service.
func TestOpenrcNoUserManagerNotes(t *testing.T) {
	stageOpenrcBoot := func(t *testing.T, booted bool) {
		t.Helper()
		root := t.TempDir()
		if booted {
			mustWriteFile(t, filepath.Join(root, "run/openrc/softlevel"), "default\n")
		}
		prev := openrcRoot
		t.Cleanup(func() { openrcRoot = prev })
		openrcRoot = root
	}
	noManager := func(t *testing.T, self string, controllers string) workloadHostFacts {
		t.Helper()
		w, root := scratchCgroup(t, self)
		_ = w
		if controllers != "" {
			mustWrite(t, filepath.Join(cgroupBase(root, self), "cgroup.controllers"), controllers+"\n")
		}
		f := factsIn(t, 1000, "", "")
		f.systemdBooted = false
		f.cgroupRoot = root
		f.selfCgroup = self
		return f
	}
	t.Run("no cgroup v2 at the root names rc_cgroup_mode", func(t *testing.T) {
		stageOpenrcBoot(t, true)
		f := factsIn(t, 1000, "", "")
		f.systemdBooted = false
		f.cgroupRoot = filepath.Join(t.TempDir(), "cgroup")
		b := f.block()
		if b == nil || b.Code != dservice.WorkloadBlockNoUserManager {
			t.Fatalf("block = %+v, want no_user_manager", b)
		}
		if b.Note != `NusaShell needs cgroup v2. In /etc/rc.conf, set rc_cgroup_mode="unified", then restart the machine.` {
			t.Fatalf("note = %q", b.Note)
		}
	})
	t.Run("outside the OpenRC service it names serve install", func(t *testing.T) {
		stageOpenrcBoot(t, true)
		f := noManager(t, "/user.slice/session-1.scope", "cpu pids")
		b := f.block()
		if b == nil || b.Code != dservice.WorkloadBlockNoUserManager {
			t.Fatalf("block = %+v, want no_user_manager", b)
		}
		if b.Note != `Run "nusashell serve install" to install NusaShell as an OpenRC service. The service may limit commands.` {
			t.Fatalf("note = %q", b.Note)
		}
	})
	t.Run("inside an openrc service cgroup the block carries no OpenRC note", func(t *testing.T) {
		stageOpenrcBoot(t, true)
		f := noManager(t, "/openrc.nusashell/nusashellcore", "cpu pids")
		b := f.block()
		if b == nil || b.Code != dservice.WorkloadBlockNoUserManager {
			t.Fatalf("block = %+v, want no_user_manager", b)
		}
		if b.Note != "" {
			t.Fatalf("note = %q, want none inside the service", b.Note)
		}
	})
	t.Run("a cgroup other than the NusaShell service names serve install", func(t *testing.T) {
		const serviceNote = `Run "nusashell serve install" to install NusaShell as an OpenRC service. The service may limit commands.`
		for _, tc := range []struct {
			self   string
			booted bool
			want   string
		}{
			{"/openrc.nusashell", true, ""},
			{"/openrc.nusashell", false, ""},
			{"/openrc.sshd", true, serviceNote},
			{"/openrc.sshd", false, ""},
			{"/openrc", true, serviceNote},
			{"/openrc", false, ""},
			{"/", true, serviceNote},
			{"/", false, ""},
			{"/user.slice/session-1.scope", true, serviceNote},
			{"/user.slice/session-1.scope", false, ""},
		} {
			t.Run(fmt.Sprintf("%s booted=%v", tc.self, tc.booted), func(t *testing.T) {
				stageOpenrcBoot(t, tc.booted)
				f := noManager(t, tc.self, "cpu pids")
				b := f.block()
				if b == nil || b.Code != dservice.WorkloadBlockNoUserManager {
					t.Fatalf("block = %+v, want no_user_manager", b)
				}
				if b.Note != tc.want {
					t.Fatalf("note = %q, want %q", b.Note, tc.want)
				}
			})
		}
	})
	t.Run("a host OpenRC did not boot carries no OpenRC note", func(t *testing.T) {
		stageOpenrcBoot(t, false)
		f := factsIn(t, 1000, "", "")
		f.systemdBooted = false
		f.cgroupRoot = filepath.Join(t.TempDir(), "cgroup")
		b := f.block()
		if b == nil {
			t.Fatal("want the no_user_manager block")
		}
		if b.Note != "" {
			t.Fatalf("note = %q, want none without OpenRC", b.Note)
		}
	})
}
