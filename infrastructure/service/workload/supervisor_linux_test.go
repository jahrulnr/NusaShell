//go:build linux

package workload

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// TestMain makes the test binary double as `nusashell workload-exec`: an
// own-cgroup launch goes through /proc/self/exe, which in a test is the
// test binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "workload-exec" {
		if err := system.RunWorkloadExec(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "nusashell workload-exec:", err)
			os.Exit(126)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// newRealScopeSupervisor builds a supervisor on unique scratch slices —
// a shared slice for the CPU quota and an instance slice for the memory
// cap — so the real-scope tests never touch the production workload
// slice. It pre-seeds an operator CPU quota when asked, then skips when
// the host cannot run scopes.
func newRealScopeSupervisor(t *testing.T, memoryMax int64, existingQuota string) (*Supervisor, string, string) {
	t.Helper()
	shared := strings.ReplaceAll(newUnitName(), "-", "") + ".slice"
	instance := instanceSliceName(shared, "test")
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "--user", "stop", instance).Run()
		_ = exec.Command("systemctl", "--user", "stop", shared).Run()
		_ = exec.Command("systemctl", "--user", "revert", instance).Run()
		_ = exec.Command("systemctl", "--user", "revert", shared).Run()
	})
	if existingQuota != "" {
		if out, err := exec.Command("systemctl", "--user", "set-property", "--runtime", shared, "CPUQuota="+existingQuota).CombinedOutput(); err != nil {
			t.Skipf("test slice unavailable: %v (%s)", err, out)
		}
	}
	sup := newSupervisor(systemdBackend{shared: shared, instance: instance}, memoryMax, nil)
	t.Cleanup(sup.Close)
	if sup.Mode() != dservice.WorkloadHard {
		t.Skipf("workload scopes unavailable on this host: %v", sup.probeErr)
	}
	return sup, shared, instance
}

// TestSupervisorRealScope runs the whole lease lifecycle against the
// host's real systemd --user manager and reads the kernel cgroup limits
// from inside the scope: the scope's parent is the lease slice, the
// instance slice above it carries the total memory cap, and the shared
// slice above that carries the operator CPU quota.
func TestSupervisorRealScope(t *testing.T) {
	sup, shared, instance := newRealScopeSupervisor(t, 64<<20, "25%")
	lease, err := sup.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	var out bytes.Buffer
	cmd := exec.Command("sh", "-c", `
IFS=: read -r hierarchy controllers cgroup < /proc/self/cgroup || exit 1
parent=${cgroup%/*}
grandparent=${parent%/*}
greatgrandparent=${grandparent%/*}
printf '%s\n' "${parent##*/}" "${grandparent##*/}" "${greatgrandparent##*/}"
cat "/sys/fs/cgroup$greatgrandparent/cpu.max"
cat "/sys/fs/cgroup$grandparent/memory.max"
`)
	cmd.Stdout = &out
	if err := lease.Start(cmd); err != nil {
		lease.Finish(nil)
		t.Fatalf("start: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait: %v", err)
	}
	if lease.Finish(nil) {
		t.Fatal("clean exit reported an out-of-memory kill")
	}
	fields := strings.Fields(out.String())
	// parent = the lease's slice — a direct child of the instance slice;
	// grandparent = the instance slice carrying memory.max; great-
	// grandparent = the shared slice carrying the operator CPU quota.
	instancePrefix := strings.TrimSuffix(instance, ".slice") + "-"
	if len(fields) != 6 || !strings.HasPrefix(fields[0], instancePrefix) ||
		!strings.HasSuffix(fields[0], ".slice") || fields[1] != instance ||
		fields[2] != shared {
		t.Fatalf("workload cgroup hierarchy = %q; want lease slice under %s under %s", out.String(), instance, shared)
	}
	quota, quotaErr := strconv.Atoi(fields[3])
	period, periodErr := strconv.Atoi(fields[4])
	if quotaErr != nil || periodErr != nil || quota <= 0 || 4*quota != period {
		t.Fatalf("cpu.max = %q; want operator quota of 25%%", fields[3:5])
	}
	if fields[5] != "67108864" {
		t.Fatalf("memory.max = %q; want the 64MiB total cap 67108864", fields[5])
	}
}

