package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
)

// stoppedCommand is a command that runs until it is stopped and answers like
// exec does: with what it printed and no error.
type stoppedCommand struct {
	*hangingTool
	cause error
}

func (c *stoppedCommand) Execute(ctx context.Context, _ entity.ToolCall, _ dservice.ToolEmitter) (dservice.ToolResult, error) {
	<-ctx.Done()
	c.cause = context.Cause(ctx)
	return dservice.ToolResult{Text: "partial\n" + dservice.StopLine(c.cause, time.Second)}, nil
}

// The owner stops one running command: the event that says it can be stopped
// comes when it runs, the command learns who stopped it, and the turn goes on
// to the model's answer. Afterwards there is nothing left to stop.
func TestOwnerStopsOneCommandAndTheTurnGoesOn(t *testing.T) {
	d := Deps{Credentials: testCredentials{}, Heads: NewRoomHeads(),
		SummaryTool:  mustSummaryTool(t),
		Convs:        repoconversation.NewConversationRepository(t.TempDir()),
		Config:       config.ConversationConfig{MaxTurnStep: 4},
		RunningCalls: NewRunningCalls(),
	}
	tool := &stoppedCommand{hangingTool: newHangingTool(t, dservice.ToolExec, enum.ToolPermissionAgent)}
	bundle := EnvironmentBundle{Tools: map[string]dservice.Tool{dservice.ToolExec: tool}}
	d.Environments = map[enum.Environment]EnvironmentDriver{enum.EnvironmentLocal: bundle}
	conv := seedRoom(t, d.Convs, "room", "hi")

	if d.RunningCalls.Stop("room", "call_1") {
		t.Fatal("a call that has not started was stopped")
	}
	started := 0
	onEvent := func(ev event.TurnEvent) {
		if ev.Kind() != enum.TurnEventToolStarted {
			return
		}
		started++
		if d.RunningCalls.Stop("other", ev.ToolCall().ID()) {
			t.Error("another room's call id stopped this one")
		}
		if !d.RunningCalls.Stop("room", ev.ToolCall().ID()) {
			t.Error("the running command could not be stopped")
		}
	}
	svc := &hangThenAnswerSvc{}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := d.runTurn(ctx, "room", conv, bundle, nil, entity.Model{}, svc, onEvent, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatalf("stopping a command ended the turn: %v", err)
	}
	if started != 1 || svc.calls < 2 || !errors.Is(tool.cause, dservice.ErrCallStoppedByUser) {
		t.Fatalf("started %d times, %d provider calls, cause %v", started, svc.calls, tool.cause)
	}
	loaded, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	output := ""
	for _, m := range loaded.Messages() {
		for _, c := range m.ToolCalls() {
			output = c.Output()
		}
	}
	if output != "partial\n(interrupted by user after 1.0s — partial output above)" {
		t.Fatalf("recorded output = %q", output)
	}
	if d.RunningCalls.Stop("room", "call_1") {
		t.Fatal("a finished call was stopped")
	}
}

// Only a command says that it can be stopped by itself.
func TestOtherToolsOfferNoStop(t *testing.T) {
	for _, name := range []string{"exec_session", "write_stdin", "web_fetch", dservice.ToolSidekick, dservice.ToolAskOwner} {
		if dservice.StoppableByOwner(name) {
			t.Errorf("%s offers a stop", name)
		}
	}
}
