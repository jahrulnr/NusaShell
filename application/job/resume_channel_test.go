package job

import (
	"reflect"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A retried turn whose last real input came from a chat publishes the same
// channel fact a channel send would: the destination is the ChatSource the
// retry re-authorized, with the room's routing snapshotted now, and the
// reply the resumed turn produced. The live turn's origin stays the
// surface that asked — web here — only the fact carries the chat.
func TestResumePublishesChannelFactForRetriedChannelLine(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)

	// The room mirrors: the snapshot must carry the room's routing as it
	// stands at resume time, not the default.
	conv, err := d.Convs.Load(t.Context(), "room")
	if err != nil {
		t.Fatal(err)
	}
	custom := valueobject.Routing{ReplyToOrigin: true, MirrorFinal: true, NotifyApprovals: false}
	conv.SetRouting(&custom)
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}

	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "contact asks", Chat: channelSource()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Convs.AppendMessage(t.Context(), "room", line); err != nil {
		t.Fatal(err)
	}

	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Resume{Deps: d, Ctx: t.Context(), ProviderID: "gw1", ModelID: "m1",
		Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}}
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}

	fact := surface.last(t)
	ch := fact.Channel
	if ch == nil {
		t.Fatal("a retried channel line published no channel fact")
	}
	if ch.Source.Channel != "telegram" || ch.Source.Actor == nil || ch.Source.Actor.ChatID != "42" {
		t.Fatalf("channel source = %+v", ch.Source)
	}
	if !reflect.DeepEqual(ch.Access, contactRules(dir)) {
		t.Fatalf("channel access = %+v, want the re-authorized grant", ch.Access)
	}
	if ch.Routing != custom {
		t.Fatalf("channel routing = %+v, want the room's %+v", ch.Routing, custom)
	}
	if ch.ReplyID == "" || ch.ReplyText != "done" || ch.Declined {
		t.Fatalf("channel reply = %+v, want the resumed turn's answer", ch)
	}
	if contacts.authorized != 1 || contacts.claims != 1 {
		t.Fatalf("authorized=%d claims=%d, want 1 each", contacts.authorized, contacts.claims)
	}
}

// A retry whose last real input is the owner's own web line carries no
// chat: the fact stays channel-free and nothing downstream delivers to a
// channel.
func TestResumeWithoutChannelLinePublishesNoChannelFact(t *testing.T) {
	dir := t.TempDir()
	svc := &scriptedTurn{}
	contacts := &fakeContactAccess{adm: admittedContact(contactRules(dir))}
	d := contactJobDeps(t, svc, contacts, dir)

	surface := &factSurface{turnID: "t_1"}
	d.TurnSurface = surface
	j := &Resume{Deps: d, Ctx: t.Context(), ProviderID: "gw1", ModelID: "m1",
		Opts: SendOptions{Origin: valueobject.TurnOrigin{Kind: enum.TurnOriginWeb}}}
	j.Bind("room", nil)
	if err := j.Execute(t.Context()); err != nil {
		t.Fatal(err)
	}

	if fact := surface.last(t); fact.Channel != nil {
		t.Fatalf("web-only retry published a channel fact: %+v", fact.Channel)
	}
}
