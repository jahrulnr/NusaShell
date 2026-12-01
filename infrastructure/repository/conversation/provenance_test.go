package repoconversation

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A lead's handoff and a chat's source are part of the stored line: a fresh
// repository over the same directory reads the same records back, and the
// body stays the words alone.
func TestHandoffAndChatRoundTrip(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_provenance")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	brief, err := entity.NewUserMessage(valueobject.UserInput{Text: "add the endpoint", Handoff: &valueobject.Handoff{Kind: enum.HandoffNext}})
	if err != nil {
		t.Fatal(err)
	}
	brief.SetUserType(enum.LLMUserTypeRelay)
	chat := valueobject.NewChatSource("whatsapp", "Ana", true, "shall we?", 1)
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "yes", Chat: &chat})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []entity.Message{brief, line} {
		if _, err := repo.AppendMessage(t.Context(), room.ID(), m); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := NewConversationRepository(dir).Load(t.Context(), room.ID())
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 2 {
		t.Fatalf("history = %d messages, want 2", len(msgs))
	}
	if h := msgs[0].Handoff(); h.Kind != enum.HandoffNext || msgs[0].Content() != "add the endpoint" {
		t.Fatalf("brief = %q %+v", msgs[0].Content(), h)
	}
	if c := msgs[1].Chat(); c != chat || msgs[1].Content() != "yes" {
		t.Fatalf("chat line = %q %+v, want %+v", msgs[1].Content(), c, chat)
	}
}
