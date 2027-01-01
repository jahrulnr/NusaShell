package docker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/service/remote"
)

const (
	// startWait bounds how long a command may take to report its process
	// id, which it does before anything of its own runs.
	startWait = 30 * time.Second
	// noiseMax bounds what may come before that report.
	noiseMax = 64 << 10
)

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Box is a running container a thread works in.
type Box struct {
	c    *client
	name string
	home *home
	env  map[string]string
}

// home is what a look inside told about the container's own user.
type home struct {
	dir    string
	owner  string // uid:gid
	system string
}

// Box opens a container that runs. env goes to every command, secrets
// included, and is never written into the container's settings.
func (e *Engine) Box(ctx context.Context, rec aggregate.DockerContainer, env map[string]string) (*Box, error) {
	c, err := e.client(ctx, rec.Endpoint())
	if err != nil {
		return nil, err
	}
	b := &Box{c: c, name: containerName(rec.ID()), env: env}
	e.mu.Lock()
	b.home = e.homes[rec.ID()]
	e.mu.Unlock()
	if b.home != nil {
		return b, nil
	}
	out, err := b.Output(ctx, `printf '%s\n' "${HOME:-/}" "$(id -u):$(id -g)" "$(uname -sm)"
[ -r /etc/os-release ] && . /etc/os-release && printf '%s\n' "$PRETTY_NAME"
exit 0`, nil)
	if err != nil {
		return nil, err
	}
	lines := strings.SplitN(string(out), "\n", 5)
	if len(lines) < 4 {
		return nil, errors.New("the container's shell answered in an unexpected form")
	}
	b.home = &home{dir: lines[0], owner: lines[1], system: lines[2]}
	if name := strings.TrimSpace(lines[3]); name != "" {
		b.home.system = name + ", " + lines[2]
	}
	e.mu.Lock()
	e.homes[rec.ID()] = b.home
	e.mu.Unlock()
	return b, nil
}

// System names what a container runs, "" before the first look inside.
func (e *Engine) System(containerID string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if h := e.homes[containerID]; h != nil {
		return h.system
	}
	return ""
}

func (b *Box) Home() string  { return b.home.dir }
func (b *Box) Windows() bool { return false }

type execConfig struct {
	AttachStdin  bool
	AttachStdout bool
	AttachStderr bool
	Tty          bool     `json:",omitempty"`
	ConsoleSize  []int    `json:",omitempty"`
	Env          []string `json:",omitempty"`
	Cmd          []string
	User         string `json:",omitempty"`
	WorkingDir   string `json:",omitempty"`
}

// stream is one exec's connection: what it prints, and its stdin.
type stream struct {
	c    *client
	id   string
	conn halfCloser
	r    io.Reader
}

// exec starts cmd in the container. errs takes stderr of a command without
// a terminal; nil merges it.
func (b *Box) exec(ctx context.Context, cfg execConfig, errs io.Writer) (*stream, error) {
	cfg.AttachStdout, cfg.AttachStderr = true, true
	var created struct{ Id string }
	if err := b.c.call(ctx, http.MethodPost, "/containers/"+b.name+"/exec", nil, cfg, &created); err != nil {
		return nil, explain(err)
	}
	conn, r, err := b.c.hijack(ctx, "/exec/"+created.Id+"/start", map[string]any{"Detach": false, "Tty": cfg.Tty, "ConsoleSize": cfg.ConsoleSize})
	if err != nil {
		return nil, explain(err)
	}
	s := &stream{c: b.c, id: created.Id, conn: conn, r: r}
	if !cfg.Tty {
		s.r = &demux{r: r, errs: errs}
	}
	return s, nil
}

