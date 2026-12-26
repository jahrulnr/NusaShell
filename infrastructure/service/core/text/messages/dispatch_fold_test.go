package textmessages

import (
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/service/wire"
)

func TestFoldKeepsEachSendersHead(t *testing.T) {
	relay := valueobject.NewRelay("c_pa", "hawk", "Lead")
	dispatch := valueobject.NewAutomationDispatch("au_1", "nightly")
	relayLine, err := entity.NewUserMessage(valueobject.UserInput{Text: "from thread", Relay: &relay, Origin: enum.TurnOriginConversation})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := entity.NewUserMessage(valueobject.UserInput{Text: "owner words"})
	if err != nil {
		t.Fatal(err)
	}
	auto, err := entity.NewUserMessage(valueobject.UserInput{Text: "run watch", Dispatch: &dispatch, Origin: enum.TurnOriginAutomation})
	if err != nil {
		t.Fatal(err)
	}
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	conv.Append(relayLine)
	conv.Append(owner)
	conv.Append(auto)
	model, err := entity.NewModel("m1")
	if err != nil {
		t.Fatal(err)
	}
	body, err := encodeRequest(conv, model, false, wire.MediaRoot{})
	if err != nil {
		t.Fatal(err)
	}
	raw := ""
	for _, msg := range body.Messages {
		raw += msg.Role + ":"
		switch blocks := msg.Content.(type) {
		case []any:
			for _, block := range blocks {
				if b, ok := block.(ContentBlock); ok {
					raw += b.Text
				}
			}
		case string:
			raw += blocks
		}
		raw += "\n"
	}
	if !strings.Contains(raw, "[From thread @hawk Lead (c_pa)]") || !strings.Contains(raw, "owner words") || !strings.Contains(raw, `[From automation "nightly" (au_1)]`) {
		t.Fatalf("folded request = %s", raw)
	}
	if strings.Contains(raw, "[From thread @hawk Lead (c_pa)]\n[Your answer here does not reach that thread. If it needs a reply, send one to c_pa with the conversation MCP tool send.]\n\nowner words") {
		t.Fatal("owner text was folded under the relay head")
	}
}
