package deliverymcp

import (
	"context"
	"encoding/json"
	"fmt"

	appcontrol "github.com/jahrulnr/nusashell/application/control"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// FusionServer is the name of the fusion tool server. Unlike the other
// built-in servers it is attached only to a thread that leads a fusion:
// picking a fusion attaches it, picking a plain runtime detaches it.
const FusionServer = "fusion"

// Fusion is the "fusion" server: the lead's line to its one persistent
// sidekick. The tool names are the job's, so the model runtime's gate and
// this server agree on which tools a lead alone is offered.
func Fusion(app *appcontrol.App) Catalog {
	sidekick, wait, stop := appjob.FusionTools[0], appjob.FusionTools[1], appjob.FusionTools[2]
	return Catalog{
		Name:    FusionServer,
		Purpose: "Hand work to this fusion's sidekick",
		Tools: []mcp.Tool{
			{Name: sidekick, Description: oneLine(`Hand off work to your persistent sidekick. There is exactly one sidekick for
				this thread: its context persists across handoffs, and it works on the same machine and folders as you (its own
				shell and context window). The first call opens it; later calls continue the same context. With block true
				(the default) the call waits and returns the sidekick's report; past about 100 seconds it returns status
				"running" — call sidekick_wait to keep waiting. With block false it returns at once; collect the report with
				sidekick_wait. Calling this while the sidekick is still working folds your message into that work as an
				update, never a second sidekick. The message is the brief: goal, settled plan and exact interfaces, files
				not to touch, runtime state, verification commands with what counts as passing, edge cases, and the
				evidence to return.`),
				InputSchema: schema(map[string]any{
					"message": str("The brief, or an update to the running one"),
					"block":   flag("Wait for the report (default true)"),
				}, "message")},
			{Name: wait, Description: oneLine(`Wait for the report of the sidekick's current handoff — after a non-blocking
				sidekick call, or one that answered "running". Returns status completed, failed, or stopped with the report,
				or "running" with its recent activity when the wait ends first; call again to keep waiting. Never assume the
				work is done before a report arrives.`),
				InputSchema: schema(map[string]any{"timeoutSeconds": num("1 to 100, default 100")})},
			{Name: stop, Description: oneLine(`Stop the sidekick's running work. Its context stays, so the next sidekick
				call continues it; files it already touched stay as they are.`),
				InputSchema: schema(map[string]any{})},
		},
		Call: func(ctx context.Context, self, tool string, args json.RawMessage) (mcp.Result, error) {
			switch tool {
			case sidekick:
				var in appcontrol.HandoffInput
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				return jsonResult(app.Sidekick(ctx, self, in))
			case wait:
				var in appcontrol.SidekickWaitInput
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				return jsonResult(app.SidekickWait(ctx, self, in))
			case stop:
				return jsonResult(app.SidekickStop(ctx, self))
			}
			return mcp.Result{}, fmt.Errorf("unknown tool %q", tool)
		},
	}
}
