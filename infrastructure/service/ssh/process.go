package ssh

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

const (
	// startWait bounds how long a command may take to report its process
	// id, which it does before anything of its own runs.
	startWait = 20 * time.Second
	// drainWait is how long output may keep coming once the command itself
	// has exited: a child it left behind can hold the stream open.
	drainWait = 2 * time.Second
	// noiseMax bounds what a login shell may print before our first line.
	noiseMax = 64 << 10
	// cancelGrace is how long a stopped start still waits for the process
	// id, without which the command cannot be ended on the target.
	cancelGrace = 5 * time.Second
)

// Command is one process to start on the target.
type Command struct {
	Script string
	// Dir is the working directory: absolute, "~", or under "~/"; "" is
	// the home directory.
	Dir string
	// Stdin feeds the process; nil reads end of file at once. A TTY command
	// is written to through Process.Write instead.
	Stdin io.Reader
	TTY   bool
	// Env adds variables to the remote environment.
	Env map[string]string
}

// Exit is how a process ended. Err means nobody knows: the connection was
// lost, or the process was killed here.
type Exit struct {
	Code   int
	Signal string
	Err    error
}

// Process is one running command. Read drains its merged output.
type Process struct {
	conn    *Conn
	ch      ssh.Channel
	out     io.Reader
	pid     int
	tty     bool
	windows bool

	exited chan struct{} // closed once exit is known
	ended  sync.Once
	exit   Exit // read after exited
	killed sync.Once
}

// quote makes s one word for a POSIX shell.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Start runs a command and returns once it is running: its first line is
// the process id, printed before the command takes over, so stopping it
// never depends on the command's own output. sshd gives every channel a
// session of its own, which makes that id the process group too.
func (c *Conn) Start(ctx context.Context, cmd Command) (*Process, error) {
	nonce := rand.Text()
	var execLine, lead string
	if c.windows {
		if cmd.TTY {
			return nil, errors.New("tty sessions are unsupported on windows")
		}
		execLine, lead = c.windowsExec(nonce, cmd)
	} else {
		var b strings.Builder
		switch dir := cmd.Dir; {
		case dir == "" || dir == "~":
			b.WriteString("cd || exit 125\n")
		case strings.HasPrefix(dir, "~/"):
			b.WriteString(`cd "$HOME"/` + quote(dir[2:]) + " || exit 125\n")
		default:
			if !path.IsAbs(dir) {
				return nil, fmt.Errorf("remote folder %q is not an absolute path", dir)
			}
			b.WriteString("cd " + quote(dir) + " || exit 125\n")
		}
		if c.path != "" {
			b.WriteString("export PATH=" + quote(c.path) + "\n")
		}
		for k, v := range cmd.Env {
			b.WriteString("export " + k + "=" + quote(v) + "\n")
		}
		b.WriteString("exec 2>&1\n")
		if cmd.Stdin == nil && !cmd.TTY {
			b.WriteString("exec </dev/null\n")
		}
		b.WriteString(`printf '\036%s:%s\036\n' ` + nonce + ` "$$"` + "\n")
		b.WriteString("exec /bin/sh -c " + quote(cmd.Script))
		execLine = "exec /bin/sh -c " + quote(b.String())
	}

	ch, reqs, err := c.client.OpenChannel("session", nil)
	if err != nil {
		if !c.live() {
			return nil, ErrConnectionLost
		}
		return nil, fmt.Errorf("the remote machine refused another command (its limit is MaxSessions in sshd_config; end a session you no longer need): %w", err)
	}
	p := &Process{conn: c, ch: ch, tty: cmd.TTY, windows: c.windows, exited: make(chan struct{})}
	go p.watch(reqs)
	// Closing the channel leaves a command running, so a stop that comes
	// before the command reports in waits a moment for the id to kill. A
	// host that never answers has its channel closed.
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(cancelGrace, func() { _ = ch.Close() }) })
	fail := func(err error) (*Process, error) {
		stop()
		_ = ch.Close()
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case !c.live():
			return nil, ErrConnectionLost
		}
		return nil, err
	}
	if cmd.TTY {
		// Echo on, like a terminal; the size is what our own terminals open with.
		ok, err := ch.SendRequest("pty-req", true, ssh.Marshal(struct {
			Term                      string
			Cols, Rows, Width, Height uint32
			Modes                     string
		}{"dumb", 80, 24, 0, 0, "\x00"}))
		if err != nil || !ok {
			return fail(errors.New("the remote machine refused a terminal"))
		}
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	ok, err := ch.SendRequest("exec", true, ssh.Marshal(struct{ Command string }{execLine}))
	if err != nil || !ok {
		return fail(errors.New("the remote machine refused to run a command"))
	}
	if lead != "" {
		// The Windows wrapper reads its job line before it reports the
		// pid, so the line must land before the marker can.
		if _, err := ch.Write([]byte(lead)); err != nil {
			return fail(err)
		}
	}
	late := time.AfterFunc(startWait, func() { _ = ch.Close() })
	defer late.Stop()
	marker := []byte("\x1e" + nonce + ":")
	var seen []byte
	buf := make([]byte, 4096)
	for {
		n, err := ch.Read(buf)
		seen = append(seen, buf[:n]...)
		if at := bytes.Index(seen, marker); at >= 0 {
			rest := seen[at+len(marker):]
			if end := bytes.Index(rest, []byte("\x1e")); end >= 0 && bytes.IndexByte(rest[end:], '\n') >= 0 {
				p.pid, err = strconv.Atoi(string(rest[:end]))
				if err != nil || p.pid <= 1 {
					return fail(errors.New("the remote shell answered in an unexpected form"))
				}
				rest = rest[end+bytes.IndexByte(rest[end:], '\n')+1:]
				p.out = io.MultiReader(bytes.NewReader(rest), ch)
				break
			}
		}
		if err != nil || len(seen) > noiseMax {
			// The folder is the one thing our own lines can fail on; its
			// message went to stderr, which nothing merged yet.
			var note [512]byte
			got, _ := io.ReadFull(ch.Stderr(), note[:])
			select {
			case <-p.exited:
			case <-time.After(time.Second):
			}
			if p.done() && p.exit.Code == 125 {
				return fail(fmt.Errorf("the folder %s cannot be opened on the remote machine", cmp.Or(cmd.Dir, "~")))
			}
			if msg := strings.TrimSpace(string(note[:got])); msg != "" {
				return fail(fmt.Errorf("the command did not start: %s", msg))
			}
			return fail(errors.New("the command did not start"))
		}
	}
	if !stop() || ctx.Err() != nil {
		p.Kill()
		return nil, ctx.Err()
	}
	switch {
	case cmd.Stdin != nil:
		go func() {
			_, _ = io.Copy(ch, cmd.Stdin)
			_ = ch.CloseWrite()
		}()
	case c.windows:
		// The command's stdin is the channel's remainder; with nothing
		// to feed it, end of file is the honest answer.
		_ = ch.CloseWrite()
	}
	return p, nil
}

