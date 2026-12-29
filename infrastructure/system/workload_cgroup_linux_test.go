//go:build linux

package system

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// TestMain makes the test binary double as `nusashell workload-exec`: the
// own-cgroup backend launches its helper through /proc/self/exe, which in
// a test is the test binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "workload-exec" {
		if err := RunWorkloadExec(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "nusashell workload-exec:", err)
			os.Exit(126)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// scratchCgroup builds a cgroup v2 tree under a temp dir: the unified
// mount's cgroup.controllers, and — unless self is the real root "/" — the
// directory this process's cgroup path names, with the control files the
// preflight and the setup read and write. It answers the WorkloadCgroup
// pointed at the tree and the tree's root.
func scratchCgroup(t *testing.T, self string) (WorkloadCgroup, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "cgroup")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(root, "cgroup.controllers"), "cpu memory pids\n")
	rel := strings.Trim(strings.TrimSpace(self), "/")
	base := root
	if rel != "" {
		base = filepath.Join(root, rel)
		if err := os.MkdirAll(base, 0o755); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(base, "cgroup.type"), "domain\n")
	}
	mustWrite(t, filepath.Join(base, "cgroup.controllers"), "cpu memory pids\n")
	mustWrite(t, filepath.Join(base, "cgroup.procs"), "")
	mustWrite(t, filepath.Join(base, "cgroup.subtree_control"), "")
	return WorkloadCgroup{cgroupRoot: root, selfCgroup: self}, root
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

// cgroupBase is the directory a scratchCgroup's self path names.
func cgroupBase(root, self string) string {
	return filepath.Join(root, strings.Trim(strings.TrimSpace(self), "/"))
}

func TestCgroupBaseDiscovery(t *testing.T) {
	t.Run("plain cgroup", func(t *testing.T) {
		w, root := scratchCgroup(t, "/app.slice/run-1.scope")
		got, err := w.base()
		if err != nil {
			t.Fatal(err)
		}
		if want := cgroupBase(root, "/app.slice/run-1.scope"); got != want {
			t.Fatalf("base = %s, want %s", got, want)
		}
	})
	t.Run("inside nusashellcore answers its parent", func(t *testing.T) {
		// A restarted server, or one whose parent was moved into the core
		// cgroup, sits in <base>/nusashellcore: the base is the parent.
		self := "/app.slice/run-1.scope/" + WorkloadCoreCgroup
		w, root := scratchCgroup(t, self)
		got, err := w.base()
		if err != nil {
			t.Fatal(err)
		}
		if want := cgroupBase(root, "/app.slice/run-1.scope"); got != want {
			t.Fatalf("base = %s, want %s", got, want)
		}
	})
	t.Run("the real root cgroup", func(t *testing.T) {
		w, root := scratchCgroup(t, "/")
		got, err := w.base()
		if err != nil {
			t.Fatal(err)
		}
		if got != root {
			t.Fatalf("base = %s, want the cgroup root %s", got, root)
		}
	})
	t.Run("a host without cgroup v2", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "cgroup")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		w := WorkloadCgroup{cgroupRoot: root, selfCgroup: "/x"}
		if _, err := w.base(); err == nil {
			t.Fatal("a tree without cgroup.controllers must be unusable")
		}
	})
	t.Run("a process cgroup that does not exist", func(t *testing.T) {
		w, _ := scratchCgroup(t, "/app.slice/run-1.scope")
		w.selfCgroup = "/app.slice/gone.scope"
		if _, err := w.base(); err == nil {
			t.Fatal("a missing process cgroup must be an error")
		}
	})
}

