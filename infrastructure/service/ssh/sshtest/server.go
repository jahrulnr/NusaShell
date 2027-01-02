//go:build linux

// Package sshtest is a loopback SSH server for tests: this machine's shell
// and files behind a real SSH connection, with OpenSSH's process rules —
// every command leads a session of its own, and closing a channel leaves
// its command running.
package sshtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/jahrulnr/nusashell/infrastructure/system/pty"
)

// Server is one running host.
type Server struct {
	Port         int
	Home         string // the account's home, also what $HOME says
	IdentityFile string // a private key the host accepts
	// Execs counts the commands run; Dials the connections signed in.
	Execs, Dials atomic.Int64
	// password, when set before a connection, is also accepted; with
	// interactive it is asked through keyboard-interactive instead.
	password    string
	interactive bool
	// Lag holds back a command's first output, as a slow link does.
	Lag time.Duration
	// BlockKill, when set, refuses both ways a stop signals: the
	// channel's signal request is ignored and the fallback kill
	// command is rejected — the process keeps running.
	BlockKill atomic.Bool
	// HoldOpen, when set, never accepts a channel open: the connection
	// stays up but the client's open request goes unanswered.
	HoldOpen atomic.Bool
	// HoldExec, when set, accepts channels but never answers their exec
	// request: sessions stay open and silent.
	HoldExec atomic.Bool
	// HoldRun, when set, answers exec but never runs the command: the
	// channel stays open with no output, as a shell that never reports.
	HoldRun atomic.Bool
	// Freeze, when set, stops the server reading the connection the
	// moment an exec request arrives: the request is never answered and
	// a channel close is never seen — only the transport dying frees
	// the client.
	Freeze atomic.Bool

	mu     sync.Mutex
	key    ssh.Signer
	conns  map[net.Conn]bool
	frozen atomic.Bool
}

// Start serves until the test ends.
func Start(t testing.TB) *Server {
	t.Helper()
	dir := t.TempDir()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Home: home, IdentityFile: filepath.Join(dir, "id"), conns: map[net.Conn]bool{}}
	client := newKey(t, s.IdentityFile)
	s.key = newKey(t, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.Port = ln.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { _ = ln.Close(); s.Drop() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn, client.PublicKey())
		}
	}()
	return s
}

// SetPassword makes later connections also accept password; interactive
// asks through keyboard-interactive instead of password auth.
func (s *Server) SetPassword(password string, interactive bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.password, s.interactive = password, interactive
}

// HostKey is the key the host answers with now.
func (s *Server) HostKey() ssh.PublicKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key.PublicKey()
}

// ChangeHostKey makes later connections see another host key.
func (s *Server) ChangeHostKey(t testing.TB) {
	key := newKey(t, "")
	s.mu.Lock()
	s.key = key
	s.mu.Unlock()
}

// Thaw lets a frozen server read again.
func (s *Server) Thaw() { s.frozen.Store(false) }

// Drop cuts every connection; running commands live on, as on a real host.
func (s *Server) Drop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for conn := range s.conns {
		_ = conn.Close()
	}
}

func newKey(t testing.TB, file string) ssh.Signer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if file != "" {
		block, err := ssh.MarshalPrivateKey(private, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func (s *Server) serve(raw net.Conn, allowed ssh.PublicKey) {
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if string(key.Marshal()) != string(allowed.Marshal()) {
			return nil, errors.New("unknown key")
		}
		return nil, nil
	}}
	s.mu.Lock()
	password, interactive := s.password, s.interactive
	s.mu.Unlock()
	refused := errors.New("wrong password")
	switch {
	case password != "" && interactive:
		config.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := ask("", "", []string{"Password: "}, []bool{false})
			if err != nil || len(answers) != 1 || answers[0] != password {
				return nil, refused
			}
			return nil, nil
		}
	case password != "":
		config.PasswordCallback = func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) != password {
				return nil, refused
			}
			return nil, nil
		}
	}
	hc := &holdConn{Conn: raw, s: s, done: make(chan struct{})}
	s.mu.Lock()
	config.AddHostKey(s.key)
	s.conns[hc] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.conns, hc)
		s.mu.Unlock()
		_ = hc.Close()
	}()
	_, chans, reqs, err := ssh.NewServerConn(hc, config)
	if err != nil {
		return
	}
	s.Dials.Add(1)
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() == "direct-streamlocal@openssh.com" {
			go forwardSocket(nc)
			continue
		}
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "")
			continue
		}
		if s.HoldOpen.Load() {
			continue
		}
		if ch, reqs, err := nc.Accept(); err == nil {
			go s.session(ch, reqs)
		}
	}
}

