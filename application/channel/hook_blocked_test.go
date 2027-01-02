package appchannel

import (
	appcombo "github.com/jahrulnr/nusashell/application/combo"
	"strings"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// A hook that blocked a contact's message (ADR-0023 §6) tells the chat only
// that it could not be handled: the reason and the hook's output stay with
// the owner.
func TestHookBlockedTellsTheContactNothingButTheOutcome(t *testing.T) {
	e := newGuardE2E(t, func(string, string) stubAnswer { return stubAnswer{choice: "allow", confidence: new(0.9)} }, "unused", "unused")
	chat, err := valueobject.NewChatRef("telegram", "42", "")
	if err != nil {
		t.Fatal(err)
	}
	e.app.replyTurnError(t.Context(), chat, apperror.NewCoded(422, appjob.CodeHookBlocked, "A hook blocked this message: the owner's secret policy", nil))
	got := e.ch.take()
	if len(got) != 1 || got[0] != "42: That message could not be handled." {
		t.Fatalf("chat got %q", got)
	}
	if strings.Contains(strings.Join(got, " "), "secret policy") {
		t.Fatalf("the reason reached the contact: %q", got)
	}
}

// A steered message a hook refused gets the same one line, though the turn
// that took it goes on.
func TestHookRefusedSteerTellsTheChat(t *testing.T) {
	e := newGuardE2E(t, func(string, string) stubAnswer { return stubAnswer{choice: "allow", confidence: new(0.9)} }, "unused", "unused")
	e.app.Refused(valueobject.ChatSource{Channel: "telegram"})
	e.app.Refused(valueobject.ChatSource{Channel: "telegram", Actor: &valueobject.ChannelActor{ChatID: "42"}})
	var got []string
	for deadline := time.Now().Add(5 * time.Second); len(got) == 0 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		got = e.ch.take()
	}
	if len(got) != 1 || got[0] != "42: "+hookRefusedText {
		t.Fatalf("chat got %q", got)
	}
}

// A combo nobody answered for tells the chat to try again, and keeps which
// models were asked for the owner.
func TestExhaustedComboTellsTheChatNoModels(t *testing.T) {
	e := newGuardE2E(t, func(string, string) stubAnswer { return stubAnswer{choice: "allow", confidence: new(0.9)} }, "unused", "unused")
	chat, err := valueobject.NewChatRef("telegram", "42", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{appcombo.CodeExhausted, appcombo.CodeUnavailable} {
		e.app.replyTurnError(t.Context(), chat, apperror.NewCoded(503, code, "None of the models in “Secret plan” could answer: acme/m ran out of quota.", nil))
		if got := e.ch.take(); len(got) != 1 || got[0] != "42: "+comboSilentText {
			t.Fatalf("%s: chat got %q", code, got)
		}
	}
}
