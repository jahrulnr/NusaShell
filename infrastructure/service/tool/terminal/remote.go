package toolexec

import (
	"context"
	"errors"
	"io"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/ssh"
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
var errRemoteSandbox = errors.New("a sandboxed thread cannot run commands on an SSH machine")

// Remote runs commands on an SSH target. Its sessions live in the store
// every other session lives in, so ending a thread or the server ends them
// all the same way.
type Remote struct {
	Connect func(ctx context.Context) (*ssh.Conn, error)
	Store   *SessionStore
}

var _ dservice.CommandRunner = Remote{}

func (r Remote) Run(ctx context.Context, command, workspace string, stdin io.Reader, output io.Writer) (dservice.ProcessExit, error) {
	if _, sandboxed := dservice.SandboxFrom(ctx); sandboxed {
		return dservice.ProcessExit{}, errRemoteSandbox
	}
	conn, err := r.Connect(ctx)
	if err != nil {
		return dservice.ProcessExit{}, err
	}
	p, err := conn.Start(ctx, ssh.Command{Script: command, Dir: workspace, Stdin: stdin})
	if err != nil {
		return dservice.ProcessExit{}, err
	}
	stop := context.AfterFunc(ctx, p.Kill)
	defer stop()
	exit := p.Drain(output)
	if ctx.Err() != nil && exit.Err == nil && exit.Code == 0 {
		return dservice.ProcessExit{Signal: exit.Signal, Err: ctx.Err()}, nil
	}
	return dservice.ProcessExit{Code: exit.Code, Signal: exit.Signal, Err: exit.Err}, nil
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
	return s.open(ctx, convID, req, func() (child, error) {
		conn, err := s.remote.Connect(ctx)
		if err != nil {
			return nil, err
		}
		p, err := conn.Start(ctx, ssh.Command{Script: req.Command, Dir: req.Dir, TTY: req.TTY, Env: remoteEnv})
		if err != nil {
			return nil, err
		}
		return remoteChild{p}, nil
	})
}

type remoteChild struct{ *ssh.Process }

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
