//go:build linux

package ssh_test

import (
	"bytes"
	"context"
	"errors"
	"io"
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

func target(t *testing.T, s *sshtest.Server) aggregate.SSHTarget {
	t.Helper()
	got, err := aggregate.NewSSHTarget("", aggregate.SSHTargetSpec{
		Name: "box", Host: "127.0.0.1", Port: s.Port, Username: "me", IdentityFile: s.IdentityFile,
	}, time.Now(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// pool answers a pool that already trusts the host.
func pool(t *testing.T, s *sshtest.Server) (*ssh.Pool, *reposshkeys.Store, aggregate.SSHTarget) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	keys := reposshkeys.New(filepath.Join(t.TempDir(), "known_hosts"))
	if err := keys.Accept("127.0.0.1:"+strconv.Itoa(s.Port), s.HostKey()); err != nil {
		t.Fatal(err)
	}
	p := ssh.NewPool(keys, nil)
	t.Cleanup(p.Close)
	return p, keys, target(t, s)
}

func connect(t *testing.T) (*sshtest.Server, *ssh.Pool, *ssh.Conn, aggregate.SSHTarget) {
	t.Helper()
	s := sshtest.Start(t)
	p, _, tg := pool(t, s)
	conn, err := p.Conn(t.Context(), tg)
	if err != nil {
		t.Fatal(err)
	}
	return s, p, conn, tg
}

func run(t *testing.T, conn *ssh.Conn, cmd ssh.Command) (string, ssh.Exit) {
	t.Helper()
	p, err := conn.Start(t.Context(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	exit := p.Drain(&out)
	return out.String(), exit
}

// A host nobody vouched for is shown by its fingerprint, accepted once, and
// refused for good when its key changes.
func TestHostKeyLifecycle(t *testing.T) {
	s := sshtest.Start(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	p := ssh.NewPool(reposshkeys.New(filepath.Join(t.TempDir(), "known_hosts")), nil)
	defer p.Close()
	tg := target(t, s)

	first := p.Check(t.Context(), tg)
	if first.State != dservice.SSHUnknownHost || !strings.HasPrefix(first.HostKey.Fingerprint, "SHA256:") {
		t.Fatalf("first contact = %+v", first)
	}
	if _, err := p.Conn(t.Context(), tg); err == nil {
		t.Fatal("connected to a host nobody accepted")
	}
	if err := p.Trust(t.Context(), tg, "SHA256:other"); err == nil {
		t.Fatal("a fingerprint the owner never saw was accepted")
	}
	if err := p.Trust(t.Context(), tg, first.HostKey.Fingerprint); err != nil {
		t.Fatal(err)
	}
	ready := p.Check(t.Context(), tg)
	if ready.State != dservice.SSHReady || ready.Home != s.Home || !strings.HasPrefix(ready.System, "Linux ") {
		t.Fatalf("after accepting = %+v", ready)
	}

	s.ChangeHostKey(t)
	changed := p.Check(t.Context(), tg)
	if changed.State != dservice.SSHChangedHost {
		t.Fatalf("changed key = %+v", changed)
	}
	if err := p.Trust(t.Context(), tg, changed.HostKey.Fingerprint); err == nil {
		t.Fatal("a changed host key was accepted over the recorded one")
	}
}

func TestCheckNamesTheProblem(t *testing.T) {
	s := sshtest.Start(t)
	p, _, _ := pool(t, s)
	other := sshtest.Start(t)
	for name, tc := range map[string]struct {
		spec aggregate.SSHTargetSpec
		want dservice.SSHState
	}{
		"wrong key":            {aggregate.SSHTargetSpec{Port: s.Port, IdentityFile: other.IdentityFile}, dservice.SSHAuthFailed},
		"no key":               {aggregate.SSHTargetSpec{Port: s.Port}, dservice.SSHAuthFailed},
		"missing file":         {aggregate.SSHTargetSpec{Port: s.Port, IdentityFile: "/nonexistent"}, dservice.SSHAuthFailed},
		"no server":            {aggregate.SSHTargetSpec{Port: 1, IdentityFile: s.IdentityFile}, dservice.SSHUnreachable},
		"no key and no server": {aggregate.SSHTargetSpec{Port: 1}, dservice.SSHUnreachable},
	} {
		tc.spec.Name, tc.spec.Host, tc.spec.Username = name, "127.0.0.1", "me"
		tg, err := aggregate.NewSSHTarget("", tc.spec, time.Now(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Check(t.Context(), tg); got.State != tc.want || got.Message == "" {
			t.Errorf("%s = %+v, want %s", name, got, tc.want)
		}
	}
}

func TestCommands(t *testing.T) {
	s, _, conn, _ := connect(t)
	odd := filepath.Join(s.Home, "it's a $(folder)")
	if err := os.Mkdir(odd, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		cmd  ssh.Command
		out  string
		code int
	}{
		{"home by default", ssh.Command{Script: "pwd"}, s.Home + "\n", 0},
		{"odd folder", ssh.Command{Script: "pwd", Dir: odd}, odd + "\n", 0},
		{"under home", ssh.Command{Script: "pwd", Dir: "~/it's a $(folder)"}, odd + "\n", 0},
		{"merged in order", ssh.Command{Script: "echo a; echo b >&2; echo c"}, "a\nb\nc\n", 0},
		{"exit code", ssh.Command{Script: "exit 7"}, "", 7},
		{"quotes", ssh.Command{Script: `printf '%s' "it's" '"$HOME"'`}, `it's"$HOME"`, 0},
		{"stdin", ssh.Command{Script: "cat", Stdin: strings.NewReader("one\ntwo")}, "one\ntwo", 0},
		{"no stdin", ssh.Command{Script: "cat; echo end"}, "end\n", 0},
		{"environment", ssh.Command{Script: `echo "$X"`, Env: map[string]string{"X": "a'b"}}, "a'b\n", 0},
		{"no trailing newline", ssh.Command{Script: "printf x"}, "x", 0},
	} {
		if out, exit := run(t, conn, tc.cmd); out != tc.out || exit != (ssh.Exit{Code: tc.code}) {
			t.Errorf("%s = %q %+v, want %q code %d", tc.name, out, exit, tc.out, tc.code)
		}
	}
	if _, err := conn.Start(t.Context(), ssh.Command{Script: "pwd", Dir: "/nonexistent"}); err == nil || !strings.Contains(err.Error(), "/nonexistent") {
		t.Errorf("missing folder = %v", err)
	}
	if _, err := conn.Start(t.Context(), ssh.Command{Script: "pwd", Dir: "relative"}); err == nil {
		t.Error("a relative folder was accepted")
	}
}

func TestLargeOutputArrivesWhole(t *testing.T) {
	_, _, conn, _ := connect(t)
	const size = 5 << 20
	out, exit := run(t, conn, ssh.Command{Script: "head -c " + strconv.Itoa(size) + " /dev/zero"})
	if len(out) != size || exit.Code != 0 {
		t.Fatalf("got %d bytes, %+v", len(out), exit)
	}
}

// A child that keeps the output open does not hold the command's answer.
func TestLeftoverChildDoesNotHoldTheAnswer(t *testing.T) {
	_, _, conn, _ := connect(t)
	start := time.Now()
	out, exit := run(t, conn, ssh.Command{Script: "sleep 30 & echo $!"})
	if exit.Code != 0 || time.Since(start) > 10*time.Second {
		t.Fatalf("answered %+v after %s", exit, time.Since(start))
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatal(err)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// Killing a command ends the whole tree it started.
func TestKillEndsTheTree(t *testing.T) {
	_, _, conn, _ := connect(t)
	p, err := conn.Start(t.Context(), ssh.Command{Script: "sleep 60 & echo $!; wait"})
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := p.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(buf[:n])))
	if err != nil {
		t.Fatal(err)
	}
	p.Kill()
	if exit := p.Wait(); exit.Signal == "" {
		t.Fatalf("exit = %+v", exit)
	}
	for deadline := time.Now().Add(3 * time.Second); alive(child); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("child %d survived", child)
		}
	}
}

// A Stop whose kill cannot land leaves the process and its channel
// alone — the owner removes the cause and asks again.
func TestStopFailureKeepsProcessThenRetry(t *testing.T) {
	s, _, conn, _ := connect(t)
	p, err := conn.Start(t.Context(), ssh.Command{Script: "echo alive; exec sleep 60"})
	if err != nil {
		t.Fatal(err)
	}
	s.BlockKill.Store(true)
	if err := p.Stop(); err == nil {
		t.Fatal("a kill the host refused reported success")
	}
	// The channel still streams and the connection still serves: the
	// failed stop touched nothing.
	buf := make([]byte, 64)
	n, err := p.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "alive") {
		t.Fatalf("after the failed stop the channel read %v %q", err, buf[:n])
	}
	if out, _ := run(t, conn, ssh.Command{Script: "echo back"}); out != "back\n" {
		t.Fatalf("after the failed stop: %q", out)
	}
	s.BlockKill.Store(false)
	if err := p.Stop(); err != nil {
		t.Fatalf("retry stop = %v", err)
	}
	if exit := p.Wait(); exit.Signal == "" {
		t.Fatalf("exit = %+v", exit)
	}
}

func TestInterrupt(t *testing.T) {
	_, _, conn, _ := connect(t)
	for _, tty := range []bool{false, true} {
		p, err := conn.Start(t.Context(), ssh.Command{Script: `trap 'echo caught; exit 3' INT; echo up; while :; do sleep 0.1; done`, TTY: tty})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(p, make([]byte, 3)); err != nil {
			t.Fatal(err)
		}
		if err := p.Interrupt(); err != nil {
			t.Fatalf("tty %v: %v", tty, err)
		}
		var out bytes.Buffer
		if exit := p.Drain(&out); exit.Code != 3 || !strings.Contains(out.String(), "caught") {
			t.Fatalf("tty %v: %+v %q", tty, exit, out.String())
		}
	}
}

func TestTerminal(t *testing.T) {
	_, _, conn, _ := connect(t)
	p, err := conn.Start(t.Context(), ssh.Command{Script: `test -t 0 && test -t 1 && echo tty; read x; echo "got $x"`, TTY: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	exit := p.Drain(&out)
	if got := out.String(); exit.Code != 0 || !strings.Contains(got, "tty") || !strings.Contains(got, "got hello") {
		t.Fatalf("%+v %q", exit, got)
	}
}

// A dropped connection is told as such, and the next call dials again.
func TestLostConnection(t *testing.T) {
	s, pool, conn, tg := connect(t)
	pidFile := filepath.Join(s.Home, "pid")
	p, err := conn.Start(t.Context(), ssh.Command{Script: "echo $$ > pid; exec sleep 60"})
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	for deadline := time.Now().Add(3 * time.Second); pid == 0; time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		if time.Now().After(deadline) {
			t.Fatal("the command never wrote its pid")
		}
	}
	defer func() { _ = syscall.Kill(pid, syscall.SIGKILL) }()
	s.Drop()
	if exit := p.Wait(); !errors.Is(exit.Err, ssh.ErrConnectionLost) {
		t.Fatalf("exit = %+v", exit)
	}
	if !alive(pid) {
		t.Fatal("the fixture no longer models a host that keeps the command running")
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		again, err := pool.Conn(t.Context(), tg)
		if err == nil && again != conn {
			if out, _ := run(t, again, ssh.Command{Script: "echo back"}); out != "back\n" {
				t.Fatalf("after reconnecting: %q", out)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no new connection: %v", err)
		}
	}
}

// A burst of calls shares one connection, and Forget ends it.
func TestOneConnectionPerTarget(t *testing.T) {
	s := sshtest.Start(t)
	pool, _, tg := pool(t, s)
	errs := make(chan error, 20)
	for range cap(errs) {
		go func() { _, err := pool.Conn(t.Context(), tg); errs <- err }()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if n := s.Dials.Load(); n != 1 {
		t.Fatalf("%d connections for one target", n)
	}
	pool.Forget(tg.ID())
	if _, err := pool.Conn(t.Context(), tg); err != nil {
		t.Fatal(err)
	}
	if n := s.Dials.Load(); n != 2 {
		t.Fatalf("%d connections after Forget, want 2", n)
	}
	pool.Close()
	if _, err := pool.Conn(t.Context(), tg); err == nil {
		t.Fatal("a closed pool dialed")
	}
}

func TestCanceledStart(t *testing.T) {
	_, _, conn, _ := connect(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := conn.Start(ctx, ssh.Command{Script: "sleep 60"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Start = %v", err)
	}
	// The connection is shared: one canceled call must not cost the others.
	if out, _ := run(t, conn, ssh.Command{Script: "echo fine"}); out != "fine\n" {
		t.Fatalf("after a canceled call: %q", out)
	}
}
