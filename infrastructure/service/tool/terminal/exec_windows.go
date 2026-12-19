package toolexec

import (
	"context"
	"os/exec"
)

// shellCommand runs command via cmd /C. CommandContext's default Cancel
// kills only the immediate process — Windows has no portable
// process-group kill — but a supervised workload's Job Object reaps the
// descendants after the leader exits.
func shellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "cmd", "/C", command)
}

// ownProcessGroup is a no-op on Windows: there is no portable process-group
// kill, so the sandboxed path gets the same (default) cancellation the
// unconfined one does, and the workload Job Object reaps descendants.
func ownProcessGroup(*exec.Cmd) {}
