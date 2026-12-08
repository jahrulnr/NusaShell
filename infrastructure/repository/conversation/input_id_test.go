package repoconversation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A steer's submitting request id is part of the stored message: it survives a
// reload, and a record written without one (a message stored before the field
// existed) reads back empty. The steer flag is stored beside it, so a reloaded
// line still knows it arrived mid-turn — and an ordinary send, which carries a
// durable acceptance id too, does not claim to be one.
func TestInputIDRoundTrips(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_input_id")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}

	steer, err := entity.NewUserMessage(valueobject.UserInput{Text: "steer me", InputID: "req-7"})
	if err != nil {
		t.Fatal(err)
	}
	steer.SetSteer(true)
	sent, err := entity.NewUserMessage(valueobject.UserInput{Text: "typed", InputID: "in_abc"})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := entity.NewUserMessage(valueobject.UserInput{Text: "older"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []entity.Message{steer, sent, plain} {
		if _, err := repo.AppendMessage(t.Context(), room.ID(), m); err != nil {
			t.Fatal(err)
		}
	}

	// The on-disk shape: each field is written once, and omitted when empty.
	raw, err := os.ReadFile(filepath.Join(dir, room.ID(), activeFile))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), `"inputId"`); n != 2 {
		t.Fatalf("stored lines carry %d inputId fields, want 2:\n%s", n, raw)
	}
	if !strings.Contains(string(raw), `"inputId":"req-7"`) {
		t.Fatalf("stored steer line lacks its inputId:\n%s", raw)
	}
	if n := strings.Count(string(raw), `"steer"`); n != 1 {
		t.Fatalf("stored lines carry %d steer flags, want 1:\n%s", n, raw)
	}

	// A fresh repository over the same directory reads the same values.
	again := NewConversationRepository(dir)
	loaded, err := again.Load(t.Context(), room.ID())
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 3 {
		t.Fatalf("history = %d messages, want 3", len(msgs))
	}
	if msgs[0].InputID() != "req-7" || !msgs[0].Steer() {
		t.Fatalf("steer message = inputId %q steer %v, want req-7/true", msgs[0].InputID(), msgs[0].Steer())
	}
	if msgs[1].InputID() != "in_abc" || msgs[1].Steer() {
		t.Fatalf("ordinary send = inputId %q steer %v, want in_abc/false", msgs[1].InputID(), msgs[1].Steer())
	}
	if msgs[2].InputID() != "" || msgs[2].Steer() {
		t.Fatalf("plain message carries inputId %q steer %v", msgs[2].InputID(), msgs[2].Steer())
	}
	at, err := again.LoadAt(t.Context(), room.ID(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(at) != 3 || at[0].InputID() != "req-7" || !at[0].Steer() || at[1].Steer() || at[2].InputID() != "" {
		t.Fatalf("ranged history = %+v", at)
	}
}
