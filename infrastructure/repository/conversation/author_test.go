package repoconversation

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Who wrote a reply survives a reload: the room's binding may name another
// runtime by then.
func TestAuthorRoundTrips(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_author")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, "done")
	if err != nil {
		t.Fatal(err)
	}
	want := valueobject.Author{AgentID: "devin", ModelID: "swe"}
	reply.SetAuthor(want)
	if _, err := repo.AppendMessage(t.Context(), room.ID(), reply); err != nil {
		t.Fatal(err)
	}
	history, err := NewConversationRepository(dir).LoadAt(t.Context(), room.ID(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].Author() != want {
		t.Fatalf("history = %+v, want author %+v", history, want)
	}
}
