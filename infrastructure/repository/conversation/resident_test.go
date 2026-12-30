package repoconversation

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// The resident flag and an event line's record survive a save and a load:
// the room stays NusaBoss after a restart, and the card is drawn from data.
func TestResidentRoomAndEventLineRoundtrip(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	conv, err := aggregate.NewConversation("")
	if err != nil {
		t.Fatal(err)
	}
	conv.SetResident(true)
	line, _ := entity.NewUserMessage(valueobject.UserInput{Text: "detail"})
	line.SetUserType(enum.LLMUserTypeEvent)
	line.SetEvent(valueobject.NewSystemEvent("disk.data", "disk", enum.EventUrgent, "Disk full"))
	conv.Append(line)
	if err := repo.Save(ctx, conv); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(ctx, conv.ID(), line); err != nil {
		t.Fatal(err)
	}
	info, err := repo.Info(ctx, conv.ID())
	if err != nil || !info.Marks.Resident {
		t.Fatalf("info resident = %v, %v", info.Marks.Resident, err)
	}
	got, err := repo.Load(ctx, conv.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !got.Marks().Resident {
		t.Fatal("loaded room lost its resident flag")
	}
	msgs := got.Messages()
	e := msgs[len(msgs)-1].Event()
	if msgs[len(msgs)-1].UserType() != enum.LLMUserTypeEvent || e.Key != "disk.data" || e.Source != "disk" || e.Severity != enum.EventUrgent || e.Title != "Disk full" {
		t.Fatalf("loaded event = %+v (%s)", e, msgs[len(msgs)-1].UserType())
	}
}