// ended asks how the command finished once its stream closed. Docker closes
// the stream a moment before it knows the code.
func (s *stream) ended() remote.Exit {
	for wait := 5 * time.Millisecond; ; wait = min(wait*2, 250*time.Millisecond) {
		ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
		var st struct {
			Running  bool
			ExitCode *int
		}
		err := s.c.call(ctx, http.MethodGet, "/exec/"+s.id+"/json", nil, nil, &st)
		cancel()
		switch {
		case err != nil:
			return remote.Exit{Err: remote.ErrConnectionLost}
		case !st.Running && st.ExitCode != nil:
			return remote.Exit{Code: *st.ExitCode}
		case wait >= 250*time.Millisecond:
			// The stream is gone and the command is not: the connection
			// dropped.
			return remote.Exit{Err: remote.ErrConnectionLost}
		}
		time.Sleep(wait)
	}
}

// demux reads the frames Docker wraps the output of a command without a
// terminal in.
type demux struct {
	r    io.Reader
	errs io.Writer
	left int
	kind byte
}

func (d *demux) Read(p []byte) (int, error) {
	for {
		for d.left == 0 {
			var head [8]byte
			if _, err := io.ReadFull(d.r, head[:]); err != nil {
				if errors.Is(err, io.ErrUnexpectedEOF) {
					err = io.EOF
				}
				return 0, err
			}
			d.kind, d.left = head[0], int(binary.BigEndian.Uint32(head[4:]))
		}
		n, err := d.r.Read(p[:min(len(p), d.left)])
		d.left -= n
		if d.kind == 2 && d.errs != nil {
			_, _ = d.errs.Write(p[:n])
			if err != nil {
				return 0, err
			}
			continue
		}
		return n, err
	}
}

// environ is the container's extra variables with cmd's over them.
func (b *Box) environ(more map[string]string) []string {
	out := make([]string, 0, len(b.env)+len(more))
	for k, v := range b.env {
		if _, over := more[k]; !over {
			out = append(out, k+"="+v)
		}
	}
	for k, v := range more {
		out = append(out, k+"="+v)
	}
	return out
}

// Output runs a script in the container and answers its stdout; a nonzero
// exit is an error carrying stderr.
func (b *Box) Output(ctx context.Context, script string, stdin io.Reader) ([]byte, error) {
	return b.outputAs(ctx, "", script, stdin)
}

func (b *Box) outputAs(ctx context.Context, user, script string, stdin io.Reader) ([]byte, error) {
	var out bytes.Buffer
	var errs tail
	s, err := b.exec(ctx, execConfig{AttachStdin: stdin != nil, User: user, Cmd: []string{"/bin/sh", "-c", script}}, &errs)
	if err != nil {
		return nil, err
	}
	defer s.conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = s.conn.Close() })
	defer stop()
	if stdin != nil {
		go func() {
			_, _ = io.Copy(s.conn, stdin)
			_ = s.conn.CloseWrite()
		}()
	}
	_, _ = io.Copy(&out, s.r)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	exit := s.ended()
	if exit.Err != nil {
		return nil, exit.Err
	}
	if exit.Code != 0 {
		return nil, &exitError{exit.Code, errs.String()}
	}
	return out.Bytes(), nil
}

// exitError is a script that ended with a code of its own.
type exitError struct {
	code   int
	stderr string
}

func (e *exitError) Error() string {
	return cmp.Or(e.stderr, "exit status "+strconv.Itoa(e.code))
}

// Process is one running command in a container. Read drains its merged
// output.
type Process struct {
	box *Box
	s   *stream
	out io.Reader
	pid int
	tty bool

	exited chan struct{}
	ended  sync.Once
	exit   remote.Exit
	killed sync.Once
	killer atomic.Bool // a kill was sent from here
}

var _ remote.Process = (*Process)(nil)

