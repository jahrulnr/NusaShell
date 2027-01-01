// Package ssh keeps the connections SSH threads run over: one multiplexed
// connection per saved target, carrying file access (SFTP) and commands as
// separate channels. Nothing is installed on the remote machine; it needs
// a shell — POSIX, or PowerShell on Windows — and the SFTP subsystem.
package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	dialTimeout = 15 * time.Second
	// keepaliveEvery and keepaliveWait find a dead link — a slept laptop, a
	// dropped VPN — within a minute, so the next call dials again instead
	// of waiting on a socket nobody answers.
	keepaliveEvery = 30 * time.Second
	keepaliveWait  = 15 * time.Second
)

// ErrConnectionLost ends a command whose connection dropped: nobody knows
// how it ended, and it may still be running on the target.
var ErrConnectionLost = errors.New("the SSH connection was lost; the command may still be running on the remote machine")

// ErrStopUnconfirmed ends a command whose stop could not be confirmed:
// the signals failed and the transport stayed up, so the remote process
// may still be running.
var ErrStopUnconfirmed = errors.New("the remote process could not be confirmed stopped")

// Keys reads this machine's SSH key material.
type Keys interface {
	Signers(identityFile string) ([]ssh.Signer, error)
	HostKeys(knownHostsFile string) (ssh.HostKeyCallback, error)
	Accept(address string, key ssh.PublicKey) error
}

// Pool holds at most one live connection per target.
type Pool struct {
	keys    Keys
	secrets drepo.SecretStore

	mu      sync.Mutex
	conns   map[string]*slot
	learned map[string]facts // what each target's last connect learned
	closed  bool
}

// facts are what a connect learns about the machine itself.
type facts struct {
	windows bool
	system  string
}

// slot serializes the dials of one target: a burst of calls after a drop
// makes one connection, not one each.
type slot struct {
	dial chan struct{} // cap 1
	conn *Conn         // guarded by Pool.mu
}

func NewPool(keys Keys, secrets drepo.SecretStore) *Pool {
	return &Pool{keys: keys, secrets: secrets, conns: map[string]*slot{}, learned: map[string]facts{}}
}

var _ dservice.SSHConnector = (*Pool)(nil)

