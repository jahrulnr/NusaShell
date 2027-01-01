//go:build linux

package toolexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	reposshkeys "github.com/jahrulnr/nusashell/infrastructure/repository/sshkeys"
	"github.com/jahrulnr/nusashell/infrastructure/service/remote"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh/sshtest"
)

func remoteRunner(t *testing.T) (*sshtest.Server, Remote) {
	t.Helper()
	s := sshtest.Start(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	keys := reposshkeys.New(filepath.Join(t.TempDir(), "known_hosts"))
	if err := keys.Accept("127.0.0.1:"+strconv.Itoa(s.Port), s.HostKey()); err != nil {
		t.Fatal(err)
	}
	target, err := aggregate.NewSSHTarget("", aggregate.SSHTargetSpec{
		Name: "box", Host: "127.0.0.1", Port: s.Port, Username: "me", IdentityFile: s.IdentityFile,
	}, time.Now(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pool := ssh.NewPool(keys, nil)
	t.Cleanup(pool.Close)
	store := NewSessionStore(LocalEnvironment{})
	t.Cleanup(store.TerminateAll)
	return s, Remote{Store: store, Via: "SSH", Start: func(ctx context.Context, cmd remote.Command) (remote.Process, error) {
		conn, err := pool.Conn(ctx, target)
		if err != nil {
			return nil, err
		}
		p, err := conn.Start(ctx, cmd)
		if err != nil {
			return nil, err
		}
		return p, nil
	}}
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
	}
	t.Fatalf("process %d still runs on the target", pid)
}

// A command runs in the room's folder on the target, reads the stdin it was
// given, and answers its own exit code.
func TestRemoteRun(t *testing.T) {
	s, r := remoteRunner(t)
	var out bytes.Buffer
	exit, err := r.Run(t.Context(), `pwd; cat; exit 7`, s.Home, strings.NewReader("typed"), &out)
	if err != nil {
		t.Fatal(err)
	}
	if exit.Code != 7 || exit.Err != nil || out.String() != s.Home+"\ntyped" {
		t.Fatalf("exit = %+v, output = %q", exit, out.String())
	}
}

// A stop that arrives before the command's process id does still ends the
// command: closing the channel alone would leave it running.
func TestRemoteRunCancelBeforeTheCommandReportsIn(t *testing.T) {
	s, r := remoteRunner(t)
	s.Lag = 400 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidFile := filepath.Join(s.Home, "pid")
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(pidFile); err == nil && bytes.HasSuffix(raw, []byte("\n")) {
				cancel()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if exit, err := r.Run(ctx, `sleep 300 & echo $! > pid; wait`, s.Home, nil, &bytes.Buffer{}); err == nil && exit.Err == nil && exit.Signal == "" {
		t.Fatalf("a stopped command reported a normal end: %+v", exit)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	waitGone(t, pid)
}

// Stopping the call ends the command on the target, not just the wait here.
func TestRemoteRunCancelKills(t *testing.T) {
	s, r := remoteRunner(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidFile := filepath.Join(s.Home, "pid")
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(pidFile); err == nil && bytes.HasSuffix(raw, []byte("\n")) {
				cancel()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	// A stop may land before the command has reported in, which answers the
	// call's own error instead of an exit.
	exit, err := r.Run(ctx, `sleep 300 & echo $! > pid; wait`, s.Home, nil, &bytes.Buffer{})
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err == nil && exit.Err == nil && exit.Signal == "" {
		t.Fatalf("a stopped command reported a normal end: %+v", exit)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	waitGone(t, pid)
}

// A canceled run whose remote end the transport cannot confirm says so in
// the output, and answers the uncertainty rather than a normal end.
func TestRemoteRunCancelUnconfirmedSaysSo(t *testing.T) {
	s, r := remoteRunner(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidFile := filepath.Join(s.Home, "pid")
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(pidFile); err == nil && bytes.HasSuffix(raw, []byte("\n")) {
				// The kill cannot land: the signal is refused and the
				// fallback's channel-open is never answered.
				s.BlockKill.Store(true)
				s.HoldOpen.Store(true)
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	var out bytes.Buffer
	done := make(chan struct{})
	var exit dservice.ProcessExit
	var err error
	go func() {
		exit, err = r.Run(ctx, `sleep 300 & echo $! > pid; wait`, s.Home, nil, &out)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(45 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if !strings.Contains(out.String(), "Remote process may still be running; SSH could not confirm it stopped.") {
		t.Fatalf("unconfirmed stop missing from output: %q", out.String())
	}
	if err == nil && exit.Err == nil && exit.Signal == "" {
		t.Fatalf("an unconfirmed stop reported a normal end: %+v", exit)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
}

// A canceled run whose kill the host refuses — signal and fallback both
// rejected while the connection stays up — answers quickly with the
// doubt sentence on a fresh line, and the remote process is still there
// until the test ends it.
func TestRemoteRunCancelUnconfirmedKill(t *testing.T) {
	s, r := remoteRunner(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidFile := filepath.Join(s.Home, "pid")
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(pidFile); err == nil && bytes.HasSuffix(raw, []byte("\n")) {
				s.BlockKill.Store(true)
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	var out bytes.Buffer
	done := make(chan struct{})
	var exit dservice.ProcessExit
	var err error
	go func() {
		// printf leaves no newline: the sentence must still read on its
		// own line.
		exit, err = r.Run(ctx, `printf x; sleep 300 & echo $! > pid; wait`, s.Home, nil, &out)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if !strings.Contains(out.String(), "x\nRemote process may still be running; SSH could not confirm it stopped.") {
		t.Fatalf("unconfirmed stop missing or glued in output: %q", out.String())
	}
	if err == nil && exit.Err == nil && exit.Signal == "" {
		t.Fatalf("an unconfirmed stop reported a normal end: %+v", exit)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatal("the refused kill took the process down anyway")
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	waitGone(t, pid)
}

// A start canceled while the pid marker is still held — the remote
// process really is running — answers with the doubt sentence even
// though Start produced no Process.
func TestRemoteRunCancelMarkerHeldWarns(t *testing.T) {
	s, r := remoteRunner(t)
	// Warm the pool so the lag applies to the run, not to learn's probe.
	if _, err := r.Run(t.Context(), ":", "", nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	s.Lag = 15 * time.Second
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidFile := filepath.Join(s.Home, "pid")
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(pidFile); err == nil && bytes.HasSuffix(raw, []byte("\n")) {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	var out bytes.Buffer
	done := make(chan struct{})
	var err error
	go func() {
		_, err = r.Run(ctx, `echo $$ > pid; exec sleep 300`, s.Home, nil, &out)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if err == nil {
		t.Fatal("a start that never reported its pid answered without error")
	}
	if !strings.Contains(out.String(), "Remote process may still be running; SSH could not confirm it stopped.") {
		t.Fatalf("unconfirmed start missing the warning: %q", out.String())
	}
	raw, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	pid, rerr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if rerr != nil {
		t.Fatal(rerr)
	}
	defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
	if rerr := syscall.Kill(pid, 0); rerr != nil {
		t.Fatal("the fixture no longer models a process the stop missed")
	}
}

// tailGuard keeps only the stream's tail and counts writes that arrive
// after the run already returned.
type tailGuard struct {
	mu     sync.Mutex
	tail   []byte
	late   atomic.Int64
	closed atomic.Bool
}

func (g *tailGuard) Write(p []byte) (int, error) {
	if g.closed.Load() {
		g.late.Add(1)
		return len(p), nil
	}
	g.mu.Lock()
	g.tail = append(g.tail, p...)
	if len(g.tail) > 8192 {
		g.tail = append([]byte(nil), g.tail[len(g.tail)-8192:]...)
	}
	g.mu.Unlock()
	return len(p), nil
}

func (g *tailGuard) String() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return string(g.tail)
}

// An unconfirmed stop against a command that never stops writing is
// still bounded: the drain has an absolute limit, the reader finishes
// before the result, and the warning lands exactly once.
func TestRemoteRunUnconfirmedStopBoundsOutput(t *testing.T) {
	s, r := remoteRunner(t)
	s.BlockKill.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidFile := filepath.Join(s.Home, "pid")
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(pidFile); err == nil && bytes.HasSuffix(raw, []byte("\n")) {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	out := &tailGuard{}
	done := make(chan struct{})
	var exit dservice.ProcessExit
	var err error
	go func() {
		exit, err = r.Run(ctx, `yes & echo $! > pid; wait`, s.Home, nil, out)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return while output kept flowing")
	}
	out.closed.Store(true)
	time.Sleep(300 * time.Millisecond)
	if n := out.late.Load(); n != 0 {
		t.Fatalf("%d writes reached the sink after Run returned", n)
	}
	if got := strings.Count(out.String(), "Remote process may still be running; SSH could not confirm it stopped."); got != 1 {
		t.Fatalf("warning appears %d times in %q", got, out.String())
	}
	if err == nil && exit.Err == nil && exit.Signal == "" {
		t.Fatalf("an unconfirmed stop reported a normal end: %+v", exit)
	}
	raw, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	pid, rerr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if rerr != nil {
		t.Fatal(rerr)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	waitGone(t, pid)
}

// A canceled run whose kill is confirmed does not claim doubt: the
// sentence belongs only to an exit the transport could not confirm.
func TestRemoteRunCancelConfirmedOmitsDoubt(t *testing.T) {
	s, r := remoteRunner(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidFile := filepath.Join(s.Home, "pid")
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(pidFile); err == nil && bytes.HasSuffix(raw, []byte("\n")) {
				cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	var out bytes.Buffer
	exit, err := r.Run(ctx, `sleep 300 & echo $! > pid; wait`, s.Home, nil, &out)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err == nil && exit.Err == nil && exit.Signal == "" {
		t.Fatalf("a stopped command reported a normal end: %+v", exit)
	}
	if strings.Contains(out.String(), "SSH could not confirm it stopped") {
		t.Fatalf("a confirmed stop claimed doubt: %q", out.String())
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	waitGone(t, pid)
}

// A session on the target lives in the one registry: write_stdin finds it by
// id, and ending every session ends it over there.
func TestRemoteSession(t *testing.T) {
	s, r := remoteRunner(t)
	ctx := dservice.WithWorkspaceDir(dservice.WithConversationID(t.Context(), "c_room"), s.Home)
	open, err := NewExecSessionTool(r.Sessions())
	if err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]any{"command": `echo pid=$$; read line; echo got=$line; sleep 300`, "tty": true, "yield_time_ms": 1500})
	res, err := open.Execute(ctx, mustCall(t, "call_1", string(input), 0), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	_, tail, _ := strings.Cut(res.Text, "session ID ")
	id, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(tail, "\n", 2)[0]))
	if err != nil {
		t.Fatalf("session output = %q", res.Text)
	}
	_, after, found := strings.Cut(res.Text, "pid=")
	if !found {
		t.Fatalf("session output = %q", res.Text)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(after, "\n", 2)[0]))
	if err != nil {
		t.Fatal(err)
	}
	err = r.Store.Interact(ctx, "c_room", id, func(live dservice.TerminalSession) error {
		if err := live.Write([]byte("hello\n")); err != nil {
			return err
		}
		if got := live.Collect(ctx, 1500*time.Millisecond, func(string) {}); !strings.Contains(got.Output, "got=hello") {
			t.Fatalf("after typing: %q", got.Output)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.Store.TerminateAll()
	waitGone(t, pid)
}

// The sandbox is this machine's: a room that needs one never reaches the
// target.
func TestRemoteRefusesSandbox(t *testing.T) {
	s, r := remoteRunner(t)
	ctx := dservice.WithSandbox(t.Context(), dservice.SandboxScope{ReadWrite: []string{s.Home}})
	if _, err := r.Run(ctx, "true", s.Home, nil, &bytes.Buffer{}); !errors.Is(err, errRemoteSandbox) {
		t.Fatalf("Run = %v", err)
	}
	if _, err := r.Sessions().Open(ctx, "c_room", dservice.TerminalOpenRequest{Command: "true", Dir: s.Home}); !errors.Is(err, errRemoteSandbox) {
		t.Fatalf("Open = %v", err)
	}
	if n := s.Dials.Load(); n != 0 {
		t.Fatalf("a refused command dialed %d times", n)
	}
}
