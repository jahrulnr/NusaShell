//go:build windows

package pty

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func startConsole(t *testing.T, args ...string) (*Console, *exec.Cmd) {
	t.Helper()
	con, err := NewConsole(80, 24)
	if errors.Is(err, ErrNoConsole) {
		t.Skip("no pseudo console on this Windows")
	}
	if err != nil {
		t.Fatalf("NewConsole: %v", err)
	}
	cmd := exec.Command(args[0], args[1:]...)
	if err := con.Start(cmd); err != nil {
		_ = con.Close()
		t.Fatalf("console Start: %v", err)
	}
	return con, cmd
}

// drain reads the console until it ends, returning everything it saw.
func drain(con *Console) <-chan string {
	done := make(chan string, 1)
	go func() {
		var out bytes.Buffer
		buf := make([]byte, 32<<10)
		for {
			n, err := con.Read(buf)
			out.Write(buf[:n])
			if err != nil {
				break
			}
		}
		done <- out.String()
	}()
	return done
}

func TestConsoleEcho(t *testing.T) {
	con, cmd := startConsole(t, "cmd.exe", "/c", "echo", "console-ok")
	out := drain(con)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	text := <-out
	if !strings.Contains(text, "console-ok") {
		t.Fatalf("console output = %q, want console-ok", text)
	}
}

func TestConsoleExitCode(t *testing.T) {
	con, cmd := startConsole(t, "cmd.exe", "/c", "exit", "3")
	_ = drain(con)
	err := cmd.Wait()
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("Wait err = %v, want ExitError", err)
	}
	if exitErr.ExitCode() != 3 {
		t.Fatalf("ExitCode = %d, want 3", exitErr.ExitCode())
	}
}

func TestConsoleCloseUnblocksRead(t *testing.T) {
	con, cmd := startConsole(t, "cmd.exe")
	readErr := make(chan error, 1)
	go func() {
		buf := make([]byte, 1024)
		for {
			if _, err := con.Read(buf); err != nil {
				readErr <- err
				return
			}
		}
	}()
	time.Sleep(300 * time.Millisecond)
	select {
	case <-readErr:
		t.Fatal("Read ended before Close")
	default:
	}
	closed := make(chan struct{})
	go func() { _ = con.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return within 5 seconds")
	}
	select {
	case <-readErr:
	case <-time.After(5 * time.Second):
		t.Fatal("Read still blocked 5 seconds after Close")
	}
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()
	select {
	case <-waitErr:
	case <-time.After(5 * time.Second):
		t.Fatal("process still alive 5 seconds after Close")
	}
}

func TestConsoleResize(t *testing.T) {
	con, cmd := startConsole(t, "cmd.exe")
	if err := con.Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	// Out-of-range sizes clamp instead of failing.
	if err := con.Resize(0, 70000); err != nil {
		t.Fatalf("Resize clamped: %v", err)
	}
	_ = con.Close()
	_ = cmd.Wait()
}