// windowsExec is the exec request and the first stdin line for a Windows
// target: the PowerShell wrapper runs the command, and its job travels on
// stdin as one base64 JSON line — {nonce, dir, env, args} — so quoting
// never crosses a shell boundary twice.
func (c *Conn) windowsExec(nonce string, cmd Command) (execLine, lead string) {
	job, _ := json.Marshal(map[string]any{
		"nonce": nonce,
		"dir":   cmd.Dir,
		"env":   cmd.Env,
		"args":  system.CmdArgs(cmd.Script),
	})
	lead = base64.StdEncoding.EncodeToString(job) + "\n"
	return c.remoteLine(powershellEncoded(windowsWrapper) + " 2>&1"), lead
}

// watch reads the channel's exit report. A channel that ends without one
// lost its connection, or was closed here.
func (p *Process) watch(reqs <-chan *ssh.Request) {
	for req := range reqs {
		switch req.Type {
		case "exit-status":
			var m struct{ Status uint32 }
			if ssh.Unmarshal(req.Payload, &m) == nil {
				p.end(Exit{Code: int(m.Status)})
			}
		case "exit-signal":
			var m struct {
				Signal string
				Core   bool
				Error  string
				Lang   string
			}
			if ssh.Unmarshal(req.Payload, &m) == nil {
				p.end(Exit{Signal: "signal: " + m.Signal})
			}
		}
		if req.WantReply {
			_ = req.Reply(false, nil)
		}
	}
	p.end(Exit{Err: ErrConnectionLost})
}

// end records the first account of how the process ended.
func (p *Process) end(exit Exit) {
	p.ended.Do(func() {
		p.exit = exit
		close(p.exited)
	})
}

