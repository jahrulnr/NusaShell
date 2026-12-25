package agent

import (
	"context"
	"strings"
)

// AgentVersion reports the agent CLI's own version by running
// `<command> --version` through run — the same process-runner shape the
// plan-usage adapter injects. env overlays the process environment (a
// PATH entry, for example); callers parse the version out of whatever the
// CLI prints.
func AgentVersion(ctx context.Context, run func(ctx context.Context, env []string, dir string, name string, args ...string) (stdout, stderr []byte, err error), env []string, command string) (string, error) {
	stdout, _, err := run(ctx, env, "", command, "--version")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(stdout)), nil
}
