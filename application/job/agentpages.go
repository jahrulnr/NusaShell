package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// agentPageReminderName is the record name the page note's reminder
// carries — namespaced like the hook records so the model reads it as
// the browser's own notice, not a tool's.
const agentPageReminderName = "browser:agent-page"

// agentPageWatchFrom answers the turn's page watch, nil when the turn has
// none.
func agentPageWatchFrom(ctx context.Context) dservice.AgentPageWatch {
	return dservice.AgentPageWatchFrom(ctx)
}

// withAgentPageWatch binds the watch on ctx.
func withAgentPageWatch(ctx context.Context, w dservice.AgentPageWatch) context.Context {
	return dservice.WithAgentPageWatch(ctx, w)
}

// startAgentPageWatch begins the turn's page watch when the room
// qualifies: a web turn of the owner's own or resident room — never a
// contact-scoped, sandboxed, side, or watch room, and never a turn on a
// remote machine, where loopback is not this host's.
func (d Deps) startAgentPageWatch(ctx context.Context, convID string, conv *aggregate.Conversation, driver EnvironmentDriver, origin valueobject.TurnOrigin, agentID string) (context.Context, dservice.AgentPageWatch) {
	if d.AgentPages == nil || origin.Kind != enum.TurnOriginWeb {
		return ctx, nil
	}
	if _, scoped := dservice.ContactAccessFrom(ctx); scoped {
		return ctx, nil
	}
	if driver != nil && driver.Machine() != "" {
		return ctx, nil
	}
	if !conv.Marks().AgentPages() {
		return ctx, nil
	}
	w := d.AgentPages.WatchAgentPages(ctx, convID, agentID)
	if w == nil {
		return ctx, nil
	}
	return withAgentPageWatch(ctx, w), w
}

// finishAgentPageWatch ends the watch when the turn does; the reply's
// file links join the turn's file candidates first, and notes the tail
// still earns wait for the room's next prompt through the held reminders.
func (d Deps) finishAgentPageWatch(convID string, conv *aggregate.Conversation, w dservice.AgentPageWatch) {
	if w == nil {
		return
	}
	if conv != nil {
		if last := conv.Last(); last != nil && last.Role() == enum.RoleAssistant && len(pendingCalls(*last)) == 0 {
			for _, link := range dservice.ExtractAgentPageFileLinks(last.Content()) {
				w.ReportFile(link)
			}
		}
	}
	w.Finish(func(body string) {
		d.HookRooms.hold(convID, []heldHookReminder{{Name: agentPageReminderName, Body: body}})
	})
}

// drainAgentPageNotes appends every page note the watch earned since the
// last drain — each as its own harness reminder, appended at the end so
// the sent prefix stays as it was. A confined turn shows its model no
// harness reminder; its notes stay on the watch for the held path.
func (d Deps) drainAgentPageNotes(ctx context.Context, convID string, conv *aggregate.Conversation) error {
	w := agentPageWatchFrom(ctx)
	if w == nil || dservice.ConfinedWorkspace(ctx) {
		return nil
	}
	for _, body := range w.TakeNotes() {
		if _, err := d.appendHookReminder(ctx, convID, conv, agentPageReminderName, body); err != nil {
			return err
		}
	}
	return nil
}

// takeHeldReminders appends what the room held for this prompt — a page
// note whose watch finished after the last turn included. A confined turn
// shows its model no harness reminder, so it takes nothing: the held notes
// wait for a turn that may read them, as takeHookContext leaves them.
func (d Deps) takeHeldReminders(ctx context.Context, convID string, conv *aggregate.Conversation) error {
	if dservice.ConfinedWorkspace(ctx) {
		return nil
	}
	for _, it := range d.HookRooms.takeHeld(convID) {
		if _, err := d.appendHookReminder(ctx, convID, conv, it.Name, it.Body); err != nil {
			return err
		}
	}
	return nil
}
