package toolexec

import (
	"context"
	"errors"
	"io"
	"sync"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/remote"
)

// remoteEnv is scrubEnv for another machine: its locale stays, since the
// names it knows are its own business.
var remoteEnv = map[string]string{
	"NO_COLOR":     "1",
	"TERM":         "dumb",
	"PAGER":        "cat",
	"GIT_PAGER":    "cat",
	"GH_PAGER":     "cat",
	"NUSASHELL_CI": "1",
}

// errRemoteSandbox refuses what cannot be confined: the sandbox is this
// machine's kernel.
var errRemoteSandbox = errors.New("a sandboxed thread cannot run commands on another machine")

// Remote runs commands on an SSH machine or in a container. Its sessions
// live in the store every other session lives in, so ending a thread or the
// server ends them all the same way.
type Remote struct {
	Start remote.Starter
	Store *SessionStore
	// Via names what carries the commands, for the owner: "SSH", "Docker".
	Via string
}

// unconfirmed is what a result says when nobody knows whether the command
// still runs.
func (r Remote) unconfirmed() string {
	return "Remote process may still be running; " + r.Via + " could not confirm it stopped.\n"
}

var _ dservice.CommandRunner = Remote{}

func (r Remote) Run(ctx context.Context, command, workspace string, stdin io.Reader, output io.Writer) (dservice.ProcessExit, error) {
	if _, sandboxed := dservice.SandboxFrom(ctx); sandboxed {
		return dservice.ProcessExit{}, errRemoteSandbox
	}
	p, err := r.Start(ctx, remote.Command{Script: command, Dir: workspace, Stdin: stdin})
	if err != nil {
		if errors.Is(err, remote.ErrStopUnconfirmed) {
			// The exec was accepted but the process never reported:
			// the remote end is unknown even though no Process exists.
			_, _ = io.WriteString(output, r.unconfirmed())
		}
		return dservice.ProcessExit{}, err
	}
	stop := context.AfterFunc(ctx, p.Kill)
	defer stop()
	probe := &lastWriter{w: output}
	exit := p.Drain(probe)
	if ctx.Err() != nil {
		if errors.Is(exit.Err, remote.ErrConnectionLost) || errors.Is(exit.Err, remote.ErrStopUnconfirmed) {
			// The remote end is unknown — the transport died or the stop
			// could not be confirmed — and the caller must hear it.
			if probe.midline() {
				_, _ = io.WriteString(output, "\n")
			}
			_, _ = io.WriteString(output, r.unconfirmed())
		}
		if exit.Err == nil && exit.Code == 0 {
			return dservice.ProcessExit{Signal: exit.Signal, Err: ctx.Err()}, nil
		}
	}
	return dservice.ProcessExit{Code: exit.Code, Signal: exit.Signal, Err: exit.Err}, nil
}

// lastWriter remembers whether the stream ended mid-line so a status
// sentence appended afterwards can start on a fresh one.
type lastWriter struct {
	mu   sync.Mutex
	w    io.Writer
	n    int
	last byte
}

func (l *lastWriter) Write(p []byte) (int, error) {
	n, err := l.w.Write(p)
	l.mu.Lock()
	if n > 0 {
		l.n += n
		l.last = p[n-1]
	}
	l.mu.Unlock()
	return n, err
}

func (l *lastWriter) midline() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.n > 0 && l.last != '\n'
}

// Sessions is the shared store with new sessions starting on the target.
func (r Remote) Sessions() dservice.TerminalSessions { return remoteSessions{r.Store, r} }

type remoteSessions struct {
	*SessionStore
	remote Remote
}

func (s remoteSessions) Open(ctx context.Context, convID string, req dservice.TerminalOpenRequest) (dservice.TerminalSession, error) {
	if _, sandboxed := dservice.SandboxFrom(ctx); sandboxed {
		return nil, errRemoteSandbox
	}
	return s.open(ctx, convID, req, true, func() (child, error) {
		p, err := s.remote.Start(ctx, remote.Command{Script: req.Command, Dir: req.Dir, TTY: req.TTY, Env: remoteEnv})
		if err != nil {
			return nil, err
		}
		return remoteChild{p}, nil
	})
}

type remoteChild struct{ remote.Process }

func (c remoteChild) Wait() dservice.ProcessExit {
	exit := c.Process.Wait()
	return dservice.ProcessExit{Code: exit.Code, Signal: exit.Signal, Err: exit.Err}
}

// Kill is the owner stop: the remote process is asked to die and a
// confirmed exit answers nil; a signal that cannot be confirmed is an
// error and leaves the process — and the session — live for a retry.
func (c remoteChild) Kill() error { return c.Process.Stop() }

// ForceKill is the best-effort reaper: the local end goes even when
// the remote signal cannot be confirmed, which is all Terminate needs.
func (c remoteChild) ForceKill() error {
	c.Process.Kill()
	return nil
}