// TestSupervisorRealSharedMemoryCap proves the cap bounds the total:
// under a 300 MiB instance cap an idle lease survives while a second
// lease that allocates without bound is confirmed killed.
func TestSupervisorRealSharedMemoryCap(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH — cannot run the allocator fixture")
	}
	sup, _, _ := newRealScopeSupervisor(t, 300<<20, "")
	idle, err := sup.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatalf("idle lease: %v", err)
	}
	idleCmd := exec.Command("sleep", "120")
	if err := idle.Start(idleCmd); err != nil {
		t.Fatalf("idle start: %v", err)
	}
	idleDone := make(chan error, 1)
	go func() { idleDone <- idleCmd.Wait() }()
	defer func() {
		_ = idleCmd.Process.Kill()
		<-idleDone
		idle.Finish(nil)
	}()

	hog, err := sup.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatalf("hog lease: %v", err)
	}
	hogCmd := exec.Command("python3", "-c",
		"x=[]\nwhile True:\n    x.append(bytearray(64*1024*1024))\n")
	var stderr bytes.Buffer
	hogCmd.Stderr = &stderr
	if err := hog.Start(hogCmd); err != nil {
		hog.Finish(nil)
		t.Fatalf("hog start: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- hogCmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-done:
		if waitErr == nil {
			t.Fatalf("allocator exited cleanly — the shared cap did not bound it (stderr: %s)", stderr.String())
		}
		t.Logf("allocator ended: %v", waitErr)
	case <-time.After(60 * time.Second):
		_ = hogCmd.Process.Kill()
		t.Fatalf("allocator outlived 60s under a 300MiB shared cap — memory.max not enforced")
	}
	if !hog.Finish(waitErr) {
		t.Fatalf("shared-cap kill not confirmed by memory.events (stderr: %s)", stderr.String())
	}
	select {
	case err := <-idleDone:
		t.Fatalf("idle lease died with the hog: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestSupervisorRealSurvivesOOMKill proves the survives policy end to
// end: a WorkloadSurvives shell whose python3 child allocates without
// bound loses only the child — the shell prints a line after the child
// dies and exits 0, and Finish reports no lease kill.
func TestSupervisorRealSurvivesOOMKill(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH — cannot run the allocator fixture")
	}
	sup, _, _ := newRealScopeSupervisor(t, 300<<20, "")
	lease, err := sup.Lease(dservice.WorkloadSurvives)
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	cmd := exec.Command("sh", "-c", `python3 -c 'x=[]
while True:
    x.append(bytearray(64*1024*1024))
'
echo SURVIVES-OK
`)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := lease.Start(cmd); err != nil {
		lease.Finish(nil)
		t.Fatalf("start: %v", err)
	}
	err = cmd.Wait()
	if err != nil {
		t.Fatalf("survives shell did not exit cleanly: %v (output: %s)", err, out.String())
	}
	if !strings.Contains(out.String(), "SURVIVES-OK") {
		t.Fatalf("shell did not print after the child died: %q", out.String())
	}
	if lease.Finish(err) {
		t.Fatal("a survives lease must not report the lease kill when only the child died")
	}
}

// TestSupervisorRealTmpfsLeftover proves the swap lift at Finish: a
// finished command's tmpfs file stays charged to its dead cgroup, and
// without the lift the kernel can never move it out — the next command
// is then killed for memory it did not use.
func TestSupervisorRealTmpfsLeftover(t *testing.T) {
	dir := tmpfsDir(t)
	if freeKB := swapFreeKB(); freeKB < 1<<20 {
		t.Skipf("host has %d kB free swap — need 1 GiB for the leftover-charge test", freeKB)
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH — cannot run the allocator fixture")
	}
	sup, _, _ := newRealScopeSupervisor(t, 300<<20, "")
	file := filepath.Join(dir, "nswork-tmpfs-"+strings.ReplaceAll(newUnitName(), "-", ""))
	defer os.Remove(file)

	l1, err := sup.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatalf("first lease: %v", err)
	}
	writeCmd := exec.Command("dd", "if=/dev/zero", "of="+file, "bs=1M", "count=200")
	if err := l1.Start(writeCmd); err != nil {
		l1.Finish(nil)
		t.Fatalf("first start: %v", err)
	}
	writeErr := writeCmd.Wait()
	if writeErr != nil {
		l1.Finish(writeErr)
		t.Fatalf("tmpfs write: %v", writeErr)
	}
	l1.Finish(writeErr)

	l2, err := sup.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatalf("second lease: %v", err)
	}
	// Touch every page so the allocation is charged, not lazily zero.
	touchCmd := exec.Command("python3", "-c",
		"x=bytearray(200*1024*1024); x[::4096]=b'\\x01'*51200")
	var out bytes.Buffer
	touchCmd.Stdout = &out
	touchCmd.Stderr = &out
	if err := l2.Start(touchCmd); err != nil {
		l2.Finish(nil)
		t.Fatalf("second start: %v", err)
	}
	touchErr := touchCmd.Wait()
	if touchErr != nil {
		l2.Finish(touchErr)
		t.Fatalf("second lease could not touch 200MiB — the leftover tmpfs charge still counts: %v (output: %s)", touchErr, out.String())
	}
	l2.Finish(touchErr)
}

