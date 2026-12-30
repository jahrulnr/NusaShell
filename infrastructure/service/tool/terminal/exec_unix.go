//go:build linux || darwin || freebsd || netbsd || openbsd

package toolexec

import (
	"context"
	"os/exec"
	"syscall"
)

// ShellCommand runs command via sh -c. The returned handle arms the
// process-group gate every signal path and the reaper share.
func ShellCommand(ctx context.Context, command string) (*exec.Cmd, *procHandle) {
	cmd := exec.CommandContext(ctx, shProgram(), "-c", command)
	return cmd, ownProcessGroup(cmd)
}

// ownProcessGroup gives cmd its own process group so Cancel can SIGKILL
// the whole tree — a plain Process.Kill would only reap the shell and
// orphan whatever it spawned. The sandboxed path applies the same helper
// so the confined and unconfined runs cannot drift. The gate it returns
// serializes every group signal against the reap wait performs: it
// closes before cmd.Wait, so no signal can land on a recycled group id.
func ownProcessGroup(cmd *exec.Cmd) *procHandle {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	h := &procHandle{gate: &procGate{}}
	cmd.Cancel = func() error { return h.gate.cancel(cmd) }
	return h
}

// launch starts cmd. The process group ownProcessGroup gave it is the
// descendant boundary wait reaps through — there is no resource limit
// and no supervisor probe. The handle needs nothing here: the gate was
// armed at construction.
func launch(cmd *exec.Cmd, _ *procHandle) error {
	return cmd.Start()
}

// wait ends the command's lifecycle and returns its exit. It observes
// the leader's exit without reaping it, seals the gate — closing every
// signal path before the reap — and kills the process group while the
// leader's pid still pins the group id, since a reaped pid could be
// recycled into an unrelated group. Only then does cmd.Wait reap and
// drain the pipes. A descendant that left the group (setsid, its own
// setpgid) is outside this guarantee. When the exit cannot be observed
// the kill is skipped but the gate still seals: signaling a group whose
// leader may still run — or whose id may be recycled — is worse than
// leaking its descendants.
func wait(cmd *exec.Cmd, h *procHandle) error {
	pid := cmd.Process.Pid
	observed := waitExit(h.gate, pid)
	h.gate.seal(pid, observed)
	return cmd.Wait()
}

// sandboxShell is the shell a sandboxed exec runs under (ADR-0019 §3), the
// same one the unconfined path uses.
func sandboxShell(command string) (string, []string) {
	return "sh", []string{"-c", command}
}
