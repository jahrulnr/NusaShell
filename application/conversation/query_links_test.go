package appconversation

import (
	"context"
	"testing"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Two chats answer one room; a third room answers none. Both projections —
// the sidebar's list and a single room's read — carry the chats, oldest
// first, from one link read per surface.
func TestRoomProjectionsCarryTheirChatLinks(t *testing.T) {
	ctx := context.Background()
	since := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	wa, err := valueobject.NewChatRef("whatsapp", "6281234567890@s.whatsapp.net", "")
	if err != nil {
		t.Fatal(err)
	}
	tg, err := valueobject.NewChatRef("telegram", "-100123", "42")
	if err != nil {
		t.Fatal(err)
	}
	newest, err := aggregate.NewChannelLink(tg, "chan-links", "Team (group)", true, since.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	oldest, err := aggregate.NewChannelLink(wa, "chan-links", "Ana", false, since)
	if err != nil {
		t.Fatal(err)
	}
	otherChat, err := valueobject.NewChatRef("telegram", "777", "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := aggregate.NewChannelLink(otherChat, "another-room", "Bo", false, since)
	if err != nil {
		t.Fatal(err)
	}
	listCalls, byConvCalls := 0, 0
	links := testChannelLinks{links: []aggregate.ChannelLink{newest, oldest, other}, listCalls: &listCalls, byConvCalls: &byConvCalls}
	app, _, _, _ := fallbackFixtureRoles(t, config.ModelRole{}, config.ModelRole{}, WithChannelLinks(links))

	for _, room := range []string{"chan-links", "plain-room"} {
		if _, err := app.Send(ctx, room, "gw-old", "m-old", "first", nil, appjob.SendOptions{}, nil); err != nil {
			t.Fatal(err)
		}
	}

	info, err := app.Info(ctx, "chan-links")
	if err != nil {
		t.Fatal(err)
	}
	if byConvCalls != 1 {
		t.Fatalf("single-room read took %d link reads, want one", byConvCalls)
	}
	if len(info.ChatLinks) != 2 {
		t.Fatalf("detail links = %+v", info.ChatLinks)
	}
	if info.ChatLinks[0].Channel != "whatsapp" || info.ChatLinks[0].ChatID != "6281234567890@s.whatsapp.net" ||
		info.ChatLinks[0].Key != wa.Key() || info.ChatLinks[0].Group || info.ChatLinks[0].Since != since {
		t.Fatalf("oldest link = %+v", info.ChatLinks[0])
	}
	if info.ChatLinks[1].Thread != "42" || !info.ChatLinks[1].Group || info.ChatLinks[1].Display != "Team (group)" {
		t.Fatalf("newest link = %+v", info.ChatLinks[1])
	}

	plain, err := app.Info(ctx, "plain-room")
	if err != nil {
		t.Fatal(err)
	}
	if len(plain.ChatLinks) != 0 {
		t.Fatalf("an unlinked room carries links: %+v", plain.ChatLinks)
	}

	rows, err := app.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if listCalls != 1 {
		t.Fatalf("list took %d link reads, want one for every row", listCalls)
	}
	seen := map[string]int{}
	for _, row := range rows {
		seen[row.ID] = len(row.ChatLinks)
	}
	if seen["chan-links"] != 2 {
		t.Fatalf("linked row links = %d, want 2", seen["chan-links"])
	}
	if seen["plain-room"] != 0 {
		t.Fatalf("unlinked row links = %d, want none", seen["plain-room"])
	}
	// The room another chat answers is not this room's: the decoration is
	// per room, not a copy of the whole store.
	for _, row := range rows {
		if row.ID != "chan-links" {
			continue
		}
		for _, link := range row.ChatLinks {
			if link.Key == other.Chat().Key() {
				t.Fatalf("another room's chat leaked into the row: %+v", row.ChatLinks)
			}
		}
	}
}