// Conn answers the target's live connection, dialing when there is none.
func (p *Pool) Conn(ctx context.Context, target aggregate.SSHTarget) (*Conn, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errors.New("NusaShell is stopping")
	}
	s := p.conns[target.ID()]
	if s == nil {
		s = &slot{dial: make(chan struct{}, 1)}
		p.conns[target.ID()] = s
	}
	if s.conn.live() {
		defer p.mu.Unlock()
		return s.conn, nil
	}
	p.mu.Unlock()

	select {
	case s.dial <- struct{}{}:
		defer func() { <-s.dial }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	p.mu.Lock()
	if s.conn.live() {
		defer p.mu.Unlock()
		return s.conn, nil
	}
	p.mu.Unlock()
	conn, _, err := p.open(ctx, target)
	if err != nil {
		return nil, &dservice.SSHConnectError{Machine: target.Spec().Name, Err: err}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// Forget or Close ran while the dial was out: the settings it used are
	// no longer the target's.
	if p.closed || p.conns[target.ID()] != s {
		conn.close()
		return nil, &dservice.SSHConnectError{Machine: target.Spec().Name, Err: errors.New("its settings changed while connecting; try again")}
	}
	s.conn = conn
	return conn, nil
}

// authMethods is how to sign in to the target: its one method, with no
// fallback to another. Nothing here is sent before the host key is checked.
func (p *Pool) authMethods(ctx context.Context, target aggregate.SSHTarget) ([]ssh.AuthMethod, error) {
	spec := target.Spec()
	switch spec.Auth {
	case enum.SSHAuthPassword:
		password, err := p.secrets.Get(ctx, drepo.SSHPasswordSecretKey(target.ID()))
		if err != nil {
			return nil, fmt.Errorf("the password of this machine cannot be read; edit it and enter it again: %w", err)
		}
		// A server that asks through keyboard-interactive gets it for one
		// hidden question only, never an echoed or a second one.
		asked := false
		answer := func(_, _ string, questions []string, echoes []bool) ([]string, error) {
			switch {
			case len(questions) == 0:
				return nil, nil
			case len(questions) == 1 && !echoes[0] && !asked:
				asked = true
				return []string{password}, nil
			}
			return nil, errors.New("the server asks more than a password")
		}
		return []ssh.AuthMethod{ssh.Password(password), ssh.KeyboardInteractive(answer)}, nil
	case enum.SSHAuthPrivateKey:
		key, err := p.secrets.Get(ctx, drepo.SSHPrivateKeySecretKey(target.ID()))
		if err != nil {
			return nil, fmt.Errorf("the private key of this machine cannot be read; edit it and paste it again: %w", err)
		}
		// Most keys have no passphrase entry; a protected one without it
		// says so when parsed.
		passphrase, _ := p.secrets.Get(ctx, drepo.SSHPassphraseSecretKey(target.ID()))
		signer, err := parseKey(key, passphrase)
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}
	signers, err := p.keys.Signers(spec.IdentityFile)
	if err != nil {
		return nil, err
	}
	// The agent's keys join the file's: the named file first, since a host
	// stops listening after a few refused keys.
	if conn, err := dialAgent(); err == nil {
		context.AfterFunc(ctx, func() { _ = conn.Close() })
		if held, err := agent.NewClient(conn).Signers(); err == nil {
			if spec.IdentityFile == "" {
				signers = append(held, signers...)
			} else {
				signers = append(signers, held...)
			}
		}
	}
	if len(signers) == 0 {
		return nil, errors.New("no SSH key is available: name a key file, or add a key to ssh-agent")
	}
	return []ssh.AuthMethod{ssh.PublicKeys(signers...)}, nil
}

// parseKey reads a pasted private key. Pasting often loses the final line
// break the format needs, so one is added.
func parseKey(privateKey, passphrase string) (ssh.Signer, error) {
	raw := []byte(strings.TrimSpace(strings.ReplaceAll(privateKey, "\r\n", "\n")) + "\n")
	signer, err := ssh.ParsePrivateKey(raw)
	if _, locked := errors.AsType[*ssh.PassphraseMissingError](err); locked {
		if passphrase == "" {
			return nil, errors.New("this private key is protected by a passphrase; enter the passphrase too")
		}
		if signer, err = ssh.ParsePrivateKeyWithPassphrase(raw, []byte(passphrase)); err != nil {
			return nil, errors.New("the passphrase does not open this private key")
		}
		return signer, nil
	}
	if err != nil {
		return nil, errors.New("this is not a usable private key; paste the whole file, including its BEGIN and END lines")
	}
	return signer, nil
}

// CheckPrivateKey implements the connector port.
func (p *Pool) CheckPrivateKey(privateKey, passphrase string) error {
	_, err := parseKey(privateKey, passphrase)
	return err
}

// Forget closes a target's connection.
func (p *Pool) Forget(targetID string) {
	p.mu.Lock()
	s := p.conns[targetID]
	delete(p.conns, targetID)
	var conn *Conn
	if s != nil {
		conn = s.conn
	}
	p.mu.Unlock()
	if conn != nil {
		conn.close()
	}
}

// Close ends every connection and refuses new ones.
func (p *Pool) Close() {
	p.mu.Lock()
	p.closed = true
	conns := p.conns
	p.conns = map[string]*slot{}
	p.mu.Unlock()
	for _, s := range conns {
		if s.conn != nil {
			s.conn.close()
		}
	}
}

// Check dials the target on a connection of its own and reports what came
// of it.
func (p *Pool) Check(ctx context.Context, target aggregate.SSHTarget) dservice.SSHCheck {
	conn, hostKey, err := p.open(ctx, target)
	out := dservice.SSHCheck{HostKey: describeKey(hostKey)}
	if err != nil {
		out.State, out.Message = classify(err), err.Error()
		return out
	}
	defer conn.close()
	home := conn.home
	if conn.windows {
		home = valueobject.SFTPToWindows(home)
	}
	out.State, out.System, out.Home = dservice.SSHReady, conn.system, home
	return out
}

// Windows reports whether the target's last successful connect found a
// Windows OpenSSH server — the dialect its paths and commands speak.
// False until a connect learns it.
func (p *Pool) Windows(targetID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.learned[targetID].windows
}

// System names what the target runs, as its last successful connect
// learned it: "Linux x86_64", "Windows AMD64". "" until a connect does.
func (p *Pool) System(targetID string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.learned[targetID].system
}

// Trust stores the key the host presents now, when it is still the one the
// owner was shown.
func (p *Pool) Trust(ctx context.Context, target aggregate.SSHTarget, fingerprint string) error {
	conn, hostKey, err := p.open(ctx, target)
	if conn != nil {
		conn.close()
		return nil // already known
	}
	if classify(err) != dservice.SSHUnknownHost {
		return err
	}
	if describeKey(hostKey).Fingerprint != fingerprint {
		return errors.New("the host now answers with a different key than the one you were shown; check it again")
	}
	return p.keys.Accept(address(target.Spec()), hostKey)
}

func address(spec aggregate.SSHTargetSpec) string {
	return net.JoinHostPort(spec.Host, fmt.Sprint(spec.Port))
}

func describeKey(key ssh.PublicKey) dservice.SSHHostKey {
	if key == nil {
		return dservice.SSHHostKey{}
	}
	return dservice.SSHHostKey{Type: key.Type(), Fingerprint: ssh.FingerprintSHA256(key)}
}

// connectError carries the state a failed attempt ended in.
type connectError struct {
	state dservice.SSHState
	err   error
}

func (e *connectError) Error() string { return e.err.Error() }
func (e *connectError) Unwrap() error { return e.err }

func classify(err error) dservice.SSHState {
	if e, ok := errors.AsType[*connectError](err); ok {
		return e.state
	}
	return dservice.SSHUnreachable
}

// open dials, checks the host key, signs in, and learns what every later
// command needs. The host key is returned even when the attempt failed
// after the host presented it.
func (p *Pool) open(ctx context.Context, target aggregate.SSHTarget) (_ *Conn, hostKey ssh.PublicKey, _ error) {
	spec := target.Spec()
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	known, err := p.keys.HostKeys(spec.KnownHostsFile)
	if err != nil {
		return nil, nil, err
	}
	addr := address(spec)
	raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, &connectError{dservice.SSHUnreachable, err}
	}
	// The handshake reads the socket, not ctx.
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	// The agent signs during the handshake; its socket closes with ctx.
	methods, err := p.authMethods(ctx, target)
	if err != nil {
		stop()
		_ = raw.Close()
		return nil, nil, &connectError{dservice.SSHAuthFailed, err}
	}
	var hostErr error
	client, chans, reqs, err := ssh.NewClientConn(raw, addr, &ssh.ClientConfig{
		User: spec.Username,
		Auth: methods,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			hostKey = key
			hostErr = checkHostKey(known, hostname, remote, key)
			return hostErr
		},
		HostKeyAlgorithms: knownAlgorithms(known, addr, raw.RemoteAddr()),
		Timeout:           dialTimeout,
	})
	if err != nil {
		stop()
		_ = raw.Close()
		switch {
		case hostErr != nil:
			return nil, hostKey, hostErr
		case ctx.Err() != nil:
			return nil, hostKey, &connectError{dservice.SSHUnreachable, fmt.Errorf("the host did not finish the SSH handshake: %v", ctx.Err())}
		case strings.Contains(err.Error(), "unable to authenticate"):
			refused := "every key offered"
			switch spec.Auth {
			case enum.SSHAuthPassword:
				refused = "the password"
			case enum.SSHAuthPrivateKey:
				refused = "the stored key"
			}
			return nil, hostKey, &connectError{dservice.SSHAuthFailed, fmt.Errorf("%s refused %s for user %s", spec.Host, refused, spec.Username)}
		}
		return nil, hostKey, &connectError{dservice.SSHUnreachable, err}
	}
	c := &Conn{client: ssh.NewClient(client, chans, reqs), target: target, done: make(chan struct{})}
	// The server banner says what the machine is before any command runs:
	// OpenSSH for Windows carries its own name.
	c.windows = strings.Contains(string(c.client.ServerVersion()), "OpenSSH_for_Windows")
	go func() {
		_ = c.client.Wait()
		c.close()
	}()
	if err := c.learn(ctx); err != nil {
		stop()
		c.close()
		return nil, hostKey, &connectError{dservice.SSHUnsupported, err}
	}
	if !stop() {
		c.close()
		return nil, hostKey, &connectError{dservice.SSHUnreachable, ctx.Err()}
	}
	p.mu.Lock()
	p.learned[target.ID()] = facts{windows: c.windows, system: c.system}
	p.mu.Unlock()
	go c.keepalive()
	return c, hostKey, nil
}

