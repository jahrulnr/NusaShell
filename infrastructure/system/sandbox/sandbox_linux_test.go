package sandbox

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// TestMain makes the test binary double as the sandbox's `self`: a
// `sandbox-exec` first argument runs Main, and SANDBOX_TEST_HELPER=dial:<addr>
// makes it dial TCP and report the verdict through its exit code.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "sandbox-exec" {
		args := os.Args[2:]
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		if err := Main(args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(126)
		}
		os.Exit(0)
	}
	if h := os.Getenv("SANDBOX_TEST_HELPER"); strings.HasPrefix(h, "dial:") {
		conn, err := net.DialTimeout("tcp", strings.TrimPrefix(h, "dial:"), 3*time.Second)
		if err != nil {
			os.Exit(3)
		}
		conn.Close()
		os.Exit(0)
	}
	if os.Getenv("SANDBOX_TEST_HELPER") == "selfproc" {
		if _, err := os.ReadFile("/proc/self/status"); err != nil {
			os.Exit(3)
		}
		os.Exit(0)
	}
	if h := os.Getenv("SANDBOX_TEST_HELPER"); h != "" {
		os.Exit(probeHelper(h))
	}
	os.Exit(m.Run())
}

// probeHelper runs one confined-probe mode inside the sandbox-exec'd test
// binary and returns its exit code: 0 = the operation behaved as the
// sandbox intends, 3 = it was denied, 4 = it failed in an unexpected way.
func probeHelper(h string) int {
	switch {
	case strings.HasPrefix(h, "dialunix:"):
		return probeDialUnix(strings.TrimPrefix(h, "dialunix:"))
	case h == "socketpair":
		return probeSocketpair()
	case h == "pipe":
		return probePipe()
	case h == "spawnself":
		return probeSpawnSelf()
	case h == "iouring":
		return probeIOUring()
	case h == "x32getpid":
		return probeX32Getpid()
	case strings.HasPrefix(h, "kill0:"):
		return probeKill0(strings.TrimPrefix(h, "kill0:"))
	case strings.HasPrefix(h, "dns:"):
		return probeDNS(strings.TrimPrefix(h, "dns:"))
	}
	return 4
}

// probeDialUnix dials a pathname ("/x/y.sock") or abstract ("@name") Unix
// socket. The seccomp filter stops socket(AF_UNIX) itself, so the dial
// fails EACCES before connect(2) runs.
func probeDialUnix(addr string) int {
	conn, err := net.DialTimeout("unix", addr, 3*time.Second)
	if err == nil {
		conn.Close()
		return 0
	}
	if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) {
		return 3
	}
	return 4
}

func probeSocketpair() int {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return 4
	}
	unix.Close(fds[0])
	unix.Close(fds[1])
	return 0
}

func probePipe() int {
	r, w, err := os.Pipe()
	if err != nil {
		return 4
	}
	r.Close()
	w.Close()
	return 0
}

func probeSpawnSelf() int {
	self, err := os.Executable()
	if err != nil {
		return 4
	}
	cmd := exec.Command(self)
	cmd.Env = []string{"SANDBOX_TEST_HELPER=pipe"}
	if err := cmd.Run(); err != nil {
		return 4
	}
	return 0
}

func probeIOUring() int {
	var params [256]byte
	_, _, errno := unix.Syscall(unix.SYS_IO_URING_SETUP, 8,
		uintptr(unsafe.Pointer(&params[0])), 0)
	if errno == unix.ENOSYS {
		return 0
	}
	return 4
}

// probeX32Getpid invokes getpid through the x32 table (amd64 only): the
// syscall number carries __X32_SYSCALL_BIT, which the filter refuses.
func probeX32Getpid() int {
	if runtime.GOARCH != "amd64" {
		return 4
	}
	_, _, errno := unix.Syscall(unix.SYS_GETPID|0x40000000, 0, 0, 0)
	if errno == unix.EPERM {
		return 0
	}
	return 4
}

func probeKill0(pid string) int {
	n, err := strconv.Atoi(pid)
	if err != nil {
		return 4
	}
	err = unix.Kill(n, 0)
	if err == nil {
		return 0
	}
	if errors.Is(err, unix.EPERM) {
		return 3
	}
	return 4
}

func probeDNS(name string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := net.DefaultResolver.LookupHost(ctx, name); err != nil {
		return 4
	}
	return 0
}

func requireAvailable(t *testing.T) {
	t.Helper()
	if caps := Probe(); !caps.Available {
		t.Skipf("sandbox unavailable on this host: %s", caps.Reason)
	}
}

