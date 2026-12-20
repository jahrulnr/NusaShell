//go:build windows

package sandbox

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// testSelf is the sandboxed command's copy of this test binary: the
// confined child execs it for the helper modes, so it must sit somewhere
// the container can read. TestMain copies os.Args[0] into a fresh temp
// directory — granting the directory the binary already lives in would
// leave a permanent ACE behind (ADR-0019 §3).
var testSelf string

// TestMain makes the test binary double as the sandbox's `self`: a
// `sandbox-exec` first argument runs Main, SANDBOX_TEST_HELPER=dial:<addr>
// makes it dial TCP and report the verdict through its exit code, and
// SANDBOX_TEST_HELPER=sleep:<pidfile> makes it record its pid and sleep.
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
	if h := os.Getenv("SANDBOX_TEST_HELPER"); strings.HasPrefix(h, "read:") {
		raw, err := os.ReadFile(strings.TrimPrefix(h, "read:"))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		fmt.Print(string(raw))
		os.Exit(0)
	}
	if h := os.Getenv("SANDBOX_TEST_HELPER"); strings.HasPrefix(h, "sleep:") {
		pidfile := strings.TrimPrefix(h, "sleep:")
		if err := os.WriteFile(pidfile, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			os.Exit(4)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	binDir, err := os.MkdirTemp("", "sandbox-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	src, err := filepath.Abs(os.Args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(binDir)
		os.Exit(1)
	}
	testSelf = filepath.Join(binDir, filepath.Base(src))
	if err := copyFile(src, testSelf); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.RemoveAll(binDir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(binDir)
	os.Exit(code)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func requireAvailable(t *testing.T) {
	t.Helper()
	if caps := Probe(); !caps.Available {
		t.Skipf("sandbox unavailable on this host: %s", caps.Reason)
	}
}

// testPolicy is the smallest policy that confines: the stage directory
// read-write, the copied test binary's directory read-only so the child
// can exec itself, and the given extra read-only paths.
func testPolicy(t *testing.T, stage string, extraRO ...string) Policy {
	t.Helper()
	ro := append([]string{filepath.Dir(testSelf)}, extraRO...)
	return Policy{ReadOnly: ro, ReadWrite: []string{stage}}
}

// runSandboxed runs name with args under policy and returns the combined
// output and exit error.
func runSandboxed(t *testing.T, policy Policy, name string, args ...string) (string, error) {
	t.Helper()
	cmd, err := Command(t.Context(), testSelf, policy, name, args...)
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
	if caps.Backend != "appcontainer" {
		t.Errorf("backend = %q, want appcontainer", caps.Backend)
	}
	if !caps.NetworkConfined {
		t.Error("NetworkConfined = false, want true")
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
	out, err := runSandboxed(t, testPolicy(t, stage), "cmd", "/C", `type "`+secret+`"`)
	if err == nil {
		t.Fatalf("type %s succeeded under the sandbox: %q", secret, out)
	}
	if strings.Contains(out, "s3cr3t") {
		t.Fatalf("the confined command read the secret: %q", out)
	}
}

func TestSandboxReadsReadOnlyPaths(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	roDir := t.TempDir()
	dirFile := filepath.Join(roDir, "note.txt")
	if err := os.WriteFile(dirFile, []byte("dir-content"), 0600); err != nil {
		t.Fatal(err)
	}
	singleDir := t.TempDir()
	single := filepath.Join(singleDir, "single.txt")
	if err := os.WriteFile(single, []byte("file-content"), 0600); err != nil {
		t.Fatal(err)
	}
	policy := testPolicy(t, stage, roDir, single)

	out, err := runSandboxed(t, policy, "cmd", "/C", `type "`+dirFile+`"`)
	if err != nil {
		t.Fatalf("type inside a read-only directory failed: %v (%s)", err, out)
	}
	if !strings.Contains(out, "dir-content") {
		t.Fatalf("output = %q, want the file's content", out)
	}
	// A ReadOnly single file is read through the helper: cmd's `type`
	// enumerates the parent directory, which the policy does not grant.
	policy.Env = []string{"SANDBOX_TEST_HELPER=read:" + single}
	self := testSelf
	out, err = runSandboxed(t, policy, self)
	if err != nil {
		t.Fatalf("read of a read-only file failed: %v (%s)", err, out)
	}
	if !strings.Contains(out, "file-content") {
		t.Fatalf("output = %q, want the file's content", out)
	}
}

func TestSandboxConfinesWritesToTheReadWriteDirs(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	roDir := t.TempDir()
	unlisted := t.TempDir()
	policy := testPolicy(t, stage, roDir)

	outPath := filepath.Join(stage, "out.txt")
	out, err := runSandboxed(t, policy, "cmd", "/C", `echo hi>"`+outPath+`"`)
	if err != nil {
		t.Fatalf("write inside the stage failed: %v (%s)", err, out)
	}
	if raw, err := os.ReadFile(outPath); err != nil || !strings.Contains(string(raw), "hi") {
		t.Fatalf("stage file = %q, %v", raw, err)
	}
	for _, dir := range []string{roDir, unlisted} {
		target := filepath.Join(dir, "x.txt")
		out, err := runSandboxed(t, policy, "cmd", "/C", `echo x>"`+target+`"`)
		if err == nil {
			t.Fatalf("write into %s succeeded under the sandbox: %q", dir, out)
		}
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Fatalf("the sandboxed write reached %s", target)
		}
	}
}

func TestSandboxBuildsAMinimalEnvironment(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	t.Setenv("SANDBOX_TEST_SECRET", "leak-me")
	policy := testPolicy(t, stage)
	out, err := runSandboxed(t, policy, "cmd", "/C", "set")
	if err != nil {
		t.Fatalf("set failed: %v (%s)", err, out)
	}
	for _, banned := range []string{"SANDBOX_TEST_SECRET", PolicyEnv} {
		if strings.Contains(out, banned+"=") {
			t.Errorf("the child environment carries %s:\n%s", banned, out)
		}
	}
	if !strings.Contains(out, "SystemRoot=") {
		t.Errorf("the child environment lacks SystemRoot:\n%s", out)
	}
	for _, name := range []string{"USERPROFILE", "HOME", "TEMP", "APPDATA", "LOCALAPPDATA"} {
		found := false
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimRight(line, "\r")
			key, val, ok := strings.Cut(line, "=")
			if !ok || !strings.EqualFold(key, name) {
				continue
			}
			found = true
			if !strings.HasPrefix(strings.ToUpper(val), strings.ToUpper(stage)+`\`) {
				t.Errorf("%s = %q, want a path under %s", name, val, stage)
			}
		}
		if !found {
			t.Errorf("the child environment lacks %s:\n%s", name, out)
		}
	}
}

func TestSandboxPrependsPolicyPath(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	dirA := t.TempDir()
	policy := testPolicy(t, stage)
	policy.Path = []string{dirA}
	out, err := runSandboxed(t, policy, "cmd", "/C", "echo %PATH%")
	if err != nil {
		t.Fatalf("echo %%PATH%% failed: %v (%s)", err, out)
	}
	if !strings.HasPrefix(out, dirA+string(os.PathListSeparator)) {
		t.Fatalf("child PATH = %q, want it to start with %s;", out, dirA)
	}
}

func TestSandboxFixedEnv(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	out, err := runSandboxed(t, testPolicy(t, stage), "cmd", "/C", "set NODE_OPTIONS")
	if err != nil {
		t.Fatalf("set NODE_OPTIONS failed: %v (%s)", err, out)
	}
	if !strings.Contains(out, "NODE_OPTIONS=--preserve-symlinks --preserve-symlinks-main") {
		t.Fatalf("output = %q, want the NODE_OPTIONS pair", out)
	}
}

func TestCanRead(t *testing.T) {
	if !CanRead(`C:\Windows`) {
		t.Error("CanRead(C:\\Windows) = false, want true")
	}
	if !CanRead(t.TempDir()) {
		t.Error("CanRead of an existing directory = false, want true")
	}
	if CanRead(filepath.Join(t.TempDir(), "missing")) {
		t.Error("CanRead of a missing path = true, want false")
	}
	// C:\Program Files\nodejs inherits ALL APPLICATION PACKAGES read and
	// execute from Program Files, so the directory itself is covered —
	// node.exe's own protected DACL is a separate matter.
	if nodejs := `C:\Program Files\nodejs`; fileExists(nodejs) && !CanRead(nodejs) {
		t.Error("CanRead(C:\\Program Files\\nodejs) = false, want true")
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestSandboxSkipsGrantWhenAllApplicationPackagesCover(t *testing.T) {
	requireAvailable(t)
	// C:\Program Files\Go's DACL holds an inherited ALL APPLICATION
	// PACKAGES allow ACE covering read and execute, so grant() must not
	// attempt a DACL write — one would fail with access denied.
	goDir := `C:\Program Files\Go`
	if !fileExists(goDir) {
		t.Skip("no C:\\Program Files\\Go on this host")
	}
	stage := t.TempDir()
	policy := testPolicy(t, stage, goDir)
	out, err := runSandboxed(t, policy, "cmd", "/C", `type "`+filepath.Join(goDir, "VERSION")+`"`)
	if err != nil {
		t.Fatalf("type VERSION failed: %v (%s)", err, out)
	}
	if !strings.Contains(out, "go1.") {
		t.Fatalf("output = %q, want the Go version", out)
	}
}

func TestSandboxRefusesLoopback(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	policy := testPolicy(t, stage)
	policy.Env = []string{"SANDBOX_TEST_HELPER=dial:127.0.0.1:" + strconv.Itoa(port)}
	self := testSelf
	cmd, err := Command(t.Context(), self, policy, self)
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	err = cmd.Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 3 {
		t.Fatalf("the loopback dial exited %v, want exit 3", err)
	}
	if tcp, ok := ln.(*net.TCPListener); ok {
		_ = tcp.SetDeadline(time.Now().Add(2 * time.Second))
	}
	conn, err := ln.Accept()
	if err == nil {
		conn.Close()
		t.Fatal("a loopback connection reached the listener")
	}
}

func TestSandboxReachesTheInternet(t *testing.T) {
	if os.Getenv("SANDBOX_TEST_INTERNET") != "1" {
		t.Skip("set SANDBOX_TEST_INTERNET=1 to check outbound connectivity")
	}
	requireAvailable(t)
	stage := t.TempDir()
	policy := testPolicy(t, stage)
	policy.Env = []string{"SANDBOX_TEST_HELPER=dial:example.com:443"}
	self := testSelf
	cmd, err := Command(t.Context(), self, policy, self)
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("the internet dial failed: %v", err)
	}
}

func TestSandboxExitCodeAndOutput(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	out, err := runSandboxed(t, testPolicy(t, stage), "cmd", "/C", "echo hello & exit 7")
	if err == nil {
		t.Fatal("the command did not exit 7")
	}
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 7 {
		t.Fatalf("exit = %v, want exit code 7", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("output = %q, want it to contain hello", out)
	}
}

// A cmd.exe child gets its arguments verbatim (ADR-0019 §3): /S strips only
// the outer quotes, so quoted text inside the command survives intact.
func TestSandboxPassesCmdArgumentsVerbatim(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	out, err := runSandboxed(t, testPolicy(t, stage), "cmd", "/S", "/C", `"echo "a b" & if "a b"=="a b" exit 3"`)
	if err == nil {
		t.Fatal("the command did not exit 3")
	}
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 3 {
		t.Fatalf("exit = %v, want exit code 3", err)
	}
	if !strings.Contains(out, `"a b"`) || strings.Contains(out, `\"`) {
		t.Fatalf("output = %q, want the quoted text verbatim", out)
	}
}

func TestSandboxKillReachesTheChild(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	pidfile := filepath.Join(stage, "child.pid")
	policy := testPolicy(t, stage)
	policy.Env = []string{"SANDBOX_TEST_HELPER=sleep:" + pidfile}

	self := testSelf
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd, err := Command(ctx, self, policy, self)
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var pid uint32
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && pid == 0 {
		if raw, err := os.ReadFile(pidfile); err == nil {
			if p, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32); err == nil {
				pid = uint32(p)
			}
		}
		if pid == 0 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if pid == 0 {
		t.Fatal("the confined child never wrote its pid")
	}

	cancel()
	_ = cmd.Wait()

	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return // already gone
	}
	defer windows.CloseHandle(proc)
	event, err := windows.WaitForSingleObject(proc, 10000)
	if err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("the confined child (pid %d) survived the kill", pid)
	}
}

func TestSandboxGrantsAreIdempotent(t *testing.T) {
	requireAvailable(t)
	stage := t.TempDir()
	policy := testPolicy(t, stage)
	for i := 0; i < 2; i++ {
		if _, err := runSandboxed(t, policy, "cmd", "/C", "exit 0"); err != nil {
			t.Fatalf("run %d failed: %v", i, err)
		}
	}

	sid, caps, err := appContainer()
	if err != nil {
		t.Fatal(err)
	}
	defer windows.FreeSid(sid)
	defer windows.FreeSid(caps[0].Sid)

	sd, err := windows.GetNamedSecurityInfo(stage, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace == nil {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			continue
		}
		if windows.EqualSid((*windows.SID)(unsafe.Pointer(&ace.SidStart)), sid) {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("explicit allow ACEs for the container SID = %d, want 1", count)
	}
}

func TestMainRefusesToRunWithoutAPolicy(t *testing.T) {
	os.Unsetenv(PolicyEnv)
	err := Main([]string{"cmd"})
	if err == nil || !strings.Contains(err.Error(), PolicyEnv) {
		t.Fatalf("Main without %s = %v, want an error naming it", PolicyEnv, err)
	}
}