// tmpfsDir picks the tmpfs mount a leftover-charge test can write to —
// /dev/shm first, /tmp when it is tmpfs — and skips when neither is.
func tmpfsDir(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("/proc/mounts")
	if err != nil {
		t.Skipf("cannot read /proc/mounts: %v", err)
	}
	fallback := ""
	for line := range strings.Lines(string(raw)) {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[2] != "tmpfs" {
			continue
		}
		switch fields[1] {
		case "/dev/shm":
			return "/dev/shm"
		case "/tmp":
			fallback = "/tmp"
		}
	}
	if fallback != "" {
		return fallback
	}
	t.Skip("no tmpfs mount for the leftover-charge test")
	return ""
}

// swapFreeKB reports SwapFree from /proc/meminfo in kB.
func swapFreeKB() int64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(raw)) {
		if !strings.HasPrefix(line, "SwapFree:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			kb, _ := strconv.ParseInt(fields[1], 10, 64)
			return kb
		}
	}
	return 0
}

// TestPreferOOMKillScoreAdj proves the workload's oom_score_adj is the
// test process's own plus the boost, clamped to the maximum.
func TestPreferOOMKillScoreAdj(t *testing.T) {
	raw, err := os.ReadFile("/proc/self/oom_score_adj")
	if err != nil {
		t.Skipf("cannot read own oom_score_adj: %v", err)
	}
	own, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse own oom_score_adj %q: %v", raw, err)
	}
	want := own + 100
	if want > 1000 {
		want = 1000
	}
	sup, _, _ := newRealScopeSupervisor(t, 300<<20, "")
	lease, err := sup.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	cmd := exec.Command("cat", "/proc/self/oom_score_adj")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := lease.Start(cmd); err != nil {
		lease.Finish(nil)
		t.Fatalf("start: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		lease.Finish(nil)
		t.Fatalf("wait: %v", err)
	}
	got, err := strconv.Atoi(strings.TrimSpace(out.String()))
	if err != nil {
		lease.Finish(nil)
		t.Fatalf("parse workload oom_score_adj %q: %v", out.String(), err)
	}
	if got != want {
		lease.Finish(nil)
		t.Fatalf("workload oom_score_adj = %d, want %d (own %d + 100, clamped 1000)", got, want, own)
	}
	lease.Finish(nil)
}

// TestSupervisorRealCloseReleasesInstanceSlice proves shutdown teardown
// against the real user manager: Close stops the instance slice — the
// still-running lease's process dies with it — and reverts it, dropping
// the runtime memory cap's drop-in.
func TestSupervisorRealCloseReleasesInstanceSlice(t *testing.T) {
	sup, _, instance := newRealScopeSupervisor(t, 300<<20, "")
	lease, err := sup.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command("sh", "-c", "echo $$ > \""+pidFile+"\"; exec sleep 300")
	if err := lease.Start(cmd); err != nil {
		lease.Finish(nil)
		t.Fatalf("start: %v", err)
	}
	// Wait until the payload has written its pid — the scope's start job
	// has run by then, so the process is truly inside the slice when
	// Close lands.
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, _ := os.ReadFile(pidFile)
		if len(bytes.TrimSpace(raw)) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("payload never started: no pid in %s", pidFile)
		}
		time.Sleep(20 * time.Millisecond)
	}
	sup.Close()
	// The instance slice is no longer active.
	out, _ := exec.Command("systemctl", "--user", "is-active", instance).CombinedOutput()
	if strings.TrimSpace(string(out)) == "active" {
		t.Fatalf("instance slice %s still active after Close: %s", instance, out)
	}
	// Its runtime memory cap's drop-in is gone.
	dropIn := filepath.Join(sup.backend.(scopeBackend).RuntimeDir(), "systemd", "user.control", instance+".d")
	if _, err := os.Stat(dropIn); !os.IsNotExist(err) {
		t.Fatalf("instance slice drop-in dir %s still present after Close (stat: %v)", dropIn, err)
	}
	// The still-running lease's process ended with the slice — Wait
	// reports the signal kill (systemd-run --scope execs the payload in
	// place, so the process is this test's direct child).
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	select {
	case err := <-waitDone:
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatalf("lease process exited without a signal: %v", err)
		}
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() {
			t.Fatalf("lease process ended without a signal kill: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("lease process still running 10s after Close")
	}
}