func TestCgroupPreflight(t *testing.T) {
	t.Run("a delegated tree passes", func(t *testing.T) {
		w, _ := scratchCgroup(t, "/app.slice/run-1.scope")
		if err := w.Preflight(); err != nil {
			t.Fatalf("Preflight = %v, want nil", err)
		}
	})
	t.Run("the real root needs no type file", func(t *testing.T) {
		w, _ := scratchCgroup(t, "/")
		if err := w.Preflight(); err != nil {
			t.Fatalf("the real root cgroup has no cgroup.type and is exempt: %v", err)
		}
	})
	t.Run("a threaded cgroup", func(t *testing.T) {
		w, _ := scratchCgroup(t, "/app.slice/run-1.scope")
		mustWrite(t, filepath.Join(cgroupBase(w.cgroupRoot, w.selfCgroup), "cgroup.type"), "threaded\n")
		if err := w.Preflight(); err == nil || !strings.Contains(err.Error(), "threaded") {
			t.Fatalf("Preflight = %v, want a threaded refusal", err)
		}
	})
	t.Run("cpu controller missing", func(t *testing.T) {
		w, _ := scratchCgroup(t, "/app.slice/run-1.scope")
		mustWrite(t, filepath.Join(cgroupBase(w.cgroupRoot, w.selfCgroup), "cgroup.controllers"), "memory pids\n")
		if err := w.Preflight(); err == nil || !strings.Contains(err.Error(), "cpu") {
			t.Fatalf("Preflight = %v, want a missing cpu controller", err)
		}
	})
	t.Run("memory controller missing", func(t *testing.T) {
		w, _ := scratchCgroup(t, "/app.slice/run-1.scope")
		mustWrite(t, filepath.Join(cgroupBase(w.cgroupRoot, w.selfCgroup), "cgroup.controllers"), "cpu pids\n")
		if err := w.Preflight(); err == nil || !strings.Contains(err.Error(), "memory") {
			t.Fatalf("Preflight = %v, want a missing memory controller", err)
		}
	})
	t.Run("systemd booted without a delegate mark", func(t *testing.T) {
		w, _ := scratchCgroup(t, "/app.slice/run-1.scope")
		w.systemdBooted = true
		if err := w.Preflight(); err == nil || !strings.Contains(err.Error(), "delegate") {
			t.Fatalf("Preflight = %v, want a missing delegate mark refusal", err)
		}
		base := cgroupBase(w.cgroupRoot, w.selfCgroup)
		if err := unix.Setxattr(base, "user.delegate", []byte("1"), 0); err != nil {
			if errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) {
				t.Skipf("this filesystem does not carry user xattrs: %v", err)
			}
			t.Fatalf("set user.delegate: %v", err)
		}
		if err := w.Preflight(); err != nil {
			t.Fatalf("Preflight = %v, want nil with the delegate mark", err)
		}
	})
	t.Run("a directory the process cannot write", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes any cgroup directory")
		}
		w, _ := scratchCgroup(t, "/app.slice/run-1.scope")
		base := cgroupBase(w.cgroupRoot, w.selfCgroup)
		if err := os.Chmod(base, 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(base, 0o755)
		if err := w.Preflight(); err == nil {
			t.Fatal("an unwritable cgroup directory must refuse")
		}
	})
	t.Run("control files the process cannot write", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes any cgroup file")
		}
		for _, name := range []string{"cgroup.procs", "cgroup.subtree_control"} {
			t.Run(name, func(t *testing.T) {
				w, _ := scratchCgroup(t, "/app.slice/run-1.scope")
				path := filepath.Join(cgroupBase(w.cgroupRoot, w.selfCgroup), name)
				if err := os.Chmod(path, 0o444); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(path, 0o644)
				if err := w.Preflight(); err == nil || !strings.Contains(err.Error(), name) {
					t.Fatalf("Preflight = %v, want %s refused", err, name)
				}
			})
		}
	})
}

