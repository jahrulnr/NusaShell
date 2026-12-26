package entity

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestNewUserMessageRefusesBareOrigin(t *testing.T) {
	for _, origin := range []enum.TurnOriginKind{enum.TurnOriginConversation, enum.TurnOriginAutomation, enum.TurnOriginBoard} {
		if _, err := NewUserMessage(valueobject.UserInput{Text: "hi", Origin: origin}); err == nil {
			t.Fatalf("origin %s without a record was accepted", origin)
		}
	}
	if _, err := NewUserMessage(valueobject.UserInput{Text: "hi", Origin: enum.TurnOriginAutomation, SystemPayload: true}); err != nil {
		t.Fatalf("system payload with automation origin: %v", err)
	}
}

func TestDispatchLineIsNotOwner(t *testing.T) {
	d := valueobject.NewAutomationDispatch("au_1", "WEC CVE watch")
	m, err := NewUserMessage(valueobject.UserInput{Text: "run", Dispatch: &d, Origin: enum.TurnOriginAutomation})
	if err != nil {
		t.Fatal(err)
	}
	if m.UserType() != enum.LLMUserTypeDispatch || m.Editable() || m.UserType().OwnerInput() || m.OwnerChat() {
		t.Fatalf("dispatch line type=%s editable=%v owner=%v chat=%v", m.UserType(), m.Editable(), m.UserType().OwnerInput(), m.OwnerChat())
	}
	if m.From() != `automation "WEC CVE watch" (au_1)` {
		t.Fatalf("from = %q", m.From())
	}
}

func TestFromTable(t *testing.T) {
	owner, _ := NewUserMessage(valueobject.UserInput{Text: "hi"})
	if owner.From() != "owner" {
		t.Fatalf("owner = %q", owner.From())
	}
	chat := valueobject.NewChatSource("whatsapp", "", false, "", 0)
	line, _ := NewUserMessage(valueobject.UserInput{Text: "hi", Chat: &chat})
	if line.From() != "someone on WhatsApp" {
		t.Fatalf("chat = %q", line.From())
	}
	relay := valueobject.NewRelay("c_1", "lion", "Heartbeat runs")
	line, _ = NewUserMessage(valueobject.UserInput{Text: "hi", Relay: &relay, Origin: enum.TurnOriginConversation})
	if line.From() != "thread @lion Heartbeat runs (c_1)" {
		t.Fatalf("relay = %q", line.From())
	}
	relay.Worker = true
	line.SetRelay(relay)
	if line.From() != "parent thread @lion Heartbeat runs (c_1)" {
		t.Fatalf("worker = %q", line.From())
	}
	relay.Worker, relay.Resident = false, true
	line.SetRelay(relay)
	if line.From() != "NusaBoss (c_1)" {
		t.Fatalf("resident = %q", line.From())
	}
	bare, _ := NewMessage(enum.RoleUser, "hi")
	bare.SetUserType(enum.LLMUserTypeRelay)
	if bare.From() != "another thread" {
		t.Fatalf("bare relay = %q", bare.From())
	}
}
