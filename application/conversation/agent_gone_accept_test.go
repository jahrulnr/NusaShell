package appconversation

import (
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func saveAcceptedRoom(t *testing.T, app *ConversationApp, conv *aggregate.Conversation) {
	t.Helper()
	if err := app.deps.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
}

func agentBoundRoom(t *testing.T, app *ConversationApp, id string) {
	t.Helper()
	conv, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := conv.BindAgent("fake"); err != nil {
		t.Fatal(err)
	}
	saveAcceptedRoom(t, app, conv)
}

func providerBoundRoom(t *testing.T, app *ConversationApp, id string) {
	t.Helper()
	conv, err := aggregate.NewConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	saveAcceptedRoom(t, app, conv)
}

func messageCount(t *testing.T, app *ConversationApp, convID string) int {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	return len(conv.Messages())
}

// userMessageCount counts only user-role lines: a running turn's own writes
// are assistant-side, so the count isolates what an accepted input added.
func userMessageCount(t *testing.T, app *ConversationApp, convID string) int {
	t.Helper()
	conv, err := app.deps.Convs.Load(t.Context(), convID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range conv.Messages() {
		if m.Role() == enum.RoleUser {
			n++
		}
	}
	return n
}

func relayInput() valueobject.UserInput {
	return valueobject.UserInput{
		Text:  "relayed words",
		Relay: &valueobject.Relay{ID: "r1", Label: "lead", Title: "do it"},
	}
}

func assertAgentUnavailable(t *testing.T, err error) {
	t.Helper()
	ae := apperror.As(err)
	if ae.StatusCode() != 400 || ae.Code() != "agent_unavailable" {
		t.Fatalf("err = %v (%d/%s), want 400 agent_unavailable", err, ae.StatusCode(), ae.Code())
	}
}

// A relayed prompt into an agent room whose agent was deleted is refused at
// acceptance: no line is written and nothing reaches the room's queue.
func TestEnqueueRefusesLineForGoneAgent(t *testing.T) {
	app, _, agents := agentFixtureWithRepo(t, config.NewConfig())
	ctx := t.Context()
	agentBoundRoom(t, app, "c_gone")
	if err := agents.Delete(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	before := messageCount(t, app, "c_gone")

	position, err := app.Enqueue(ctx, "c_gone", "", "", "relayed words", nil, appjob.SendOptions{
		Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginConversation},
		Relay:  &valueobject.Relay{ID: "r1", Label: "lead", Title: "do it"},
	})
	assertAgentUnavailable(t, err)
	if position != 0 {
		t.Fatalf("position = %d, want 0", position)
	}
	if got := app.QueueDepth("c_gone"); got != 0 {
		t.Fatalf("queue depth = %d, want 0", got)
	}
	if after := messageCount(t, app, "c_gone"); after != before {
		t.Fatalf("messages = %d, want unchanged %d", after, before)
	}
}

// A system event whose turn will run a missing override agent is refused the
// same way — the override wins over whatever the room stores.
func TestAcceptEventRefusesMissingOverrideAgent(t *testing.T) {
	app, _, _ := agentFixtureWithRepo(t, config.NewConfig())
	ctx := t.Context()
	providerBoundRoom(t, app, "c_plain")
	ev := valueobject.NewSystemEvent("disk.data", "disk", enum.EventRoutine, "Disk full")

	if _, err := app.AcceptEvent(ctx, "c_plain", "detail", ev, "ghost"); true {
		assertAgentUnavailable(t, err)
	}
	if after := messageCount(t, app, "c_plain"); after != 0 {
		t.Fatalf("messages = %d, want 0 — the refused event still wrote a line", after)
	}
}

// The stored agent is the effective one when no override rides: an agent room
// whose agent is gone refuses an override-less event too.
func TestAcceptEventRefusesGoneStoredAgent(t *testing.T) {
	app, _, agents := agentFixtureWithRepo(t, config.NewConfig())
	ctx := t.Context()
	agentBoundRoom(t, app, "c_gone_event")
	if err := agents.Delete(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	ev := valueobject.NewSystemEvent("disk.data", "disk", enum.EventRoutine, "Disk full")

	if _, err := app.AcceptEvent(ctx, "c_gone_event", "detail", ev, ""); true {
		assertAgentUnavailable(t, err)
	}
	if after := messageCount(t, app, "c_gone_event"); after != 0 {
		t.Fatalf("messages = %d, want 0", after)
	}
}

// A recorded steer into a live turn hits the same writer: with the agent gone
// the persist path refuses before the mailbox sees the input.
func TestSteerInputRefusesLineForGoneAgent(t *testing.T) {
	app, rt, agents := agentFixtureWithRepo(t, config.NewConfig())
	ctx := t.Context()
	rt.steerable = true
	rt.steered = make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "c_steer_gone", "", "", "wait for steer", nil, appjob.SendOptions{Agent: "fake"}, nil)
		done <- err
	}()
	waitFor(t, "the agent prompt starting", func() bool {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		return len(rt.prompts) == 1
	})
	if err := agents.Delete(ctx, "fake"); err != nil {
		t.Fatal(err)
	}
	before := userMessageCount(t, app, "c_steer_gone")

	taken, record, err := app.SteerInput(ctx, "c_steer_gone", relayInput())
	assertAgentUnavailable(t, err)
	if taken || record != nil {
		t.Fatalf("taken=%v record=%v, want neither", taken, record != nil)
	}
	if after := userMessageCount(t, app, "c_steer_gone"); after != before {
		t.Fatalf("user messages = %d, want unchanged %d", after, before)
	}
	// Release the held prompt so the turn can finish.
	rt.steered <- "done"
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the held turn never finished")
	}
}

// The gate refuses only what it can prove gone: a live agent still accepts the
// same recorded input, and a room with no agent runtime configured is
// untouched by the check.
func TestAcceptedLineStillWritesForLiveAgent(t *testing.T) {
	app, _, _ := agentFixtureWithRepo(t, config.NewConfig())
	ctx := t.Context()
	agentBoundRoom(t, app, "c_live")

	record, err := app.AcceptEvent(ctx, "c_live", "detail", valueobject.NewSystemEvent("k", "disk", enum.EventRoutine, "t"), "")
	if err != nil {
		t.Fatalf("live agent refused the event: %v", err)
	}
	if record == nil || !record.Event().Set() {
		t.Fatalf("record = %+v, want the event line", record)
	}
	if after := messageCount(t, app, "c_live"); after != 1 {
		t.Fatalf("messages = %d, want 1", after)
	}
}