// The CPU budget the workloads share is half the CPUs the tree really
// grants: an ancestor's cpu.max bounds the machine count, a fraction is
// kept, and "max" means no limit at all.
func TestCgroupUsableCPUsAndQuotaLine(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ancestors map[string]string // cpu.max content by path under the root ("" = the root)
		limit     float64           // the quota fraction the smallest limit allows
	}{
		{"no quota anywhere", map[string]string{"": "max 100000"}, math.Inf(1)},
		{"an ancestor's quota", map[string]string{"": "max 100000", "app.slice": "150000 100000"}, 1.5},
		{"the smallest limit wins", map[string]string{"": "400000 100000", "app.slice": "200000 100000"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			self := "/app.slice/run-1.scope"
			w, root := scratchCgroup(t, self)
			for rel, content := range tc.ancestors {
				mustWrite(t, filepath.Join(root, rel, "cpu.max"), content+"\n")
			}
			base := cgroupBase(root, self)
			want := math.Min(float64(runtime.NumCPU()), tc.limit)
			if got := w.usableCPUs(base); math.Abs(got-want) > 1e-9 {
				t.Fatalf("usableCPUs = %v, want %v", got, want)
			}
			wantQuota := int64(math.Round(want / 2 * 100000))
			if wantQuota < 1000 {
				wantQuota = 1000
			}
			if got, wantLine := w.cpuMaxLine(base), strconv.FormatInt(wantQuota, 10)+" 100000"; got != wantLine {
				t.Fatalf("cpuMaxLine = %q, want %q", got, wantLine)
			}
		})
	}
	t.Run("fractional CPU budget keeps half of one", func(t *testing.T) {
		// 3 CPUs granted: half is 1.5 → quota 150000, whatever the machine.
		if runtime.NumCPU() < 3 {
			t.Skip("needs a machine with at least 3 CPUs")
		}
		w, root := scratchCgroup(t, "/app.slice/run-1.scope")
		mustWrite(t, filepath.Join(root, "cpu.max"), "300000 100000\n")
		if got := w.cpuMaxLine(cgroupBase(root, "/app.slice/run-1.scope")); got != "150000 100000" {
			t.Fatalf("cpuMaxLine = %q, want half of 3 CPUs as 150000 100000", got)
		}
	})
}

// The automatic memory cap's base is the smallest numeric memory.max
// above the process, never larger than MemTotal.
func TestCgroupMemoryBase(t *testing.T) {
	if total := HostMemoryBytes(); total > 0 && total < 4<<30 {
		t.Skipf("host memory %d is too small for this fixture", total)
	}
	self := "/app.slice/run-1.scope"
	w, root := scratchCgroup(t, self)
	mustWrite(t, filepath.Join(root, "memory.max"), "max\n")
	mustWrite(t, filepath.Join(root, "app.slice", "memory.max"), strconv.FormatInt(4<<30, 10)+"\n")
	mustWrite(t, filepath.Join(cgroupBase(root, self), "memory.max"), strconv.FormatInt(1<<30, 10)+"\n")
	if got := w.MemoryBase(); got != 1<<30 {
		t.Fatalf("MemoryBase = %d, want the smallest limit %d", got, 1<<30)
	}
	// "max" above leaves the base's own limit as the smallest.
	mustWrite(t, filepath.Join(root, "app.slice", "memory.max"), "max\n")
	mustWrite(t, filepath.Join(cgroupBase(root, self), "memory.max"), strconv.FormatInt(512<<20, 10)+"\n")
	if got := w.MemoryBase(); got != 512<<20 {
		t.Fatalf("MemoryBase = %d, want %d", got, 512<<20)
	}
}

func TestCgroupLeasePolicyFiles(t *testing.T) {
	w, _ := scratchCgroup(t, "/app.slice/run-1.scope")
	// A cgroup's files are the kernel's: they exist before a write and
	// keep their mode. The scratch tree plants them the same way.
	leaseDir := func(t *testing.T) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "lease")
		mustWrite(t, filepath.Join(dir, "memory.swap.max"), "")
		mustWrite(t, filepath.Join(dir, "memory.oom.group"), "")
		return dir
	}
	t.Run("ends whole", func(t *testing.T) {
		dir := leaseDir(t)
		if err := w.EnsureLease(dir, dservice.WorkloadEndsWhole); err != nil {
			t.Fatal(err)
		}
		if got := mustRead(t, filepath.Join(dir, "memory.swap.max")); got != "0" {
			t.Fatalf("memory.swap.max = %q, want swap disabled", got)
		}
		if got := mustRead(t, filepath.Join(dir, "memory.oom.group")); got != "1" {
			t.Fatalf("memory.oom.group = %q, want the whole group ended", got)
		}
		if err := w.AllowLeaseSwap(dir); err != nil {
			t.Fatal(err)
		}
		if got := mustRead(t, filepath.Join(dir, "memory.swap.max")); got != "max" {
			t.Fatalf("memory.swap.max after the lift = %q, want max", got)
		}
	})
	t.Run("survives", func(t *testing.T) {
		dir := leaseDir(t)
		if err := w.EnsureLease(dir, dservice.WorkloadSurvives); err != nil {
			t.Fatal(err)
		}
		if got := mustRead(t, filepath.Join(dir, "memory.oom.group")); got != "0" {
			t.Fatalf("memory.oom.group = %q, want only the picked process ended", got)
		}
	})
	t.Run("a kernel without a swap file", func(t *testing.T) {
		// A path whose parent is missing answers ENOENT — what a kernel
		// without swap accounting answers for memory.swap.max, ignored by
		// design: nothing can swap there anyway.
		if err := writeIfPresent(filepath.Join(t.TempDir(), "absent", "memory.swap.max"), "max"); err != nil {
			t.Fatalf("a missing swap file must be ignored: %v", err)
		}
	})
}

