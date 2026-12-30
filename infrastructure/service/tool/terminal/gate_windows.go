//go:build windows

package toolexec

// procHandle carries the Job Object's idempotent close callback from
// launch to wait: wait invokes it before returning so descendants are
// dead with the reported exit even when the exit watcher has not been
// scheduled yet.
type procHandle struct {
	stop func()
}

// interruptGroup: Windows has no process-group signals — Interrupt
// reports unsupported, the same refusal killGroup always gave.
func (c *localChild) interruptGroup() error {
	return killGroup(c.cmd.Process.Pid, interruptSignal)
}