// testPolicy is the smallest policy that confines: the stage directory
// read-write, the test binary's directory read-only so the child can exec
// itself, and the given extra read-only paths.
func testPolicy(t *testing.T, stage string, extraRO ...string) Policy {
	t.Helper()
	binDir, err := filepath.Abs(filepath.Dir(os.Args[0]))
	if err != nil {
		t.Fatal(err)
	}
	ro := append([]string{binDir}, extraRO...)
	return Policy{ReadOnly: ro, ReadWrite: []string{stage}}
}

// runSandboxed runs name with args under policy and returns the combined
// output and exit error.
func runSandboxed(t *testing.T, policy Policy, name string, args ...string) (string, error) {
	t.Helper()
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := Command(t.Context(), self, policy, name, args...)
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestProbeOnThisHost(t *testing.T) {
	caps := Probe()
	if !caps.Available {
		t.Skipf("sandbox unavailable on this host: %s", caps.Reason)
	}
	if caps.Backend != "landlock" {
		t.Errorf("backend = %q, want landlock", caps.Backend)
	}
	if caps.ABI < 4 {
		t.Errorf("ABI = %d, want >= 4 on this host", caps.ABI)
	}
	if !caps.NetworkConfined {
		t.Error("NetworkConfined = false, want true on this host")
	}
}

func TestSandboxDeniesReadsOutsideThePolicy(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	secretDir := t.TempDir()
	secret := filepath.Join(secretDir, "secret.txt")
	if err := os.WriteFile(secret, []byte("s3cr3t"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := runSandboxed(t, testPolicy(t, stage), "cat", secret)
	if err == nil {
		t.Fatalf("cat %s succeeded under the sandbox: %q", secret, out)
	}
	if !strings.Contains(out, "Permission denied") {
		t.Fatalf("stderr = %q, want a permission denial", out)
	}
}

func TestSandboxHidesOtherProcessesProc(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	parentProc := fmt.Sprintf("/proc/%d", os.Getpid())
	out, err := runSandboxed(t, testPolicy(t, stage), "cat", parentProc+"/environ")
	if err == nil {
		t.Fatalf("cat %s/environ succeeded under the sandbox: %q", parentProc, out)
	}
	if !strings.Contains(out, "Permission denied") {
		t.Fatalf("stderr = %q, want a permission denial", out)
	}
	if out, err := runSandboxed(t, testPolicy(t, stage), "cat", "/proc/cpuinfo"); err != nil {
		t.Fatalf("cat /proc/cpuinfo failed under the sandbox: %v (%s)", err, out)
	}
}

func TestSandboxKeepsItsOwnProc(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	policy := testPolicy(t, stage)
	policy.Env = []string{"SANDBOX_TEST_HELPER=selfproc"}
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := Command(t.Context(), self, policy, self)
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("the confined command could not read its own /proc/self/status: %v", err)
	}
}

func TestSandboxConfinesWritesToTheReadWriteDirs(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	other := t.TempDir()
	policy := testPolicy(t, stage)
	outPath := filepath.Join(stage, "out.txt")
	if out, err := runSandboxed(t, policy, "sh", "-c", "echo hi > "+outPath); err != nil {
		t.Fatalf("write inside the stage failed: %v (%s)", err, out)
	}
	if raw, err := os.ReadFile(outPath); err != nil || string(raw) != "hi\n" {
		t.Fatalf("stage file = %q, %v", raw, err)
	}
	escape := filepath.Join(other, "x")
	out, err := runSandboxed(t, policy, "sh", "-c", "echo x > "+escape+" 2>&1 || true")
	if err != nil {
		t.Fatalf("the escape probe itself failed: %v (%s)", err, out)
	}
	if _, statErr := os.Stat(escape); !os.IsNotExist(statErr) {
		t.Fatalf("the sandboxed write reached %s: %v", escape, statErr)
	}
}

func TestSandboxBuildsAMinimalEnvironment(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	t.Setenv("FAKE_API_KEY", "xyz")
	policy := testPolicy(t, stage)
	policy.Env = []string{"FOO=bar"}
	out, err := runSandboxed(t, policy, "env")
	if err != nil {
		t.Fatalf("env failed: %v (%s)", err, out)
	}
	for _, banned := range []string{"FAKE_API_KEY", PolicyEnv} {
		if strings.Contains(out, banned+"=") {
			t.Errorf("the child environment carries %s:\n%s", banned, out)
		}
	}
	for _, want := range []string{"FOO=bar", "HOME=" + filepath.Join(stage, "home"), "TMPDIR=" + filepath.Join(stage, "tmp")} {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("the child environment lacks %q:\n%s", want, out)
		}
	}
	for _, dir := range []string{"home", "tmp"} {
		info, err := os.Stat(filepath.Join(stage, dir))
		if err != nil || !info.IsDir() {
			t.Errorf("%s under the stage: %v", dir, err)
		}
	}
}

func TestSandboxPrependsPolicyPath(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	dirA := t.TempDir()
	policy := testPolicy(t, stage)
	policy.Path = []string{dirA}
	out, err := runSandboxed(t, policy, "sh", "-c", `printf %s "$PATH"`)
	if err != nil {
		t.Fatalf("the confined command failed: %v (%s)", err, out)
	}
	if !strings.HasPrefix(out, dirA+string(os.PathListSeparator)) {
		t.Fatalf("child PATH = %q, want it to start with %s", out, dirA)
	}
	if server := os.Getenv("PATH"); server != "" && !strings.Contains(out, server) {
		t.Fatalf("child PATH = %q, want the server PATH %q after %s", out, server, dirA)
	}
}

func TestCanRead(t *testing.T) {
	if !CanRead(t.TempDir()) {
		t.Error("CanRead of an existing directory = false, want true")
	}
	if CanRead(filepath.Join(t.TempDir(), "missing")) {
		t.Error("CanRead of a missing path = true, want false")
	}
}

func TestSandboxConfinesTCPConnectByPort(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	dial := func(connect []int) error {
		policy := testPolicy(t, stage)
		policy.Env = []string{"SANDBOX_TEST_HELPER=dial:127.0.0.1:" + fmt.Sprint(port)}
		policy.ConnectPorts = connect
		cmd, err := Command(t.Context(), self, policy, self)
		if err != nil {
			t.Fatalf("Command: %v", err)
		}
		return cmd.Run()
	}
	// The listener's port is not in the default allow-list (80/443): denied.
	if err := dial(nil); err == nil {
		t.Fatal("a dial to a non-allow-listed port succeeded")
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 3 {
		t.Fatalf("denied dial exited %v, want exit 3", err)
	}
	// Allow-listed: the helper connects and exits 0.
	if err := dial([]int{port}); err != nil {
		t.Fatalf("an allow-listed dial failed: %v", err)
	}
}

func TestCommandValidatesThePolicy(t *testing.T) {
	stage := t.TempDir()
	self := os.Args[0]
	for _, c := range []struct {
		name   string
		policy Policy
	}{
		{"a relative read-only path", Policy{ReadOnly: []string{"rel/x"}, ReadWrite: []string{stage}}},
		{"no read-write directory", Policy{ReadOnly: []string{"/usr"}}},
		{"a port out of range", Policy{ReadWrite: []string{stage}, ConnectPorts: []int{70000}}},
		{"a relative path entry", Policy{ReadWrite: []string{stage}, Path: []string{"rel/bin"}}},
	} {
		if _, err := Command(t.Context(), self, c.policy, "true"); !errors.Is(err, ErrPolicy) {
			t.Errorf("%s: err = %v, want ErrPolicy", c.name, err)
		}
	}
}

func TestProbeFollowsTheABI(t *testing.T) {
	real := landlockABI
	t.Cleanup(func() { landlockABI = real })

	landlockABI = func() (int, error) { return 0, nil }
	if caps := Probe(); caps.Available || caps.Reason == "" {
		t.Fatalf("ABI 0 probe = %+v, want unavailable with a reason", caps)
	}
	stage := t.TempDir()
	if _, err := Command(t.Context(), os.Args[0], testPolicy(t, stage), "true"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Command under ABI 0 = %v, want ErrUnavailable", err)
	}

	landlockABI = func() (int, error) { return 3, nil }
	if caps := Probe(); !caps.Available || caps.NetworkConfined {
		t.Fatalf("ABI 3 probe = %+v, want available without network confinement", caps)
	}
}

func TestMainRefusesToRunWithoutAPolicy(t *testing.T) {
	os.Unsetenv(PolicyEnv)
	if err := Main([]string{"true"}); err == nil {
		t.Fatal("Main without " + PolicyEnv + " succeeded")
	}
}

// runSandboxedHelper runs the test binary itself under policy with
// SANDBOX_TEST_HELPER set to helper, and returns the combined output and
// exit error.
func runSandboxedHelper(t *testing.T, stage, helper string) (string, error) {
	t.Helper()
	policy := testPolicy(t, stage)
	policy.Env = []string{"SANDBOX_TEST_HELPER=" + helper}
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := Command(t.Context(), self, policy, self)
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// exitCode returns the exit code of a failed command, or -1.
func exitCode(err error) int {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}
	return -1
}

// TestSocketFilterDeniesUnixDomainSockets proves the seccomp layer of
// ADR-0019 §2: a confined command cannot open an AF_UNIX socket — not to
// a pathname socket the test serves from its temp dir, and not to an
// abstract-namespace socket — while socketpair, pipes, and ordinary
// work keep running.
func TestSocketFilterDeniesUnixDomainSockets(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()

	// A pathname socket the (unconfined) test process serves.
	sockPath := filepath.Join(stage, "probe.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	// An abstract-namespace socket.
	absName := "nusa-sandbox-probe"
	aln, err := net.Listen("unix", "@"+absName)
	if err != nil {
		t.Fatal(err)
	}
	defer aln.Close()

	for _, addr := range []string{sockPath, "@" + absName} {
		_, err := runSandboxedHelper(t, stage, "dialunix:"+addr)
		if exitCode(err) != 3 {
			t.Fatalf("confined dial of %s exited %d (%v), want denial (3)", addr, exitCode(err), err)
		}
	}

	for _, helper := range []string{"socketpair", "pipe"} {
		if _, err := runSandboxedHelper(t, stage, helper); err != nil {
			t.Fatalf("confined %s failed: %v", helper, err)
		}
	}
}

// TestSocketFilterDeniesIOUring proves io_uring_setup fails ENOSYS under
// the filter — a ring could otherwise open sockets without socket(2).
func TestSocketFilterDeniesIOUring(t *testing.T) {
	requireAvailable(t)
	// Only meaningful where the kernel actually has io_uring: probe it
	// unconfined first.
	var params [256]byte
	if _, _, errno := unix.Syscall(unix.SYS_IO_URING_SETUP, 8,
		uintptr(unsafe.Pointer(&params[0])), 0); errno == unix.ENOSYS {
		t.Skip("this kernel has no io_uring")
	}
	stage := t.TempDir()
	if _, err := runSandboxedHelper(t, stage, "iouring"); err != nil {
		t.Fatalf("confined io_uring_setup probe failed: %v", err)
	}
}

// TestSocketFilterDeniesForeignArch proves a syscall number carrying the
// x32 bit fails EPERM (amd64 only — other architectures have no x32).
func TestSocketFilterDeniesForeignArch(t *testing.T) {
	requireAvailable(t)
	if runtime.GOARCH != "amd64" {
		t.Skip("x32 exists only on amd64")
	}
	stage := t.TempDir()
	if _, err := runSandboxedHelper(t, stage, "x32getpid"); err != nil {
		t.Fatalf("confined x32 probe failed: %v", err)
	}
}

// TestScopedRestrictionDeniesSignalsOutsideTheDomain proves the Landlock
// ABI-6 scoped restriction: a confined command cannot signal a process
// outside its domain. Below ABI 6 the restriction is a no-op by design.
func TestScopedRestrictionDeniesSignalsOutsideTheDomain(t *testing.T) {
	requireAvailable(t)
	if Probe().ABI < 6 {
		t.Skip("scoped restrictions need Landlock ABI 6")
	}
	stage := t.TempDir()
	_, err := runSandboxedHelper(t, stage, "kill0:"+strconv.Itoa(os.Getpid()))
	if exitCode(err) != 3 {
		t.Fatalf("confined kill -0 of the test process exited %d (%v), want denial (3)", exitCode(err), err)
	}
}

// TestSocketFilterKeepsOrdinaryWork proves the filter's allow path:
// subprocesses, a system binary, and a real DNS lookup still work.
func TestSocketFilterKeepsOrdinaryWork(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()

	git := ""
	for _, path := range []string{"/usr/local/bin/git", "/usr/bin/git", "/bin/git"} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			git = path
			break
		}
	}
	if git != "" {
		if out, err := runSandboxed(t, testPolicy(t, stage), git, "--version"); err != nil {
			t.Fatalf("confined git --version failed: %v (%s)", err, out)
		}
	}
	if out, err := runSandboxedHelper(t, stage, "spawnself"); err != nil {
		t.Fatalf("confined subprocess failed: %v (%s)", err, out)
	}

	// A real DNS lookup needs a reachable resolver; probe unconfined
	// first and skip when this host has none.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if _, err := net.DefaultResolver.LookupHost(ctx, "example.com"); err != nil {
		cancel()
		t.Skipf("no DNS on this host: %v", err)
	}
	cancel()
	if _, err := runSandboxedHelper(t, stage, "dns:example.com"); err != nil {
		t.Fatalf("confined DNS lookup failed: %v", err)
	}
}