// TestArgvCarriesOOMPolicy proves the scope launch carries the right
// OOMPolicy for each domain value and no memory properties — the bound
// lives on the instance slice, not the scope.
func TestArgvCarriesOOMPolicy(t *testing.T) {
	b := systemdBackend{shared: "nswork-shared.slice", instance: "nswork-shared-test.slice"}
	for _, tc := range []struct {
		oom  dservice.WorkloadOOM
		want string
	}{
		{dservice.WorkloadEndsWhole, "OOMPolicy=kill"},
		{dservice.WorkloadSurvives, "OOMPolicy=continue"},
	} {
		argv := b.Argv("nswork-unit1-abcd", tc.oom, []string{"true"})
		joined := strings.Join(argv, " ")
		if !strings.Contains(joined, tc.want) {
			t.Fatalf("Argv(%s) = %q, want %s", tc.oom, joined, tc.want)
		}
		if strings.Contains(joined, "MemoryMax") || strings.Contains(joined, "MemorySwapMax") {
			t.Fatalf("Argv(%s) = %q carries a memory property — the cap lives on the instance slice", tc.oom, joined)
		}
		if !slices.Contains(argv, "--slice="+b.sliceName("nswork-unit1-abcd")) {
			t.Fatalf("Argv(%s) = %q missing the lease slice", tc.oom, joined)
		}
	}
}

// sigkillExitError runs a process that kills itself with SIGKILL and
// returns the *exec.ExitError cmd.Wait produced.
func sigkillExitError(t *testing.T) error {
	t.Helper()
	cmd := exec.Command("sh", "-c", "kill -9 $$")
	err := cmd.Run()
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		t.Fatalf("expected *exec.ExitError, got %v", err)
	}
	return exitErr
}

// TestSurvivesKillSeenByWatcherPlusSIGKILLIsNotLeaseKill: a kill the
// watcher already reported is not the lease's outcome — even when the
// main process later exits by SIGKILL, the count did not grow, so the
// SIGKILL was not the kernel's doing.
func TestSurvivesKillSeenByWatcherPlusSIGKILLIsNotLeaseKill(t *testing.T) {
	old := survivesPollInterval
	survivesPollInterval = 10 * time.Millisecond
	defer func() { survivesPollInterval = old }()
	b := &fakeBackend{
		cgroup: "/user.slice/x.slice",
		events: func() (uint64, uint64, error) { return 1, 0, nil },
	}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadSurvives)
	if err != nil {
		t.Fatal(err)
	}
	l.sliceReady = true
	l.startEventsWatch(b)
	deadline := time.Now().Add(2 * time.Second)
	for l.seenOOM.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if l.seenOOM.Load() != 1 {
		t.Fatal("watcher did not see the kill")
	}
	if l.Finish(sigkillExitError(t)) {
		t.Fatal("a kill the watcher already reported must not count as the lease's outcome")
	}
}

// TestSurvivesNewKillPlusSIGKILLIsLeaseKill: no watcher ran, so the kill
// Finish reads is new — and the main process's SIGKILL exit is the
// kernel's pick.
func TestSurvivesNewKillPlusSIGKILLIsLeaseKill(t *testing.T) {
	b := &fakeBackend{
		cgroup: "/user.slice/x.slice",
		events: func() (uint64, uint64, error) { return 1, 0, nil },
	}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadSurvives)
	if err != nil {
		t.Fatal(err)
	}
	l.sliceReady = true
	if !l.Finish(sigkillExitError(t)) {
		t.Fatal("a new kill plus a SIGKILL exit must report the lease kill")
	}
}

// TestSurvivesNewKillPlusNormalExitIsNotLeaseKill: a new kill the main
// process survived is a warning, not the lease's outcome.
func TestSurvivesNewKillPlusNormalExitIsNotLeaseKill(t *testing.T) {
	b := &fakeBackend{
		cgroup: "/user.slice/x.slice",
		events: func() (uint64, uint64, error) { return 1, 0, nil },
	}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadSurvives)
	if err != nil {
		t.Fatal(err)
	}
	l.sliceReady = true
	if l.Finish(nil) {
		t.Fatal("a new kill with a normal exit must not report the lease kill")
	}
}