// checkHostKey turns the known_hosts verdict into the two answers an owner
// can act on.
func checkHostKey(known ssh.HostKeyCallback, hostname string, remote net.Addr, key ssh.PublicKey) error {
	err := known(hostname, remote, key)
	if err == nil {
		return nil
	}
	if e, ok := errors.AsType[*knownhosts.KeyError](err); ok {
		if len(e.Want) == 0 {
			return &connectError{dservice.SSHUnknownHost, fmt.Errorf("%s is not a known host yet; its key is %s", hostname, ssh.FingerprintSHA256(key))}
		}
		return &connectError{dservice.SSHChangedHost, fmt.Errorf("the host key of %s changed (now %s, recorded in %s:%d): connecting is refused until the recorded key is corrected", hostname, ssh.FingerprintSHA256(key), e.Want[0].Filename, e.Want[0].Line)}
	}
	return &connectError{dservice.SSHChangedHost, err} // a revoked key
}

// knownAlgorithms lists the key types recorded for the host, so a host with
// several keys is asked for the one known_hosts can check. nil — nothing
// recorded — leaves the default order.
func knownAlgorithms(known ssh.HostKeyCallback, addr string, remote net.Addr) []string {
	e, ok := errors.AsType[*knownhosts.KeyError](known(addr, remote, probeKey{}))
	if !ok {
		return nil
	}
	var out []string
	for _, want := range e.Want {
		if t := want.Key.Type(); t == ssh.KeyAlgoRSA {
			out = append(out, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
		} else {
			out = append(out, t)
		}
	}
	return out
}

// probeKey is a key no host has: looking it up lists the recorded ones.
type probeKey struct{}

func (probeKey) Type() string                        { return "nusashell-probe" }
func (probeKey) Marshal() []byte                     { return []byte("nusashell-probe") }
func (probeKey) Verify([]byte, *ssh.Signature) error { return errors.New("not a key") }

// Conn is one live connection to a target.
type Conn struct {
	client *ssh.Client
	target aggregate.SSHTarget
	done   chan struct{}
	once   sync.Once

	home   string
	path   string // the login shell's PATH; a bare command channel has the short system one
	system string

	windows bool // the server is Windows OpenSSH: cmd.exe commands, drive paths
	psShell bool // its sshd DefaultShell is PowerShell, not cmd.exe

	mu   sync.Mutex
	sftp *sftp.Client
}

func (c *Conn) live() bool {
	if c == nil {
		return false
	}
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *Conn) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.client.Close()
	})
}