// evacuate empties the base into the core cgroup; a pid 0 in the file is
// not a process — the file is not what we think — and a source that never
// empties ends the move in a bounded error rather than a spin.
func TestCgroupEvacuate(t *testing.T) {
	scratch := func(t *testing.T, pids string) (src, dst string) {
		t.Helper()
		dir := t.TempDir()
		src, dst = filepath.Join(dir, "base"), filepath.Join(dir, "core")
		mustWrite(t, filepath.Join(src, "cgroup.procs"), pids)
		mustWrite(t, filepath.Join(dst, "cgroup.procs"), "")
		return src, dst
	}
	t.Run("an empty base is done", func(t *testing.T) {
		src, dst := scratch(t, "")
		if err := evacuate(src, dst); err != nil {
			t.Fatalf("evacuate = %v", err)
		}
	})
	t.Run("pid 0 is refused", func(t *testing.T) {
		src, dst := scratch(t, "0\n")
		if err := evacuate(src, dst); err == nil || !strings.Contains(err.Error(), "pid 0") {
			t.Fatalf("evacuate = %v, want a pid 0 refusal", err)
		}
	})
	t.Run("a source that never empties ends the move", func(t *testing.T) {
		src, dst := scratch(t, "12345\n")
		if err := evacuate(src, dst); err == nil || !strings.Contains(err.Error(), "still has processes") {
			t.Fatalf("evacuate = %v, want a bounded refusal", err)
		}
	})
}

// A lease's cgroup tree goes depth-first, nested cgroups a command made
// included, and a tree already gone is success. A scratch tree cannot
// carry kernel-provided files and still be rmdir-able, so the full
// StopLease/Release against real cgroupfs is the real-kernel test's job;
// here the pieces and the shared-directory rules are pinned.
func TestCgroupRemoveTree(t *testing.T) {
	t.Run("removes nested cgroups depth-first", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "lease")
		nested := filepath.Join(dir, "nested", "deeper")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := removeCgroupTree(dir); err != nil {
			t.Fatalf("removeCgroupTree = %v", err)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still exists: %v", dir, err)
		}
	})
	t.Run("a lease already gone", func(t *testing.T) {
		if err := removeCgroupTree(filepath.Join(t.TempDir(), "gone")); err != nil {
			t.Fatalf("a gone tree is success: %v", err)
		}
	})
}

// killCgroupTree kills through cgroup.kill where the kernel has it, and
// falls back to signalling the listed pids where it does not.
func TestCgroupKillTree(t *testing.T) {
	t.Run("cgroup.kill takes the whole subtree", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "lease")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		// /dev/null stands in for the kernel file: the write succeeds and
		// leaves nothing behind.
		if err := os.Symlink("/dev/null", filepath.Join(dir, "cgroup.kill")); err != nil {
			t.Fatal(err)
		}
		if err := killCgroupTree(dir); err != nil {
			t.Fatalf("killCgroupTree = %v", err)
		}
	})
	t.Run("a kernel without cgroup.kill signals the listed pids", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "lease")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		// A dangling cgroup.kill answers ENOENT — the old kernel — and an
		// empty cgroup.procs ends the SIGKILL walk at once.
		if err := os.Symlink(filepath.Join(t.TempDir(), "absent"), filepath.Join(dir, "cgroup.kill")); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{filepath.Join(dir, "cgroup.procs"), filepath.Join(dir, "nested", "cgroup.procs")} {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/dev/null", path); err != nil {
				t.Fatal(err)
			}
		}
		if err := killCgroupTree(dir); err != nil {
			t.Fatalf("killCgroupTree = %v", err)
		}
	})
	t.Run("a lease already gone", func(t *testing.T) {
		if err := killCgroupTree(filepath.Join(t.TempDir(), "gone")); err != nil {
			t.Fatalf("a gone lease is success: %v", err)
		}
	})
}

