//go:build linux

package ssh

import (
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	reposshkeys "github.com/jahrulnr/nusashell/infrastructure/repository/sshkeys"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh/sshtest"
)

// A start against a host that never answers the channel open is bounded
// by startWait even when the caller never cancels; the transport is
// closed and the pool dials again on the next call.
func TestOpenWaitIsBounded(t *testing.T) {
	old := startWait
	startWait = 300 * time.Millisecond
	defer func() { startWait = old }()

	s := sshtest.Start(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")
	keys := reposshkeys.New(filepath.Join(t.TempDir(), "known_hosts"))
	if err := keys.Accept("127.0.0.1:"+strconv.Itoa(s.Port), s.HostKey()); err != nil {
		t.Fatal(err)
	}
	p := NewPool(keys, nil)
	defer p.Close()
	tg, err := aggregate.NewSSHTarget("", aggregate.SSHTargetSpec{
		Name: "box", Host: "127.0.0.1", Port: s.Port, Username: "me", IdentityFile: s.IdentityFile,
	}, time.Now(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := p.Conn(t.Context(), tg)
	if err != nil {
		t.Fatal(err)
	}
	s.HoldOpen.Store(true)

	start := time.Now()
	_, err = conn.Start(t.Context(), Command{Script: "sleep 60"})
	if err == nil {
		t.Fatal("a start against a silent open succeeded")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("Start took %s against an unanswered open", took)
	}
	if !errors.Is(err, ErrConnectionLost) {
		t.Fatalf("Start = %v, want the closed transport reported", err)
	}

	// The pool replaces the dead connection; the host answers again once
	// it stops holding opens.
	s.HoldOpen.Store(false)
	again, err := p.Conn(t.Context(), tg)
	if err != nil {
		t.Fatalf("redial after the stuck open: %v", err)
	}
	proc, err := again.Start(t.Context(), Command{Script: "echo back"})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 5)
	if _, err := io.ReadFull(proc, out); err != nil || string(out) != "back\n" {
		t.Fatalf("after redial: %q %v", out, err)
	}
}
