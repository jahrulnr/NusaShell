package deliverymcp

import (
	"context"
	"encoding/json"
	"fmt"

	appcontrol "github.com/jahrulnr/nusashell/application/control"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
)

// FusionServer is the name of the fusion tool server. Unlike the other
// built-in servers it is attached only to a thread that leads a fusion:
// picking a fusion attaches it, picking a plain runtime detaches it.
const FusionServer = "fusion"

// Fusion is the "fusion" server: the lead's line to its side rooms. The
// tool names are the domain's, so the model runtime's gate and this
// server agree on which tools a lead alone is offered.
func Fusion(app *appcontrol.App) Catalog {
	sidekick := dservice.SideToolsOf(enum.RoomSidekick)
	critic := dservice.SideToolsOf(enum.RoomCritic)
	return Catalog{
		Name:    FusionServer,
		Purpose: "Hand work to this fusion's sidekick",
		Tools: []mcp.Tool{
			{Name: sidekick.Handoff, Description: oneLine(`Hand off work to your persistent sidekick and wait for its report. There
				is exactly one sidekick for this thread: its context persists across handoffs, and it works on the same
				machine and folders as you (its own shell and context window). The first call opens it; later calls
				continue the same context. The call waits until the sidekick finishes and returns status completed,
				failed, or stopped with its report. While the call waits you cannot act; do not check on the sidekick's
				work. A release and another wait can cause another model request. The wait ends early with status "running" when new input
				reaches you (answer it, then call sidekick_wait — or sidekick to redirect the work), when the sidekick
				needs the owner's permission (tell the owner), or when the sidekick asks a
				question (answer it with sidekick_answer, or take it to the owner). A configured wait window can also
				release "wait_window" — the work continues; you can end your turn or wait again. A progress-capable client may
				instead wait without a periodic window when the fusion allows it. The client may still end a call earlier.
				With wait false the call returns status "running" as soon as the brief is delivered, so you can
				end your turn. The room gets a completion with a report pointer when the sidekick finishes, or a
				request id when it asks a question or needs owner approval. Do not poll. Use sidekick_wait only
				if you want to keep the turn open. Calling this while the sidekick
				is still working folds your message into that work as an update, never a second sidekick. The message
				is the brief: goal, settled plan and exact interfaces, files not to touch, runtime state, verification
				commands with what counts as passing, edge cases, and the evidence to return.`),
				InputSchema: schema(map[string]any{
					"message": str("The brief, or an update to the running one"),
					"wait":    flag("False returns when the brief is delivered. You can end the turn and receive a completion instead of waiting. Default true."),
				}, "message")},
			{Name: sidekick.Wait, Description: oneLine(`Optionally wait for the report of the sidekick's current handoff instead of ending the turn
				and receiving a completion. Can wait again after new input, a permission, a question, or a wait_window release. Waits until the sidekick
				finishes and returns completed, failed, or stopped with the report; it ends early only for the same
				reasons. A configured wait window can release "wait_window"; call again to keep waiting. A progress-capable
				client may instead wait without a periodic window when the fusion allows it. The client may still end a call
				earlier. When the sidekick is idle it returns its last report.`),
				InputSchema: schema(map[string]any{})},
			{Name: sidekick.Stop, Description: oneLine(`Stop the sidekick's running work. Its context stays, so the next sidekick
				call continues it; files it already touched stay as they are.`),
				InputSchema: schema(map[string]any{})},
			{Name: sidekick.Answer, Description: oneLine(`Answer the question your sidekick asked — identified in its completion or a wait
				released with "waiting_on_question". Answer it yourself when the answer is yours to give: implementation,
				design inside the brief, a direction you set. When it needs the owner's decision (scope, a product
				preference, anything outside your brief), ask the owner first and answer in their words. accept carries
				content matching question.schema for a form; for mode question use {"selected":["option-id"],"custom":"text"} as allowed by answerType and allowCustom. decline refuses; cancel withdraws it. The answer is recorded as
				yours in the sidekick's thread. A permission is never answered here — it stays the owner's. 409 when the
				owner answered first.`),
				InputSchema: schema(map[string]any{
					"id":      str("Required: the question id from the completion or the release's question.id"),
					"action":  map[string]any{"type": "string", "enum": []string{"accept", "decline", "cancel"}, "description": "accept answers; decline refuses; cancel withdraws the question"},
					"content": map[string]any{"type": "object", "description": "For accept: a form answer matching question.schema, or for mode question {selected: [option IDs], custom: text} as allowed by answerType and allowCustom"},
				}, "action")},
			{Name: critic.Handoff, Description: oneLine(`Ask your critic, an independent reviewer, for one review and wait for it. The critic works in a thread of its own, on the same machine and folders as you. It never sees this conversation, so the message must stand alone: the goal, the acceptance criteria, and the plan (checkpoint plan), or what changed, why, and the test output (checkpoint result). Returns status completed with the critique, or failed or stopped: then go on without the review and tell the owner that it did not happen, and why. The wait ends early with status "running" when new input reaches you, when the critic needs the owner's permission or asks a question, or when a configured wait window ends. The review goes on: if this result carries question, answer it with critic_answer before waiting again; if a completion only names a question ID, call critic_wait to receive the question. Otherwise call critic_wait to wait again. With wait false the call returns status "running" as soon as the request is delivered, so you can do other work or end your turn; the room gets a completion when the review ends. Do not poll. The critic takes one review at a time: a call while it works is refused. Collect a review before you ask for the next one, because the next request may remove it.`),
				InputSchema: schema(map[string]any{
					"checkpoint": map[string]any{"type": "string", "enum": []string{"plan", "result"}, "description": "What is reviewed: the plan before the work starts, or the finished change"},
					"message":    str("What to review, complete on its own"),
					"wait":       flag("False returns when the request is delivered. You can end the turn and receive a completion instead of waiting. Default true."),
				}, "checkpoint", "message")},
			{Name: critic.Wait, Description: oneLine(`Wait for the review your critic is working on, after a critic call that returned status "running" or had wait false. Returns the same answer as critic, and ends early for the same reasons. When a completion only names a question ID, call this to receive the question. If a result already carries question, answer it before waiting again. When the critic is idle it returns the last review. It is refused when no review was ever asked for.`),
				InputSchema: schema(map[string]any{})},
			{Name: critic.Answer, Description: oneLine(`Answer the question your critic asked — identified in its completion or a wait released with "waiting_on_question". Answer it yourself when the answer is yours to give: implementation, design inside the brief, a direction you set. When it needs the owner's decision (scope, a product preference, anything outside your brief), ask the owner first and answer in their words. accept carries content matching question.schema for a form; for mode question use {"selected":["option-id"],"custom":"text"} as allowed by answerType and allowCustom. decline refuses; cancel withdraws it. The answer is recorded as yours in the critic's thread. A permission is never answered here — it stays the owner's. 409 when the owner answered first.`),
				InputSchema: schema(map[string]any{
					"id":      str("Required: the question id from the completion or the release's question.id"),
					"action":  map[string]any{"type": "string", "enum": []string{"accept", "decline", "cancel"}, "description": "accept answers; decline refuses; cancel withdraws the question"},
					"content": map[string]any{"type": "object", "description": "For accept: a form answer matching question.schema, or for mode question {selected: [option IDs], custom: text} as allowed by answerType and allowCustom"},
				}, "action")},
		},
		// The critic belongs to a fusion that has one: the relay's list
		// hides its tools from every other room, and the use case refuses
		// the call itself, so a stale tool list cannot reach it either.
		FilterTools: func(ctx context.Context, self string, tools []mcp.Tool) ([]mcp.Tool, error) {
			hasCritic, err := app.FusionHasCritic(ctx, self)
			if err != nil {
				return nil, err
			}
			if hasCritic {
				return tools, nil
			}
			out := make([]mcp.Tool, 0, len(tools))
			for _, t := range tools {
				if role, ok := dservice.SideOfTool(t.Name); !ok || role != enum.RoomCritic {
					out = append(out, t)
				}
			}
			return out, nil
		},
		Call: func(ctx context.Context, self, tool string, args json.RawMessage) (mcp.Result, error) {
			role, ok := dservice.SideOfTool(tool)
			if !ok {
				return mcp.Result{}, fmt.Errorf("unknown tool %q", tool)
			}
			tools := dservice.SideToolsOf(role)
			switch tool {
			case tools.Handoff:
				var in appcontrol.HandoffInput
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				return jsonResult(app.HandOff(ctx, self, role, in, mcp.KeepsAlive(ctx)))
			case tools.Wait:
				return jsonResult(app.AwaitHandoff(ctx, self, role, mcp.KeepsAlive(ctx)))
			case tools.Stop:
				return jsonResult(app.StopHandoff(ctx, self, role))
			case tools.Answer:
				var in appcontrol.AnswerInput
				if err := decode(args, &in); err != nil {
					return mcp.Result{}, err
				}
				return jsonResult(app.AnswerSide(ctx, self, role, in))
			}
			return mcp.Result{}, fmt.Errorf("unknown tool %q", tool)
		},
	}
}
