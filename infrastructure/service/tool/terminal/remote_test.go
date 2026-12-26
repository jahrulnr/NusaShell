//go:build linux

package toolexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	reposshkeys "github.com/jahrulnr/nusashell/infrastructure/repository/sshkeys"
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
	store := NewSessionStore(LocalEnvironment{}, nil)
	t.Cleanup(store.TerminateAll)
	return s, Remote{Store: store, Connect: func(ctx context.Context) (*ssh.Conn, error) { return pool.Conn(ctx, target) }}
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
