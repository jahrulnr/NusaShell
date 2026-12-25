//go:build windows

package workload

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// windowsChildRole marks a re-executed test binary as a workload child.
// The parent sets it in the child's environment; the child never sees it
// unless the parent job boundary carried it through.
const windowsChildRole = "NUSASHELL_WIN_WORKLOAD_TEST_ROLE"

// TestWindowsWorkloadChild is both the test parent fixture and the child
// it launches. With the env unset it is a no-op; with it set it plays the
// role the parent assigned.
func TestWindowsWorkloadChild(t *testing.T) {
	role := os.Getenv(windowsChildRole)
	if role == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(exe, "-test.run=^TestWindowsWorkloadChild$")
	switch role {
	case "parent-memory":
		input, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		child.Env = append(os.Environ(), windowsChildRole+"=child-memory")
		output, err := child.CombinedOutput()
		if err != nil {
			t.Fatalf("child: %v: %s", err, output)
		}
		fmt.Printf("stdin=%s\n%s", input, output)
		os.Exit(7)
	case "child-memory":
		ptr, err := windows.VirtualAlloc(0, 128<<20, windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
		if ptr != 0 {
			_ = windows.VirtualFree(ptr, 0, windows.MEM_RELEASE)
			t.Fatal("job did not deny a 128 MiB allocation with existing commit")
		}
		if err == nil {
			t.Fatal("VirtualAlloc returned no pointer and no error")
		}
		fmt.Println("descendant-commit-denied")
	case "parent-wait":
		child.Env = append(os.Environ(), windowsChildRole+"=child-wait")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Println(child.Process.Pid)
		_ = child.Wait()
	case "child-wait":
		time.Sleep(30 * time.Second)
	}
}

// TestWindowsWorkloadMemoryAndIO proves a supervised workload keeps its
// pipes, environment, stdin and true exit status while the shared Job
// Object enforces the total memory limit on it and its descendants.
func TestWindowsWorkloadMemoryAndIO(t *testing.T) {
	// The limit must fit the harness's own commit — leader plus child are
	// two test binaries — while staying below their baseline plus the
	// child's 128 MiB probe, which is therefore always denied.
	s := New(128<<20, "test-instance", nil)
	t.Cleanup(s.Close)
	if s.Mode() != dservice.WorkloadHard {
		t.Skipf("Windows Job Objects unavailable: %v", s.probeErr)
	}
	lease, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Finish(nil)
	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsWorkloadChild$")
	cmd.Env = append(os.Environ(), windowsChildRole+"=parent-memory")
	cmd.Stdin = strings.NewReader("workload-marker")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := lease.Start(cmd); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 ||
		!strings.Contains(output.String(), "stdin=workload-marker") ||
		!strings.Contains(output.String(), "descendant-commit-denied") {
		t.Fatalf("exit = %v; output = %q", err, output.String())
	}
	if lease.Finish(err) {
		t.Fatal("Windows memory limit rejection is not a confirmed OOM kill")
	}
}

// TestWindowsWorkloadCancelReapsDescendant proves the private job's
// KILL_ON_JOB_CLOSE reaches a descendant that outlives its leader — the
// leader's own Wait returns while the job watcher still holds the job
// open, and canceling the context kills the whole tree.
func TestWindowsWorkloadCancelReapsDescendant(t *testing.T) {
	s := New(128<<20, "test-instance", nil)
	t.Cleanup(s.Close)
	if s.Mode() != dservice.WorkloadHard {
		t.Skipf("Windows Job Objects unavailable: %v", s.probeErr)
	}
	lease, err := s.Lease(dservice.WorkloadEndsWhole)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Finish(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsWorkloadChild$")
	cmd.Env = append(os.Environ(), windowsChildRole+"=parent-wait")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := lease.Start(cmd); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	reuse := exec.Command("cmd.exe", "/D", "/C", "exit 0")
	if err := lease.Start(reuse); !errors.Is(err, dservice.ErrWorkloadUnavailable) || reuse.Process != nil {
		t.Fatalf("reused lease: Process=%v, error=%v", reuse.Process, err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read descendant pid: %v (%q)", err, line)
	}
	pid, err := strconv.ParseUint(strings.TrimSpace(line), 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	descendant, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(descendant)
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("canceled leader exited cleanly")
	}
	// Do not finish the lease before checking: the leader watcher must
	// stop descendants even while the caller could be waiting for their
	// pipes.
	if status, err := windows.WaitForSingleObject(descendant, 3000); err != nil || status != windows.WAIT_OBJECT_0 {
		t.Fatalf("descendant still alive: status = %#x; err = %v", status, err)
	}
}
