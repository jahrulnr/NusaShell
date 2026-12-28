package appconversation

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
)

// An agent turn with no socket and no surface still records its tool calls:
// the scripted agent announces call-1 and then waits on the owner's
// approval, so the live record must already show the pending call while the
// turn is parked — and must be gone once the turn seals.
func TestLiveActivityFollowsAnAgentTurn(t *testing.T) {
	app, _, _ := agentFixture(t, enum.ApprovalPolicyAsk)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := app.Send(ctx, "c_live", "", "fake-smart", "look around", nil, appjob.SendOptions{Agent: "fake"}, nil)
		done <- err
	}()

	var req valueobject.ApprovalRequest
	waitFor(t, "the approval request", func() bool {
		pending := app.PendingApprovals("c_live")
		if len(pending) == 0 {
			return false
		}
		req = pending[0]
		return true
	})
	calls := app.LiveActivity("c_live")
	if len(calls) != 1 {
		t.Fatalf("live activity = %+v, want the one pending call", calls)
	}
	call := calls[0]
	if call.ID != "call-1" || call.Name != "Read files" || call.Status != "pending" {
		t.Fatalf("call = %+v", call)
	}
	if call.Description == "" || utf8.RuneCountInString(call.Description) > entity.ToolActivityMax {
		t.Fatalf("description = %q, want a bounded nonempty activity line", call.Description)
	}

	if err := app.Approve("c_live", req.ID(), "yes"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the send never finished after approval")
	}
	if got := app.LiveActivity("c_live"); len(got) != 0 {
		t.Fatalf("after the turn calls = %+v, want the room cleared", got)
	}
}

// askOwnerSvc asks one non-blocking ask_owner question on the first provider
// call — announced the way a completion adapter announces a call — then
// answers final text once the question carries its result.
type askOwnerSvc struct{ calls atomic.Int32 }

func (s *askOwnerSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, onEvent event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	if s.calls.Add(1) == 1 {
		m, err := entity.NewMessage(enum.RoleAssistant, "asking the owner")
		if err != nil {
			return tr, err
		}
		call, err := entity.NewToolCall("call_1", dservice.ToolAskOwner, `{"question":"q","answerType":"free_text","blocking":false}`, enum.TooltypeOrigin)
		if err != nil {
			return tr, err
		}
		if err := m.AddToolCall(call); err != nil {
			return tr, err
		}
		m.SetFinishReason(enum.FinishReasonToolCalls)
		tr.Message = &m
		onEvent(event.NewToolCallEvent(call))
		return tr, nil
	}
	m, _ := entity.NewMessage(enum.RoleAssistant, "done")
	m.SetFinishReason(enum.FinishReasonStop)
	tr.Message = &m
	return tr, nil
}

// LiveActivity is a subscriber, not an owner answer surface: a surface-less
// harness turn must still resolve ask_owner unattended. The live record's
// fanout handler is non-nil, so without the turn's recorded verdict the
// question would park as pending for an owner who has no surface to answer.
func TestLiveActivityIsNotAnAnswerSurface(t *testing.T) {
	prov, _ := aggregate.NewProvider("gw1", "stub", "http://unused", enum.StyleCompletion)
	prov.DisableStream()
	model, _ := entity.NewModel("m1")
	prov.SetModels([]entity.Model{model})
	providers := repoprovider.NewProviderRepository(t.TempDir(), nil)
	if err := providers.Save(t.Context(), &prov); err != nil {
		t.Fatal(err)
	}
	app := New(
		repoconversation.NewConversationRepository(t.TempDir()),
		providers,
		map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
			Services: map[enum.Style]dservice.TextModelService{enum.StyleCompletion: &askOwnerSvc{}},
		}},
		config.NewConfig(),
		nil, "", nil, nil,
		WithCredentials(testCredentials{}),
	)
	t.Cleanup(func() { _ = app.Shutdown(context.Background()) })

	result, err := app.Send(t.Context(), "c_ask", "gw1", "m1", "ping", nil, appjob.SendOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := app.deps.Convs.Load(t.Context(), result.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	var call entity.ToolCall
	for _, m := range conv.Messages() {
		for _, c := range m.ToolCalls() {
			if c.ID() == "call_1" {
				call = c
			}
		}
	}
	if call.ID() == "" {
		t.Fatal("the ask_owner call was not stored")
	}
	if out := call.Output(); !strings.Contains(out, `"outcome":"unattended"`) || strings.Contains(out, `"outcome":"pending"`) {
		t.Fatalf("ask_owner result = %q, want unattended — the live record is no answer surface", out)
	}
	if pending := app.PendingElicitations(result.ConversationID); len(pending) != 0 {
		t.Fatalf("pending elicitations = %v, want none", pending)
	}
}
