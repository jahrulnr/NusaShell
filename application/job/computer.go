package job

import (
	"context"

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
)

// computerGate is the computer-use server's per-call access check, run
// before every execution path that could run one of its tools — the
// mcp_call proxy and a declared call. It decides access only: installing
// and switching on computer use is the owner's consent, so an owner room
// with someone present runs every tool without asking, while a
// contact-scoped, automation, or surface-less turn is refused outright,
// look included. proceed=true means the caller executes the tool;
// otherwise out/failed are the call's recorded result, and err is an
// internal failure that fails the turn.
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
	return "", false, true, nil
}
