// Package proc starts a program together with everything it starts, so the
// whole family can be ended at once: llama-server runs one child per model,
// and a build runs many compilers.
package proc

import (
	"context"
	"os/exec"
	"sync"
	"time"
)

// Tree is a running program and its children.
type Tree struct {
	cmd  *exec.Cmd
	kill func()

	done chan struct{}
	err  error
}

// Start launches cmd as the head of a new family.
func Start(cmd *exec.Cmd) (*Tree, error) {
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 3 * time.Second
	}
	kill, err := start(cmd)
	if err != nil {
		return nil, err
	}
	t := &Tree{cmd: cmd, kill: sync.OnceFunc(kill), done: make(chan struct{})}
	go func() {
		t.err = cmd.Wait()
		close(t.done)
	}()
	return t, nil
}

// Pid is the head's process id.
func (t *Tree) Pid() int { return t.cmd.Process.Pid }

// Done is closed once the head has ended.
func (t *Tree) Done() <-chan struct{} { return t.done }

// Err is what the head ended with; read it after Done.
func (t *Tree) Err() error { return t.err }

// Kill ends the whole family at once.
func (t *Tree) Kill() { t.kill(); <-t.done }

// Stop asks the head to end, and ends the whole family when it does not
// within grace.
func (t *Tree) Stop(grace time.Duration) {
	interrupt(t.cmd)
	select {
	case <-t.done:
	case <-time.After(grace):
	}
	t.Kill()
}

// Run starts cmd and waits for it; a cancelled ctx ends the whole family.
func Run(ctx context.Context, cmd *exec.Cmd) error {
	t, err := Start(cmd)
	if err != nil {
		return err
	}
	select {
	case <-t.Done():
		return t.Err()
	case <-ctx.Done():
		t.Kill()
		return ctx.Err()
	}
}