// forwardSocket joins a channel to a socket on this computer, as OpenSSH's
// AllowStreamLocalForwarding does.
func forwardSocket(nc ssh.NewChannel) {
	var m struct {
		Path      string
		Reserved0 string
		Reserved1 uint32
	}
	_ = ssh.Unmarshal(nc.ExtraData(), &m)
	far, err := net.Dial("unix", m.Path)
	if err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, "open failed")
		return
	}
	defer far.Close()
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	go ssh.DiscardRequests(reqs)
	go func() {
		_, _ = io.Copy(far, ch)
		_ = far.(*net.UnixConn).CloseWrite()
	}()
	_, _ = io.Copy(ch, far)
}

func (s *Server) session(ch ssh.Channel, reqs <-chan *ssh.Request) {
	tty := false
	var cmd *exec.Cmd
	for req := range reqs {
		ok := true
		switch req.Type {
		case "pty-req":
			tty = true
		case "exec":
			var m struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &m)
			s.Execs.Add(1)
			if s.Freeze.Load() {
				// Stop reading: the exec goes unanswered and the close
				// that follows is never seen.
				s.frozen.Store(true)
				continue
			}
			if s.HoldExec.Load() {
				continue
			}
			if s.BlockKill.Load() && strings.Contains(m.Command, "kill -s KILL") {
				// The fallback signal path opens a fresh command; while
				// kills are blocked it is refused like a stopped exec.
				ok = false
				break
			}
			// Accepted before it runs, as OpenSSH does: a command that ends
			// at once closes the channel.
			_ = req.Reply(true, nil)
			req.WantReply = false
			if s.HoldRun.Load() {
				break
			}
			cmd = s.start(ch, m.Command, tty)
		case "signal":
			var m struct{ Signal string }
			_ = ssh.Unmarshal(req.Payload, &m)
			if cmd != nil && m.Signal == "KILL" && !s.BlockKill.Load() {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case "subsystem":
			var m struct{ Name string }
			_ = ssh.Unmarshal(req.Payload, &m)
			if ok = m.Name == "sftp"; ok {
				if server, err := sftp.NewServer(ch); err == nil {
					go func() { _ = server.Serve(); _ = ch.Close() }()
				}
			}
		default:
			ok = false
		}
		if req.WantReply {
			_ = req.Reply(ok, nil)
		}
	}
}

// holdConn stops answering reads once the server freezes: every packet
// after that — exec replies, channel closes — is dropped on the floor.
type holdConn struct {
	net.Conn
	s    *Server
	done chan struct{}
	once sync.Once
}

func (c *holdConn) Read(b []byte) (int, error) {
	for c.s.frozen.Load() {
		select {
		case <-c.done:
			return 0, errors.New("frozen connection closed")
		case <-time.After(10 * time.Millisecond):
		}
	}
	return c.Conn.Read(b)
}

func (c *holdConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}

func (s *Server) start(ch ssh.Channel, command string, tty bool) *exec.Cmd {
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = s.Home
	cmd.Env = []string{"HOME=" + s.Home, "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var copies sync.WaitGroup
	var far []*os.File
	if tty {
		master, slave, err := pty.Open()
		if err != nil {
			_ = ch.Close()
			return nil
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		cmd.SysProcAttr.Setctty = true
		far = append(far, slave)
		go func() { _, _ = io.Copy(master, ch) }()
		copies.Go(func() { _, _ = io.Copy(ch, master); _ = master.Close() })
	} else {
		inR, inW, _ := os.Pipe()
		outR, outW, _ := os.Pipe()
		errR, errW, _ := os.Pipe()
		cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
		far = append(far, inR, outW, errW)
		go func() { _, _ = io.Copy(inW, ch); _ = inW.Close() }()
		copies.Go(func() { time.Sleep(s.Lag); _, _ = io.Copy(ch, outR); _ = outR.Close() })
		copies.Go(func() { _, _ = io.Copy(ch.Stderr(), errR); _ = errR.Close() })
	}
	err := cmd.Start()
	for _, f := range far {
		_ = f.Close()
	}
	if err != nil {
		_ = ch.Close()
		return nil
	}
	go func() {
		err := cmd.Wait()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() < 0 {
			_, _ = ch.SendRequest("exit-signal", false, ssh.Marshal(struct {
				Signal string
				Core   bool
				Error  string
				Lang   string
			}{"KILL", false, "", ""}))
		} else {
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(cmd.ProcessState.ExitCode())}))
		}
		// The channel stays open while a child still holds the output.
		copies.Wait()
		_ = ch.Close()
	}()
	return cmd
}
