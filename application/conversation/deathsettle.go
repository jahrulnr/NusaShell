package appconversation

import (
	"context"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// diedToolMarker is the output a boot stamps on origin tool calls the dead
// process never settled (ADR-0005 decision 6 as amended, owner-approved
// wording). It is honest about the uncertainty: the server died before the
// tool's outcome was recorded — the call's side effect may or may not have
// happened — and stamping is precisely what keeps decision 8 standing,
// because a call with output is never re-executed by Resume.
const diedToolMarker = "interrupted — nusashell died before this tool finished"

// settleDeadTurn reconciles one room whose stored terminal is running at
// boot — a turn the previous process died under, since no worker is live
// when the boot sweep calls this. The interruption record itself needs no
// write (reads synthesize it from the stored word); what cannot be
// synthesized is the tool truth: calls left without output would render as
// pending forever and, worse, would forbid the continuation decision 8
// requires once they are honestly terminal. The stamp mirrors what the
// graceful teardown writes for a restart, with the death's own wording.
//
// Idempotent by construction: a stamped call has output, so a crash
// mid-settle leaves the rest for the next boot's pass. Storage patches are
// append-only, so no stored line is rewritten.
func (app *ConversationApp) settleDeadTurn(ctx context.Context, deps appjob.Deps, convID string) {
	conv, err := deps.Convs.Load(ctx, convID)
	if err != nil {
		return
	}
	for _, msg := range conv.Messages() {
		if msg.Role() != enum.RoleAssistant {
			continue
		}
		for _, call := range msg.ToolCalls() {
			if call.Type() != enum.TooltypeOrigin || call.HasOutput() {
				continue
			}
			if err := msg.SetToolOutput(call.ID(), diedToolMarker); err != nil {
				continue
			}
			if err := msg.SetToolFailed(call.ID(), true); err != nil {
				continue
			}
			for _, cur := range msg.ToolCalls() {
				if cur.ID() == call.ID() {
					// A patch failure leaves the call honestly pending; the
					// next boot retries it, and the tail gate still refuses
					// the unsafe resume in the meantime.
					_ = deps.Convs.UpdateToolCallOutput(ctx, convID, cur)
					break
				}
			}
		}
	}
}