// Start runs a command and returns once it is running: its first line is
// its process id, which is the id of its group too, because Docker gives
// every command a session of its own.
func (b *Box) Start(ctx context.Context, cmd remote.Command) (*Process, error) {
	var script strings.Builder
	switch dir := cmd.Dir; {
	case dir == "" || dir == "~":
		script.WriteString("cd || exit 125\n")
	case strings.HasPrefix(dir, "~/"):
		script.WriteString(`cd "$HOME"/` + quote(dir[2:]) + " || exit 125\n")
	default:
		if !path.IsAbs(dir) {
			return nil, fmt.Errorf("the folder %q is not an absolute path in the container", dir)
		}
		script.WriteString("cd " + quote(dir) + " || exit 125\n")
	}
	nonce := rand.Text()
	script.WriteString("exec 2>&1\n")
	script.WriteString(`printf '\036%s:%s\036\n' ` + nonce + ` "$$"` + "\n")
	script.WriteString("exec /bin/sh -c " + quote(cmd.Script))
	cfg := execConfig{AttachStdin: cmd.Stdin != nil || cmd.TTY, Tty: cmd.TTY, Env: b.environ(cmd.Env), Cmd: []string{"/bin/sh", "-c", script.String()}}
	if cmd.TTY {
		cfg.ConsoleSize = []int{24, 80}
	}
	startCtx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	s, err := b.exec(startCtx, cfg, nil)
	if err != nil {
		return nil, err
	}
	p := &Process{box: b, s: s, tty: cmd.TTY, exited: make(chan struct{})}
	stop := context.AfterFunc(startCtx, func() { _ = s.conn.Close() })
	out, pid, err := readPid(s.r, nonce)
	if err != nil || !stop() {
		stop()
		_ = s.conn.Close()
		if pid > 0 {
			p.pid = pid
			if p.signal("KILL") != nil {
				return nil, errors.Join(context.Cause(startCtx), remote.ErrStopUnconfirmed)
			}
		}
		if ctx.Err() != nil {
			if pid == 0 {
				// It was asked for and never reported in.
				return nil, errors.Join(ctx.Err(), remote.ErrStopUnconfirmed)
			}
			return nil, ctx.Err()
		}
		if startCtx.Err() != nil {
			return nil, errors.New("the container did not start the command in time")
		}
		if exit := s.ended(); exit.Code == 125 && exit.Err == nil {
			return nil, fmt.Errorf("the folder %s cannot be opened in the container", cmp.Or(cmd.Dir, "~"))
		}
		return nil, explain(err)
	}
	p.pid = pid
	p.out = &finisher{r: out, done: func() {
		exit := s.ended()
		if exit.Code == 137 && p.killer.Load() {
			exit = remote.Exit{Signal: "signal: killed"}
		}
		p.end(exit)
	}}
	if cmd.Stdin != nil {
		go func() {
			_, _ = io.Copy(s.conn, cmd.Stdin)
			_ = s.conn.CloseWrite()
		}()
	}
	// A command nobody reads still ends: its stream is read ahead by
	// whoever waits for it.
	return p, nil
}

// readPid takes the report off the front of the output.
func readPid(r io.Reader, nonce string) (io.Reader, int, error) {
	marker := []byte("\x1e" + nonce + ":")
	var seen []byte
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		seen = append(seen, buf[:n]...)
		if _, rest, ok := bytes.Cut(seen, marker); ok {
			if id, after, ok := bytes.Cut(rest, []byte("\x1e")); ok && bytes.IndexByte(after, '\n') >= 0 {
				pid, convErr := strconv.Atoi(string(id))
				if convErr != nil || pid <= 1 {
					return nil, 0, errors.New("the container's shell answered in an unexpected form")
				}
				_, after, _ = bytes.Cut(after, []byte("\n"))
				return io.MultiReader(bytes.NewReader(bytes.Clone(after)), r), pid, nil
			}
		}
		if err != nil || len(seen) > noiseMax {
			msg := strings.TrimSpace(string(seen))
			if msg == "" && err != nil && !errors.Is(err, io.EOF) {
				msg = err.Error()
			}
			return nil, 0, fmt.Errorf("the command did not start: %s", cmp.Or(msg, "the container closed it"))
		}
	}
}

