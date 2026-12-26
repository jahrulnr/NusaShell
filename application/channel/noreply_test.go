package appchannel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func channelFact(src valueobject.ChatSource, text string, media ...valueobject.Attachment) valueobject.TurnFact {
	p, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyTrusted)
	return valueobject.TurnFact{Channel: &valueobject.ChannelTurnFact{
		Source:     src,
		Access:     p.Rules(),
		Routing:    valueobject.Routing{ReplyToOrigin: true, MirrorFinal: true},
		ReplyID:    "msg_1",
		ReplyText:  valueobject.SpokenReply(text),
		ReplyMedia: media,
	}}
}

func TestSilentChannelReplySendsNothing(t *testing.T) {
	app, ch, _, _, repo := setup(t)
	convID := "room_silent"
	linkChat(t, repo, "42", convID)
	src := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	src.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{senderIdentity()}}
	fact := channelFact(src, valueobject.NoReply)
	app.TurnFinished(convID, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false, nil, fact)
	if got := ch.take(); len(got) != 0 {
		t.Fatalf("sent %q, want nothing", got)
	}
}

func TestChannelReplyStripsTrailingNoReply(t *testing.T) {
	app, ch, _, _, repo := setup(t)
	convID := "room_strip"
	linkChat(t, repo, "42", convID)
	src := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	src.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{senderIdentity()}}
	fact := channelFact(src, "Done.\n\nNO_REPLY")
	app.TurnFinished(convID, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false, nil, fact)
	got := ch.take()
	if len(got) != 1 || got[0] != "42: Done." {
		t.Fatalf("sent %q", got)
	}
}

func TestChannelMentioningNoReplyUnchanged(t *testing.T) {
	app, ch, _, _, repo := setup(t)
	convID := "room_mention"
	linkChat(t, repo, "42", convID)
	src := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	src.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{senderIdentity()}}
	text := "I answer NO_REPLY to those"
	fact := channelFact(src, text)
	app.TurnFinished(convID, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false, nil, fact)
	got := ch.take()
	if len(got) != 1 || !strings.Contains(got[0], text) {
		t.Fatalf("sent %q", got)
	}
}

func TestChannelFailedTurnStillReports(t *testing.T) {
	app, ch, _, _, repo := setup(t)
	linkChat(t, repo, "42", "room_fail")
	src := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	src.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{senderIdentity()}}
	fact := channelFact(src, valueobject.NoReply)
	app.TurnFinished("room_fail", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false,
		apperror.New(403, "blocked", nil), fact)
	got := ch.take()
	if len(got) != 1 || !strings.HasPrefix(got[0], "42: That did not go through:") {
		t.Fatalf("failure replies = %q", got)
	}
}

func TestHeartbeatOkChannelSilent(t *testing.T) {
	app, ch, _, _, repo := setup(t)
	linkChat(t, repo, "42", "room_hb")
	src := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	src.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{senderIdentity()}}
	fact := channelFact(src, valueobject.QuietReply)
	app.TurnFinished("room_hb", "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false, nil, fact)
	if got := ch.take(); len(got) != 0 {
		t.Fatalf("sent %q", got)
	}
}

func TestChannelTokenPlusMediaSendsFileOnly(t *testing.T) {
	app, ch, _, rooms, repo := setup(t)
	convID := "room_media"
	linkChat(t, repo, "42", convID)
	root := t.TempDir()
	rooms.roots = []string{root}
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	att, err := valueobject.NewAttachment("file://"+filepath.Join(root, "note.txt"), "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	att.SetName("note.txt")
	src := valueobject.NewChatSource("telegram", "Owner", true, "", 0)
	src.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{ownerIdentity()}}
	fact := channelFact(src, valueobject.NoReply, att)
	p, _ := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	fact.Channel.Access = p.Rules()
	app.TurnFinished(convID, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false, nil, fact)
	got := ch.take()
	if len(got) != 1 || !strings.HasPrefix(got[0], "42: file note.txt") {
		t.Fatalf("sent %q, want the file and no text", got)
	}
}

func TestSilentReplyMirrorSendsNothing(t *testing.T) {
	app, ch, _, rooms, repo := setup(t)
	convID := "room_mirror"
	linkChat(t, repo, "42", convID)
	linkChat(t, repo, "77", convID)
	src := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	src.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{senderIdentity()}}
	fact := channelFact(src, valueobject.NoReply)
	app.TurnFinished(convID, "send", valueobject.TurnOrigin{Kind: enum.TurnOriginChannel}, false, nil, fact)
	if got := ch.take(); len(got) != 0 {
		t.Fatalf("sent %q, want nothing to origin or mirror", got)
	}
	rooms.mu.Lock()
	n := len(rooms.failures)
	rooms.mu.Unlock()
	if n != 0 {
		t.Fatalf("delivery failures = %d, want none", n)
	}
}

func TestSendFinalSilentReturnsNil(t *testing.T) {
	app, ch, _, rooms, repo := setup(t)
	convID := "room_final"
	linkChat(t, repo, "42", convID)
	reply, _ := entity.NewMessage(enum.RoleAssistant, valueobject.NoReply)
	rooms.history[convID] = []entity.Message{reply}
	chat, _ := valueobject.NewChatRef("telegram", "42", "")
	if err := app.SendFinal(context.Background(), convID, chat); err != nil {
		t.Fatalf("SendFinal = %v, want nil", err)
	}
	if got := ch.take(); len(got) != 0 {
		t.Fatalf("sent %q", got)
	}
}
