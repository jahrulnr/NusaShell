package job

import (
	"context"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	// computerAccessDenied refuses every computer-use tool call — look
	// included — on a turn that is not an owner room with a person
	// present: contact-scoped, automation, or without an answer surface.
	computerAccessDenied = "computer use is only available in the owner's own rooms with someone present"
	// computerApprovalDenied is the ordinary tool result a computer act
	// records when the owner did not allow it — declined, unanswered, or
	// the wait cancelled. The model reads it; the tool never ran.
	computerApprovalDenied = "The owner denied this action, so nothing was done on the screen. Do not retry it unless the owner asks."
)

// computerGate is the computer-use server's per-call policy, run before
// every execution path that could run one of its tools — the mcp_call
// proxy and a declared call. Access decides first: the turn must be an
// owner's own room with someone present, so a contact-scoped, automation,
// or surface-less turn is refused outright, look included. The acting
// tools then wait on the owner's approval through the turn's broker —
// allow_once or reject_once, never a blanket grant; anything but an
// explicit allow records the denial as an ordinary result so the model
// reads it. proceed=true means the caller executes the tool; otherwise
// out/failed are the call's recorded result, and err is an internal
// failure that fails the turn.
func (d Deps) computerGate(ctx context.Context, onEvent event.TurnEventHandler, origin valueobject.TurnOrigin, schema valueobject.ToolSchema, callID, args string) (out string, failed, proceed bool, err error) {
	if schema.MCPServer() != dservice.ComputerMCPServer {
		return "", false, true, nil
	}
	rules, scoped := dservice.ContactAccessFrom(ctx)
	// The same no-surface test ask.go applies to its owner questions:
	// no broker, no event stream to answer on, or an automation turn
	// leaves nobody to ask — the tools refuse outright there.
	noSurface := d.Elicitations == nil || !hasAnswerSurface(ctx, onEvent != nil) || origin.Kind == enum.TurnOriginAutomation
	if (scoped && !rules.Unrestricted()) || noSurface {
		return computerAccessDenied, true, false, nil
	}
	tool := strings.TrimPrefix(schema.Name(), dservice.ComputerMCPServer+"_")
	if !dservice.ComputerToolNeedsApproval(tool) {
		return "", false, true, nil
	}
	if d.Approvals == nil {
		return computerAccessDenied, true, false, nil
	}
	id, err := valueobject.NewID("apr", "")
	if err != nil {
		return "", false, false, err
	}
	req, err := valueobject.NewApprovalRequest(id.String(), callID, computerApprovalTitle(tool), args, enum.ToolActionOther, []valueobject.ApprovalOption{
		{ID: "allow", Name: "Allow", Choice: enum.ApprovalAllowOnce},
		{ID: "deny", Name: "Deny", Choice: enum.ApprovalRejectOnce},
	})
	if err != nil {
		return "", false, false, err
	}
	emit := onEvent
	if emit == nil {
		emit = func(event.TurnEvent) {}
	}
	optionID, err := d.Approvals.ask(ctx, dservice.ConversationID(ctx), req, emit)
	if err == nil && optionID == "allow" {
		return "", false, true, nil
	}
	return computerApprovalDenied, false, false, nil
}

// computerApprovalTitle is the question the owner reads for one acting
// call — the consequential variant names what it may commit.
func computerApprovalTitle(tool string) string {
	if tool == "act_consequential" {
		return "Commit something on this computer (send, buy, delete, submit, install, or change a setting)"
	}
	return "Use the mouse and keyboard on this computer"
}