// Release leaves the sibling instances, the core cgroup and the base's
// settings alone, and removes the shared workloads cgroup only when
// nothing else holds it.
func TestCgroupRelease(t *testing.T) {
	layout := func(t *testing.T, sibling bool) (WorkloadCgroup, string, string) {
		t.Helper()
		w, root := scratchCgroup(t, "/app.slice/run-1.scope")
		base := cgroupBase(root, "/app.slice/run-1.scope")
		if err := os.MkdirAll(filepath.Join(base, WorkloadCoreCgroup), 0o755); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(base, "cgroup.subtree_control"), "cpu memory\n")
		workloads := filepath.Join(base, workloadsCgroup)
		if err := os.MkdirAll(workloads, 0o755); err != nil {
			t.Fatal(err)
		}
		if sibling {
			if err := os.MkdirAll(filepath.Join(workloads, "sibling"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return w, base, workloads
	}
	t.Run("the empty shared cgroup goes and the core and base settings stay", func(t *testing.T) {
		w, base, workloads := layout(t, false)
		if err := w.Release("ours"); err != nil {
			t.Fatalf("Release = %v", err)
		}
		if _, err := os.Stat(workloads); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the empty shared workloads cgroup still exists: %v", err)
		}
		if _, err := os.Stat(filepath.Join(base, WorkloadCoreCgroup)); err != nil {
			t.Fatalf("the core cgroup must stay: %v", err)
		}
		if got := mustRead(t, filepath.Join(base, "cgroup.subtree_control")); got != "cpu memory" {
			t.Fatalf("the base's controllers were changed to %q", got)
		}
	})
	t.Run("a sibling instance keeps the shared cgroup", func(t *testing.T) {
		w, _, workloads := layout(t, true)
		if err := w.Release("ours"); err != nil {
			t.Fatalf("Release = %v", err)
		}
		if _, err := os.Stat(filepath.Join(workloads, "sibling")); err != nil {
			t.Fatalf("a sibling instance's cgroup must stay: %v", err)
		}
	})
}

func TestCgroupPathAndEvents(t *testing.T) {
	w, root := scratchCgroup(t, "/app.slice/run-1.scope")
	dir := filepath.Join(cgroupBase(root, "/app.slice/run-1.scope"), workloadsCgroup, "inst", "unit")
	mustWrite(t, filepath.Join(dir, "memory.events"), "low 0\nhigh 0\noom_kill 2\noom_group_kill 1\n")
	path, err := w.CgroupPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/app.slice/run-1.scope/" + workloadsCgroup + "/inst/unit"; path != want {
		t.Fatalf("CgroupPath = %q, want %q", path, want)
	}
	if _, err := w.CgroupPath(t.TempDir()); err == nil {
		t.Fatal("a directory outside the cgroup root has no cgroup path")
	}
	oom, group, err := w.Events(path)
	if err != nil {
		t.Fatal(err)
	}
	if oom != 2 || group != 1 {
		t.Fatalf("Events = (%d, %d), want (2, 1)", oom, group)
	}
}

