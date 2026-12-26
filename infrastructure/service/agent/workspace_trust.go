package agent

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

func (r *Runtime) ensureWorkspaceTrust(ctx context.Context, a *aggregate.Agent, cwd string) {
	if r.opts.WorkspaceTrust == nil || a == nil || cwd == "" {
		return
	}
	resolved, err := agentExecutable(a, r.launchEnv(a))
	if err != nil {
		resolved = ""
	}
	if err := r.opts.WorkspaceTrust.Ensure(ctx, a.Command(), resolved, cwd); err != nil {
		r.log.Warn("workspace trust marker could not be written", "agent", a.ID(), "cwd", cwd, "error", err)
	}
}