// Home is the remote account's home directory, in the SFTP server's own
// spelling — "/C:/Users/name" on Windows.
func (c *Conn) Home() string { return c.home }

// Windows reports whether the server is a Windows OpenSSH host.
func (c *Conn) Windows() bool { return c.windows }

// SFTP is the connection's shared file channel, opened on first use.
func (c *Conn) SFTP() (*sftp.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sftp != nil {
		return c.sftp, nil
	}
	client, err := sftp.NewClient(c.client)
	if err != nil {
		return nil, fmt.Errorf("the remote machine does not offer SFTP: %w", err)
	}
	c.sftp = client
	// The file channel can end alone; the next call opens another.
	go func() {
		_ = client.Wait()
		c.mu.Lock()
		if c.sftp == client {
			c.sftp = nil
		}
		c.mu.Unlock()
	}()
	return client, nil
}

// RealPath answers an existing path with every link in it followed.
// OpenSSH does that itself; other SFTP servers may only tidy the spelling,
// so there each part is looked at in turn.
func (c *Conn) RealPath(name string) (string, error) {
	files, err := c.SFTP()
	if err != nil {
		return "", err
	}
	// Windows' own RealPath does not resolve links, so the manual walk
	// below is the only correct answer there. SFTP reports a Windows
	// symlink but not a junction, and Lstat's mode is not trusted on a
	// Windows target: every component is asked with ReadLink instead.
	if !c.windows && strings.HasPrefix(string(c.client.ServerVersion()), "SSH-2.0-OpenSSH") {
		return files.RealPath(name)
	}
	real, rest, links := "/", strings.Split(path.Clean(name), "/"), 0
	for len(rest) > 0 {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			real = path.Dir(real)
			continue
		}
		// "/C:" is a drive root: the first real part under it proves the
		// drive exists, and the bare spelling is not a path the server
		// stats.
		if c.windows && real == "/" && valueobject.IsSFTPDrivePath("/"+part) {
			real = "/" + part
			continue
		}
		next := path.Join(real, part)
		if c.windows {
			// Windows SFTP does not report junctions (ReadLink answers only
			// symlinks), so a junction inside a folder is followed. That is
			// accepted: a thread on an SSH machine is never confined to its
			// folders — contact access refuses it — and exec there reaches
			// every path anyway.
			to, err := files.ReadLink(next)
			if err != nil {
				real = next
				continue
			}
			if links++; links > 40 {
				return "", fmt.Errorf("%s: too many links", name)
			}
			to = strings.ReplaceAll(valueobject.WindowsToSFTP(to), `\`, "/")
			if !path.IsAbs(to) {
				to = path.Join(path.Dir(next), to)
			}
			real = "/"
			rest = append(strings.Split(strings.TrimPrefix(to, "/"), "/"), rest...)
			continue
		}
		info, err := files.Lstat(next)
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			real = next
			continue
		}
		if links++; links > 40 {
			return "", fmt.Errorf("%s: too many links", name)
		}
		to, err := files.ReadLink(next)
		if err != nil {
			return "", err
		}
		if path.IsAbs(to) {
			real = "/"
		}
		rest = append(strings.Split(to, "/"), rest...)
	}
	return real, nil
}

// learn checks what a thread needs of the machine and reads the facts
// commands run with. Each value ends with a NUL: a login profile that
// prints something cannot be mistaken for one.
func (c *Conn) learn(ctx context.Context) error {
	if c.windows {
		return c.learnWindows(ctx)
	}
	out, err := c.Output(ctx, `p=$( { if command -v bash >/dev/null 2>&1; then bash -lc 'printf "\036%s" "$PATH"'; else sh -lc 'printf "\036%s" "$PATH"'; fi; } 2>/dev/null </dev/null)
printf '%s\0%s\0%s\0' "$HOME" "${p##*`+"\x1e"+`}" "$(uname -sm)"`, nil)
	if err != nil {
		return fmt.Errorf("the remote machine has no usable POSIX shell: %w", err)
	}
	facts := strings.Split(string(out), "\x00")
	if len(facts) != 4 || !strings.HasPrefix(facts[0], "/") {
		return errors.New("the remote machine has no usable POSIX shell")
	}
	c.home, c.path, c.system = facts[0], facts[1], facts[2]
	_, err = c.SFTP()
	return err
}

// learnWindows reads what a thread needs of a Windows machine: the
// account's home in the SFTP server's own spelling, the processor's name
// for the system line, and whether sshd's DefaultShell replaced cmd.exe —
// probed raw because Output already depends on the answer.
func (c *Conn) learnWindows(ctx context.Context) error {
	c.psShell = c.defaultShellIsPowerShell(ctx)
	files, err := c.SFTP()
	if err != nil {
		return err
	}
	home, err := files.Getwd()
	if err != nil {
		return fmt.Errorf("the remote machine did not report its home directory: %w", err)
	}
	arch, err := c.Output(ctx, "$env:PROCESSOR_ARCHITECTURE", nil)
	if err != nil {
		return fmt.Errorf("the remote machine has no usable PowerShell: %w", err)
	}
	c.home = home
	c.system = "Windows " + strings.TrimSpace(string(arch))
	return nil
}

// defaultShellIsPowerShell reports whether the machine's sshd DefaultShell
// registry value replaced cmd.exe. The probe runs unwrapped — Output
// already depends on the answer — on a plain session: cmd expands
// %COMSPEC%, PowerShell prints it literally.
func (c *Conn) defaultShellIsPowerShell(ctx context.Context) bool {
	s, err := c.client.NewSession()
	if err != nil {
		return false
	}
	defer s.Close()
	var out bytes.Buffer
	s.Stdout = &out
	if err := s.Run("echo %COMSPEC%"); err != nil {
		return false
	}
	return strings.Contains(out.String(), "%COMSPEC%")
}

func (c *Conn) keepalive() {
	tick := time.NewTicker(keepaliveEvery)
	defer tick.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-tick.C:
		}
		answered := make(chan error, 1)
		go func() {
			_, _, err := c.client.SendRequest("keepalive@openssh.com", true, nil)
			answered <- err
		}()
		select {
		case err := <-answered:
			if err != nil {
				c.close()
				return
			}
		case <-time.After(keepaliveWait):
			c.close()
			return
		case <-c.done:
			return
		}
	}
}