// A command's own ${...} and $$ reach its shell untouched: newer systemd
// releases expand both in a scope's command line unless told not to.
func TestSupervisorRealScopeKeepsShellExpansions(t *testing.T) {
	sup, _, _ := newRealScopeSupervisor(t, 64<<20, "25%")
	lease, err := sup.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	var out bytes.Buffer
	cmd := exec.Command("/bin/sh", "-c", `p=dir/file; echo "${p%/*} ${p##*/} ${unset:-default}"; test "$$" -gt 0 && echo pid`)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := lease.Start(cmd); err != nil {
		lease.Finish(nil)
		t.Fatalf("start: %v", err)
	}
	err = cmd.Wait()
	lease.Finish(err)
	if err != nil {
		t.Fatalf("wait: %v (%s)", err, out.String())
	}
	if got, want := out.String(), "dir file default\npid\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

// The linux backend picks the host boundary by the manager rule — systemd
// scopes when a user manager answers, NusaShell's own cgroup tree when
// none does — and every later call goes to the backend it picked.
func TestLinuxBackendPicksByManagerRule(t *testing.T) {
	old := managerReachable
	defer func() { managerReachable = old }()
	for _, tc := range []struct {
		name      string
		reachable bool
	}{
		{"a user manager answers", true},
		{"no user manager", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			managerReachable = func() bool { return tc.reachable }
			sys := &fakeBackend{hostMem: 111}
			own := &fakeBackend{hostMem: 222}
			picked, other := sys, own
			if !tc.reachable {
				picked, other = own, sys
			}
			b := &linuxBackend{systemd: sys, own: own}
			if got := b.HostMemory(); got != picked.hostMem {
				t.Fatalf("HostMemory = %d, want the picked backend's %d", got, picked.hostMem)
			}
			if err := b.Probe(100); err != nil {
				t.Fatalf("Probe: %v", err)
			}
			if picked.probes != 1 || other.probes != 0 {
				t.Fatalf("probes = picked %d, other %d; want the picked backend probed once", picked.probes, other.probes)
			}
			b.Argv("nswork-1-a", dservice.WorkloadEndsWhole, []string{"true"})
			if len(picked.argvOOM) != 1 || len(other.argvOOM) != 0 {
				t.Fatalf("Argv reached picked %d times, other %d times", len(picked.argvOOM), len(other.argvOOM))
			}
		})
	}
}

// The own-cgroup backend launches through the workload-exec helper and
// injects no environment variable — the systemd runtime dir is not its
// business, and the scrubbed environment reaches the workload as it was.
func TestCgroupBackendArgvAndEnvironment(t *testing.T) {
	root := "/sys/fs/cgroup/x/" + "nusashellworkloads"
	b := &cgroupBackend{instance: "abc12345", leaseRoot: filepath.Join(root, "abc12345")}
	argv := b.Argv("nswork-1-a", dservice.WorkloadEndsWhole, []string{"sh", "-c", "true"})
	want := []string{"/proc/self/exe", "workload-exec", filepath.Join(b.leaseRoot, "nswork-1-a"), "--", "sh", "-c", "true"}
	if !slices.Equal(argv, want) {
		t.Fatalf("Argv = %q, want %q", argv, want)
	}
	if got := b.RuntimeDir(); got != "" {
		t.Fatalf("RuntimeDir = %q, want empty", got)
	}
	s := newTestSupervisor(t, b, 100, dservice.WorkloadHard)
	l, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Finish(nil)
	cmd := exec.Command("sh", "-c", "echo hi")
	cmd.Env = []string{"PATH=/usr/bin"}
	l.applyScope(cmd, b)
	if cmd.Path != "/proc/self/exe" {
		t.Fatalf("cmd.Path = %q, want the workload-exec helper", cmd.Path)
	}
	if len(cmd.Args) != 7 || cmd.Args[0] != "/proc/self/exe" || cmd.Args[1] != "workload-exec" ||
		cmd.Args[2] != filepath.Join(b.leaseRoot, l.unit) || cmd.Args[3] != "--" ||
		cmd.Args[4] != "sh" || cmd.Args[5] != "-c" || cmd.Args[6] != "echo hi" {
		t.Fatalf("wrapped argv = %q, want the helper, the lease cgroup and the command", cmd.Args)
	}
	if !slices.Equal(cmd.Env, []string{"PATH=/usr/bin"}) {
		t.Fatalf("own-cgroup env = %v, want the workload environment untouched", cmd.Env)
	}
}
