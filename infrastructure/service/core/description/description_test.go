package description

import (
	"context"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// roomReader answers a description and keeps the thread the call was
// attributed to.
type roomReader struct {
	dservice.TextModelService
	room string
	set  bool
}

func (r *roomReader) Send(ctx context.Context, _ *aggregate.Conversation, _ *aggregate.Provider, _, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	r.room, r.set = valueobject.CallRoom(ctx)
	m, err := entity.NewMessage(enum.RoleAssistant, "a cat")
	return entity.TextReply{Message: &m}, err
}

// A picture described for a thread is that thread's model call, not one of a
// thread that never existed; asked outside any thread, it names none.
func TestDescribeBelongsToTheThreadThatAsked(t *testing.T) {
	prov, err := aggregate.NewProvider("p", "", "https://api.example.com/v1", enum.StyleCompletion)
	if err != nil {
		t.Fatal(err)
	}
	model, _ := entity.NewModel("v")
	for _, room := range []string{"room-1", ""} {
		reader := &roomReader{}
		ctx := context.Background()
		if room != "" {
			ctx = dservice.WithConversationID(ctx, room)
		}
		if _, err := New(map[enum.Style]dservice.TextModelService{enum.StyleCompletion: reader}).Describe(ctx, &prov, "k", "", model,
			dservice.Media{MediaType: "image/png", Data: []byte{1}}, "what is it?"); err != nil {
			t.Fatal(err)
		}
		if !reader.set || reader.room != room {
			t.Errorf("attributed to %q (set %v), want %q", reader.room, reader.set, room)
		}
	}
}
