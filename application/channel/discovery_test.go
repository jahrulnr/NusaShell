package appchannel

import (
	"context"
	"testing"
	"time"

	appcontact "github.com/jahrulnr/nusashell/application/contact"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// namedChannel is a registered channel under another name, optionally able to
// list its own people and groups (the WhatsApp shape).
type namedChannel struct {
	*fakeChannel
	name string
	dir  *dservice.ChannelDirectory
}

func (n *namedChannel) Name() string { return n.name }

func (n *namedChannel) Directory(context.Context) dservice.ChannelDirectory {
	if n.dir == nil {
		return dservice.ChannelDirectory{}
	}
	return *n.dir
}

// Discover answers one row per registered channel: whether it is connected,
// whether it offers a live list, that list, and the chats its archive saw.
func TestDiscoverAnswersEveryRegisteredChannel(t *testing.T) {
	app, ch, _, _, _ := setup(t)
	_ = ch
	wa := &namedChannel{fakeChannel: ch, name: "whatsapp", dir: &dservice.ChannelDirectory{
		People: []dservice.DirectoryPerson{{ExternalID: "62811@s.whatsapp.net", Name: "Budi"}},
		Groups: []dservice.DirectoryGroup{{ChatID: "1@g.us", Name: "Kopi", Participants: 4}},
	}}
	app.Register(wa)
	index := &fakeChatIndex{chats: []drepo.ChatSummary{{Channel: "whatsapp", Chat: "62811@s.whatsapp.net", ChatName: "Budi", LastAt: time.Unix(10, 0)}}}
	app.UseChatIndex(index)

	out := app.Discover(context.Background())
	if len(out) != 2 {
		t.Fatalf("channels = %+v", out)
	}
	// Sorted by channel so the directory reads the same on every call.
	if out[0].Channel != "telegram" || out[1].Channel != "whatsapp" {
		t.Fatalf("order = %q %q", out[0].Channel, out[1].Channel)
	}
	// Telegram is registered but cannot list anyone: offered stays false.
	if out[0].Offered || out[0].Live.People != nil {
		t.Fatalf("telegram discovery %+v", out[0])
	}
	w := out[1]
	if !w.Offered || len(w.Live.People) != 1 || len(w.Live.Groups) != 1 {
		t.Fatalf("whatsapp discovery %+v", w)
	}
	if len(w.Seen) != 1 || w.Seen[0].ChatName != "Budi" {
		t.Fatalf("archive rows %+v", w.Seen)
	}
	// The archive is read per channel, up to the discovery cap.
	if index.chatsIn != "telegram" && index.chatsIn != "whatsapp" {
		t.Fatalf("archive read for %q", index.chatsIn)
	}
}

// ServingModels is the catalog as the directory compares a stored model
// against: agent ids and provider/model pairs, never UI labels.
func TestServingModelsFollowsTheCatalog(t *testing.T) {
	app, _, _, _, _ := setupCatalog(t, fakeCatalog{runtime: Runtime{Kind: enum.RuntimeHarness, ProviderID: "or", ModelID: "auto"}})
	models, err := app.ServingModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"agent:claude": true, "or/auto": true}
	got := map[string]bool{}
	for _, m := range models {
		if m.Agent != "" {
			got["agent:"+m.Agent] = true
			continue
		}
		got[m.Provider+"/"+m.Model] = true
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("serving models %+v, missing %q", got, k)
		}
	}
	// The channel app is a directory source by contract.
	var _ appcontact.DirectorySources = app
}