// The diagnosis an own-cgroup refusal carries: the container's cgroup
// setup in a container, the bare host's missing boundary elsewhere, and
// an unnamed error for anything NusaShell's own logic rejected. Only a
// permission or a read-only cgroupfs is the host's cgroup setup
// refusing — a later ENOENT (no /bin/sh) or EBUSY stays "other" with its
// own text.
func TestCgroupBlockDiagnosis(t *testing.T) {
	container := workloadHostFacts{username: "nsaudit", container: true}
	bare := workloadHostFacts{username: "nsaudit"}
	unusable := cgroupUnusable{err: errors.New("cgroup.procs is not writable: permission denied")}
	if got := container.cgroupBlock(unusable); got == nil || got.Code != dservice.WorkloadBlockContainerCgroup {
		t.Fatalf("container block = %+v, want container_cgroup", got)
	}
	if got := bare.cgroupBlock(unusable); got == nil || got.Code != dservice.WorkloadBlockNoUserManager || got.Note != "" {
		t.Fatalf("bare-host block = %+v, want no_user_manager with no note", got)
	}
	for _, err := range []error{syscall.EACCES, syscall.EPERM, syscall.EROFS, os.ErrPermission} {
		if got := container.cgroupBlock(err); got == nil || got.Code != dservice.WorkloadBlockContainerCgroup {
			t.Fatalf("%v must classify as the container's cgroup setup, got %+v", err, got)
		}
	}
	for _, err := range []error{
		syscall.ENOENT,
		os.ErrNotExist,
		syscall.EBUSY,
		fmt.Errorf("probe launch: %w", syscall.ENOENT),
		fmt.Errorf("enable controllers: %w", syscall.EBUSY),
		errors.New(`cpu.max reads "1000 100000" after writing "50000 100000": the CPU limit is not enforced`),
	} {
		if got := container.cgroupBlock(err); got != nil {
			t.Fatalf("%v must stay an unnamed error (other), got %+v", err, got)
		}
	}
	if container.cgroupBlock(nil) != nil {
		t.Fatal("no error carries no diagnosis")
	}
}

// The workload-exec argv is spelled out once: the helper, its subcommand,
// one cgroup directory and the command after a -- separator.
func TestWorkloadExecArgv(t *testing.T) {
	got := WorkloadExecArgv("/sys/fs/cgroup/x/lease", []string{"sh", "-c", "true"})
	want := []string{"/proc/self/exe", "workload-exec", "/sys/fs/cgroup/x/lease", "--", "sh", "-c", "true"}
	if strings.Join(got, " ") != strings.Join(want, " ") || len(got) != len(want) {
		t.Fatalf("WorkloadExecArgv = %q, want %q", got, want)
	}
}

// workload-exec joins the lease's cgroup and replaces itself with argv,
// keeping the command and its output untouched.
func TestRunWorkloadExec(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lease")
	// The kernel's cgroup.procs exists before the write and keeps its
	// mode; the scratch tree plants it the same way.
	mustWrite(t, filepath.Join(dir, "cgroup.procs"), "")
	cmd := exec.Command(os.Args[0], "workload-exec", dir, "--", "/bin/sh", "-c", "echo exec-ok")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("workload-exec: %v (%s)", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "exec-ok" {
		t.Fatalf("output = %q, want exec-ok", got)
	}
	if got := mustRead(t, filepath.Join(dir, "cgroup.procs")); got != "0" {
		t.Fatalf("cgroup.procs = %q, want the writer's 0", got)
	}
}

func TestRunWorkloadExecRefusals(t *testing.T) {
	if err := RunWorkloadExec(nil); err == nil {
		t.Fatal("no arguments must refuse")
	}
	if err := RunWorkloadExec([]string{"/tmp/nswork-x"}); err == nil {
		t.Fatal("no command must refuse")
	}
	if err := RunWorkloadExec([]string{filepath.Join(t.TempDir(), "missing"), "--", "true"}); err == nil {
		t.Fatal("a lease cgroup that cannot be joined must refuse")
	}
	if err := RunWorkloadExec([]string{t.TempDir(), "--", "no-such-binary-nswork"}); err == nil {
		t.Fatal("an unknown command must refuse")
	}
}

// TestWorkloadCgroupRealSetup drives the own-cgroup backend against the
// host's real cgroupfs. It is opt-in — NSWORK_REAL_CGROUP=1 — and skips
// unless the preflight already passes: run it inside a delegated cgroup
// (a `systemd-run --user --scope -p Delegate=yes` unit carrying the
// user.delegate mark, or a container that allows cgroup writes).
func TestWorkloadCgroupRealSetup(t *testing.T) {
	if os.Getenv("NSWORK_REAL_CGROUP") == "" {
		t.Skip("set NSWORK_REAL_CGROUP=1 inside a delegated cgroup to run the real cgroup test")
	}
	wc := NewWorkloadCgroup()
	if err := wc.Preflight(); err != nil {
		t.Skipf("own-cgroup preflight does not pass here: %v", err)
	}
	instance := "nsworktest" + randHex(4)
	const memoryMax = 128 << 20
	if err := wc.Setup(instance, memoryMax); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(func() { _ = wc.Release(instance) })
	leaseRoot, err := wc.LeaseRoot(instance)
	if err != nil {
		t.Fatal(err)
	}
	base, err := wc.base()
	if err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, filepath.Join(leaseRoot, "memory.max")); got != strconv.Itoa(memoryMax) {
		t.Fatalf("instance memory.max = %q, want %d", got, memoryMax)
	}
	if got, want := mustRead(t, filepath.Join(base, workloadsCgroup, "cpu.max")), wc.cpuMaxLine(base); got != want {
		t.Fatalf("workloads cpu.max = %q, want %q", got, want)
	}
	entries, err := os.ReadDir(leaseRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "nswork-probe-") {
			t.Fatalf("the probe lease %s was left behind", e.Name())
		}
	}
	if err := wc.Release(instance); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, err := os.Stat(leaseRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("instance cgroup still present after Release: %v", err)
	}
}