// finisher calls done once its reader has ended.
type finisher struct {
	r    io.Reader
	done func()
	once sync.Once
}

func (f *finisher) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err != nil {
		f.once.Do(f.done)
		if !errors.Is(err, io.EOF) {
			err = io.EOF // why it ended is in the exit
		}
	}
	return n, err
}

func (p *Process) end(exit remote.Exit) {
	p.ended.Do(func() {
		p.exit = exit
		close(p.exited)
	})
}

func (p *Process) done() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

func (p *Process) Read(b []byte) (int, error) { return p.out.Read(b) }

func (p *Process) Write(b []byte) (int, error) { return p.s.conn.Write(b) }

// Wait blocks until the process has ended, which its stream tells: someone
// has to read it.
func (p *Process) Wait() remote.Exit {
	<-p.exited
	return p.exit
}

func (p *Process) Drain(w io.Writer) remote.Exit {
	hangUp := func() { _ = p.s.conn.Close() }
	exit := remote.Drain(p, w, p.Wait, hangUp, hangUp)
	if exit.Err == nil && exit.Code == 137 && p.box.starved() {
		_, _ = io.WriteString(w, "\nThe container ran out of memory, and its kernel stopped this command.\n")
	}
	_ = p.s.conn.Close()
	return exit
}

// Interrupt sends Ctrl-C: through the terminal when there is one, else to
// the process group.
func (p *Process) Interrupt() error {
	if p.done() {
		return errors.New("the command already ended")
	}
	if p.tty {
		_, err := p.s.conn.Write([]byte{3})
		return err
	}
	return p.signal("INT")
}

func (p *Process) Kill() {
	p.killed.Do(func() {
		if err := p.Stop(); err != nil {
			p.end(remote.Exit{Err: errors.Join(remote.ErrStopUnconfirmed, err)})
		} else {
			p.end(remote.Exit{Signal: "signal: killed"})
		}
		_ = p.s.conn.Close()
	})
}

func (p *Process) Stop() error {
	if p.done() {
		return p.exit.Err
	}
	return p.signal("KILL")
}

// signal reaches the whole group, as root: the command may have changed its
// user. A group that is already gone is a success.
func (p *Process) signal(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	id := strconv.Itoa(p.pid)
	script := "kill -s " + name + " -- -" + id + " 2>/dev/null || kill -s " + name + " " + id + " 2>/dev/null || :"
	if name == "KILL" {
		p.killer.Store(true)
		// The group counts as ended once nothing of it is left running.
		script += "\nfor i in 1 2 3 4 5 6 7 8 9 10; do kill -0 -- -" + id + " 2>/dev/null || exit 0; sleep 0.1 2>/dev/null || sleep 1; done; exit 1"
	}
	_, err := p.box.outputAs(ctx, "0", script, nil)
	if gone(err) {
		return nil // the container itself stopped, and everything with it
	}
	return err
}

// starved reports whether the kernel has stopped something in the container
// for want of memory. Exit code 137 alone does not tell that from a kill.
func (b *Box) starved() bool {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	out, err := b.outputAs(ctx, "", `cat /sys/fs/cgroup/memory.events /sys/fs/cgroup/memory/memory.oom_control 2>/dev/null; :`, nil)
	_, count, found := strings.Cut(string(out), "oom_kill ")
	return err == nil && found && !strings.HasPrefix(count, "0")
}

// gone reports an answer that means the container does not run.
func gone(err error) bool {
	s := statusOf(err)
	return s == http.StatusNotFound || s == http.StatusConflict
}

// Resize tells a terminal its new size.
func (p *Process) Resize(cols, rows int) error {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	return p.box.c.call(ctx, http.MethodPost, "/exec/"+p.s.id+"/resize",
		url.Values{"w": {strconv.Itoa(cols)}, "h": {strconv.Itoa(rows)}}, nil, nil)
}
