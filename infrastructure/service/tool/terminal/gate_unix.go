//go:build linux || darwin || freebsd || netbsd || openbsd

package toolexec

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// procHandle carries what wait needs to end a launched command's
// descendant lifecycle safely. The command constructors arm it before
// launch so every signal path and the reaper share one gate.
type procHandle struct {
	gate *procGate
}

// procGate serializes every process-group signal against the reap.
// closed flips under mu before cmd.Wait begins, so a signal either
// lands while the leader's pid still pins the group id or is refused —
// never after a reap could have recycled it into an unrelated group.
type procGate struct {
	mu     sync.Mutex
	closed bool
	// unconfirmed records that the gate sealed without the exit
	// observer confirming the leader exited. The group id can no
	// longer be trusted, but the leader's own pid stays pinned while
	// it is unreaped, so a later signal may still fall back to the
	// leader alone — degraded cleanup, never a wrong kill.
	unconfirmed bool
	// killed records that a kill-path signal was attempted; the BSD
	// exit observer polls it between kqueue timeouts so a missed
	// NOTE_EXIT cannot hold waitExit forever.
	killed bool
}

// signal delivers sig to the leader's process group while the gate is
// open. Once sealed it refuses the group — the reap began or the group
// id may be recycled — but when the seal happened without a confirmed
// exit observation it falls back to the leader pid alone: while
// unreaped that pid cannot be recycled, so the degraded signal can
// never hit an unrelated process. It reports os.ErrProcessDone when
// the leader is already gone.
func (g *procGate) signal(cmd *exec.Cmd, sig syscall.Signal) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		if !g.unconfirmed {
			return os.ErrProcessDone
		}
		return cmd.Process.Signal(sig)
	}
	if sig != syscall.SIGKILL {
		return killGroup(cmd.Process.Pid, sig)
	}
	return g.killTree(cmd.Process.Pid)
}

// killTree ends the leader's group and every descendant that left it. The
// caller holds mu with the gate open, so the leader's pid is still pinned.
// A refused signal leaves the whole tree running for a retry.
func (g *procGate) killTree(pid int) error {
	g.killed = true
	tree := system.HoldTree(pid)
	if err := killGroup(pid, syscall.SIGKILL); err != nil {
		tree.Release()
		return err
	}
	tree.Kill()
	return nil
}

// cancel is the exec.Cancel body under the same gate, with the
// pre-setpgid fallback to the leader itself. A sealed gate answers
// os.ErrProcessDone when the exit was observed — exec then reports the
// command's real status instead of a spurious context.Canceled — and
// falls back to killing the leader by pid when observation failed, so
// a stuck wait still honors cancellation.
func (g *procGate) cancel(cmd *exec.Cmd) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		if !g.unconfirmed {
			return os.ErrProcessDone
		}
		return cmd.Process.Kill()
	}
	g.killed = true
	tree := system.HoldTree(cmd.Process.Pid)
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			// The group does not exist yet — the child has not run
			// setpgid — or is already gone. Kill the leader itself:
			// dead before exec it leaves no descendants behind.
			tree.Kill()
			return cmd.Process.Kill()
		}
		tree.Release()
		return err
	}
	tree.Kill()
	return nil
}

// seal closes signaling before cmd.Wait's reap. When the leader's exit
// was observed while its pid still pinned the group, the group gets its
// final kill here — the last signal the gate allows. An unobserved
// seal records unconfirmed so later signals degrade to the leader pid
// instead of being refused outright.
func (g *procGate) seal(pid int, observedExit bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	g.unconfirmed = !observedExit
	if observedExit {
		_ = killGroup(pid, syscall.SIGKILL)
	}
}

// interruptGroup delivers the session interrupt to the process group —
// refused once the reap began, reported as process-done like before,
// with the same leader-only fallback an unconfirmed seal allows.
func (c *localChild) interruptGroup() error {
	return c.handle.gate.signal(c.cmd, interruptSignal)
}