// Drain copies the output to w until the process has ended and its output
// with it, and answers how it ended. A child left behind that keeps the
// output open without writing is waited for only briefly.
func (p *Process) Drain(w io.Writer) Exit {
	copied := make(chan struct{})
	moved := make(chan struct{}, 1)
	go func() {
		defer close(copied)
		buf := make([]byte, 32<<10)
		for {
			n, err := p.Read(buf)
			if n > 0 {
				_, _ = w.Write(buf[:n])
				select {
				case moved <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	exit := p.Wait()
	quiet := time.NewTimer(drainWait)
	defer quiet.Stop()
	for {
		select {
		case <-copied:
			return exit
		case <-moved:
			quiet.Reset(drainWait)
			continue
		case <-quiet.C:
		}
		// The close frees the reader once the host answers it.
		_ = p.ch.Close()
		select {
		case <-copied:
		case <-time.After(drainWait):
		}
		return exit
	}
}

func (p *Process) done() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

// Read drains stdout and stderr, merged in the order they were written.
func (p *Process) Read(b []byte) (int, error) { return p.out.Read(b) }

// Write types into a TTY command.
func (p *Process) Write(b []byte) (int, error) { return p.ch.Write(b) }

// Wait blocks until the process has ended.
func (p *Process) Wait() Exit {
	<-p.exited
	return p.exit
}

// Close drops the channel; a Read in progress ends. It does not stop the
// process — Kill does.
func (p *Process) Close() error { return p.ch.Close() }

// Interrupt sends Ctrl-C: through the terminal when there is one, else to
// the process group.
func (p *Process) Interrupt() error {
	if p.done() {
		return errors.New("the command already ended")
	}
	if p.windows {
		return errors.New("a Windows machine cannot interrupt a command; stop the session instead")
	}
	if p.tty {
		_, err := p.ch.Write([]byte{3})
		return err
	}
	if err := p.signal("INT"); err != nil {
		return p.request("INT")
	}
	return nil
}

// Kill ends the whole process group and drops the channel — the
// best-effort reaper. Closing a channel alone leaves the command
// running. The protocol's own signal request goes first, since it
// needs no further channel; a server that ignores it gets a kill
// command. The local end runs regardless: an unreachable host never
// answers, and nobody waits for it.
func (p *Process) Kill() {
	p.killed.Do(func() {
		_ = p.signalKill()
		_ = p.ch.Close()
		p.end(Exit{Signal: "signal: killed"})
	})
}

// Stop ends the process for its owner: the same kill sequence as Kill,
// but it answers whether the end was confirmed — a signal path that
// failed, or a process still running after both attempts, is an error
// and the process and its channel are left alone for a retry.
func (p *Process) Stop() error {
	return p.signalKill()
}

// signalKill runs the kill sequence both ends share: the protocol's
// signal request, then a kill command on a channel of its own for a
// server that ignores it. A confirmed exit answers nil; anything less
// is the error the caller reports.
func (p *Process) signalKill() error {
	if p.done() {
		return nil
	}
	var sigErr error
	if err := p.request("KILL"); err != nil {
		sigErr = err
	}
	select {
	case <-p.exited:
		return nil
	case <-time.After(500 * time.Millisecond):
	}
	if err := p.signal("KILL"); err != nil {
		sigErr = errors.Join(sigErr, err)
	}
	select {
	case <-p.exited:
		return nil
	case <-time.After(drainWait):
	}
	return cmp.Or(sigErr, errors.New("the remote process did not end"))
}

// request asks the server to signal the channel's process.
func (p *Process) request(name string) error {
	_, err := p.ch.SendRequest("signal", false, ssh.Marshal(struct{ Signal string }{name}))
	return err
}

// signal runs kill on a channel of its own: the process group, or the one
// process where the server gave it no group. Windows has no signals —
// taskkill ends the wrapper's whole tree, which is what /T is for.
func (p *Process) signal(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	id := strconv.Itoa(p.pid)
	if p.windows {
		_, err := p.conn.Output(ctx, "taskkill /T /F /PID "+id, nil)
		return err
	}
	_, err := p.conn.Output(ctx, "kill -s "+name+" -- -"+id+" 2>/dev/null || kill -s "+name+" "+id+" 2>/dev/null || :", nil)
	return err
}

// Output runs a script in the home directory and returns what it printed
// on stdout; a nonzero exit is an error carrying stderr.
func (c *Conn) Output(ctx context.Context, script string, stdin io.Reader) ([]byte, error) {
	s, err := c.client.NewSession()
	if err != nil {
		if !c.live() {
			return nil, ErrConnectionLost
		}
		return nil, err
	}
	defer s.Close()
	var out, errs bytes.Buffer
	s.Stdin, s.Stdout, s.Stderr = stdin, &out, &errs
	line := "exec /bin/sh -c " + quote(script)
	if !c.windows {
		stop := context.AfterFunc(ctx, func() { _ = s.Close() })
		defer stop()
		err = s.Run(line)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			if !c.live() {
				return nil, ErrConnectionLost
			}
			if msg := strings.TrimSpace(errs.String()); msg != "" {
				return nil, fmt.Errorf("%w: %s", err, msg)
			}
			return nil, err
		}
		return out.Bytes(), nil
	}
	// Closing a session leaves the process running on Windows, and sshd may
	// never report its exit, so the tree is signalled first and the wait is
	// bounded.
	line = c.remoteLine(powershellEncoded(script))
	done := make(chan error, 1)
	go func() { done <- s.Run(line) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = s.Signal(ssh.SIGKILL)
		_ = s.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		return nil, ctx.Err()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if !c.live() {
			return nil, ErrConnectionLost
		}
		if msg := strings.TrimSpace(errs.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return out.Bytes(), nil
}
