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
