package repoconversation

import (
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func TestNoReplyRoundTrips(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_noreply")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	reply, err := entity.NewMessage(enum.RoleAssistant, valueobject.NoReply)
	if err != nil {
		t.Fatal(err)
	}
	reply.SetNoReply(true)
	if _, err := repo.AppendMessage(t.Context(), room.ID(), reply); err != nil {
		t.Fatal(err)
	}
	history, err := NewConversationRepository(dir).LoadAt(t.Context(), room.ID(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || !history[0].NoReply() {
		t.Fatalf("history = %+v", history)
	}
}