// On a machine OpenRC booted only the cgroup it gave the NusaShell service
// may be the base: every other one is OpenRC's — openrc.sshd holds sshd and
// the login shells it starts, openrc.<other> another service, and the root
// and /openrc are OpenRC's own.
func TestCgroupOpenrcBaseRule(t *testing.T) {
	for _, tc := range []struct {
		name string
		self string
	}{
		{"the NusaShell service cgroup", "/openrc.nusashell"},
		{"inside the service's core cgroup", "/openrc.nusashell/" + WorkloadCoreCgroup},
		{"another service's cgroup (sshd)", "/openrc.sshd"},
		{"the /openrc parent", "/openrc"},
		{"the real root cgroup", "/"},
	} {
		for _, booted := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, openrcBooted=%v", tc.name, booted), func(t *testing.T) {
				w, root := scratchCgroup(t, tc.self)
				if strings.HasSuffix(tc.self, "/"+WorkloadCoreCgroup) {
					// the core leaf's parent is the base: give it the files too
					baseDir := filepath.Join(root, "openrc.nusashell")
					for name, content := range map[string]string{
						"cgroup.type":            "domain\n",
						"cgroup.controllers":     "cpu memory pids\n",
						"cgroup.procs":           "",
						"cgroup.subtree_control": "",
					} {
						mustWrite(t, filepath.Join(baseDir, name), content)
					}
				}
				w.openrcBooted = booted
				err := w.Preflight()
				base, baseErr := w.base()
				if baseErr != nil {
					t.Fatal(baseErr)
				}
				if booted && !openrcCgroupAllowed(basePath(tc.self)) {
					want := "OpenRC owns cgroup " + base + ", and only its NusaShell service may be used"
					if err == nil || err.Error() != want {
						t.Fatalf("Preflight = %v, want %q", err, want)
					}
					return
				}
				if err != nil {
					t.Fatalf("Preflight = %v, want nil", err)
				}
			})
		}
	}
}

// TestSetupRefusesInsideItsOwnProbe: a binary without the workload-exec
// command runs its own main as the probe. It must stop there, before it
// creates a cgroup or launches itself again.
func TestSetupRefusesInsideItsOwnProbe(t *testing.T) {
	t.Setenv(probeEnv, "1")
	root := t.TempDir()
	w := WorkloadCgroup{cgroupRoot: root, selfCgroup: "/"}
	err := w.Setup("inst", 1<<30)
	if err == nil || !strings.Contains(err.Error(), "does not handle workload-exec") {
		t.Fatalf("Setup = %v, want the workload-exec refusal", err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Fatalf("Setup created %v before refusing", entries)
	}
}
