package job

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func convWith(t *testing.T, msgs ...entity.Message) *aggregate.Conversation {
	t.Helper()
	c, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		c.Append(m)
	}
	return c
}

func msg(t *testing.T, role enum.Role, content string) entity.Message {
	t.Helper()
	m, err := entity.NewMessage(role, content)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// failConversation records whether the turn had already written text when it
// died — the flag the failure surface reads to say the answer is incomplete.
func TestFailConversationMarksAfterText(t *testing.T) {
	user := msg(t, enum.RoleUser, "work")
	partial := msg(t, enum.RoleAssistant, "half an answer")

	answered := convWith(t, user, partial)
	failConversation(answered, apperror.New(500, "boom", nil))
	f, ok := answered.Failure()
	if !ok || !f.AfterText {
		t.Fatalf("failure = %+v, %v; want AfterText", f, ok)
	}

	unanswered := convWith(t, user)
	failConversation(unanswered, apperror.New(500, "boom", nil))
	f, ok = unanswered.Failure()
	if !ok || f.AfterText {
		t.Fatalf("failure = %+v, %v; want no AfterText", f, ok)
	}
}

// textThenFailSvc commits an assistant answer and then fails the call — the
// shape of a turn that wrote text before it died.
type textThenFailSvc struct{ err error }

func (s textThenFailSvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	var tr entity.TextReply
	m, err := entity.NewMessage(enum.RoleAssistant, "partial answer")
	if err != nil {
		return tr, err
	}
	tr.Message = &m
	return tr, s.err
}

// answeredFactRoom seeds room bound to gw1/m1 with a completed [user,
// assistant] exchange — the state a refused send must not read as its own
// partial answer. fail, when non-nil, leaves the room's stored failure
// behind instead of the completed outcome.
func answeredFactRoom(t *testing.T, d Deps, fail *valueobject.TurnFailure) {
	t.Helper()
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetProviderID("gw1")
	conv.SetModelID("m1")
	user, err := entity.NewUserMessage(valueobject.UserInput{Text: "work"})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := entity.NewMessage(enum.RoleAssistant, "the answer")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(user)
	conv.Append(answer)
	if fail != nil {
		conv.Fail(*fail)
	} else {
		conv.SetTerminal("completed")
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	for _, m := range []entity.Message{user, answer} {
		if _, err := d.Convs.AppendMessage(t.Context(), "room", m); err != nil {
			t.Fatal(err)
		}
	}
}

// refusedSend runs one send whose provider pick cannot resolve — a refusal
// before the user line is written — and returns the published fact.
func refusedSend(t *testing.T, d Deps) valueobject.TurnFact {
	t.Helper()
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Send{Deps: d, Ctx: t.Context(), Receipt: NewPersistenceReceipt(), ProviderID: "ghost", ModelID: "m9", Message: "hi"}
	j.Result = make(chan error, 1)
	j.Bind("room", nil)
	_ = j.Execute(t.Context())
	if err := <-j.Result; err == nil {
		t.Fatal("a send on a missing provider succeeded")
	}
	return surface.last(t)
}

// A send refused before its line is written never answered anything: the
// room's previous exchange must not leak into this turn's fact as
// afterText — the frame and the stored failure have to agree.
func TestRefusedSendPublishesNoAfterText(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	answeredFactRoom(t, d, nil)
	if fact := refusedSend(t, d); fact.AfterText {
		t.Fatal("a pre-append refusal published afterText — the previous answer is not this turn's")
	}
}

// The stale failure does not leak either: a room whose last turn failed
// after answering keeps that flag on its own record, and the next refused
// send publishes none.
func TestRefusedSendDoesNotLeakStoredAfterText(t *testing.T) {
	d := hydrationDeps(t, &selectionSpy{})
	answeredFactRoom(t, d, &valueobject.TurnFailure{
		Status: 502, Code: "upstream_error", Message: "stream broke",
		At: time.Now(), AfterText: true,
	})
	if fact := refusedSend(t, d); fact.AfterText {
		t.Fatal("a pre-append refusal published the stored failure's afterText")
	}
}

// The positive path through the real producer: the turn writes text, then
// the call fails inside runTurn — failConversation's flag reaches the fact.
func TestAnsweredTurnPublishesAfterText(t *testing.T) {
	d := hydrationDeps(t, textThenFailSvc{err: apperror.New(502, "upstream exploded", nil)})
	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	if err := send(t, d, nil, SendOptions{}); err == nil {
		t.Fatal("a failing turn reported success")
	}
	if fact := surface.last(t); !fact.AfterText {
		t.Fatal("a turn that wrote text before failing published no afterText")
	}
}
