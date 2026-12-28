package job

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/event"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	coretext "github.com/jahrulnr/nusashell/infrastructure/service/core/text"
)

// replaySvc captures the user texts as a provider would render them at
// Send time, so a test can prove what the model reads without proving
// what one encoder does with it.
type replaySvc struct{ texts []string }

func (s *replaySvc) Send(_ context.Context, conv *aggregate.Conversation, _ *aggregate.Provider, _ string, _ string, _ entity.Model, _ event.TurnEventHandler) (entity.TextReply, error) {
	for _, m := range conv.ModelReplay() {
		if m.Role() == enum.RoleUser {
			s.texts = append(s.texts, coretext.UserText(m))
		}
	}
	reply, _ := entity.NewMessage(enum.RoleAssistant, "done")
	reply.SetFinishReason(enum.FinishReasonStop)
	return entity.TextReply{Message: &reply}, nil
}

func ownerRules(t *testing.T) valueobject.AccessRules {
	t.Helper()
	p, ok := aggregate.BuiltinAccessPolicy(valueobject.ContactPolicyOwner)
	if !ok {
		t.Fatal("owner policy missing")
	}
	return p.Rules()
}

func seedChatRoom(t *testing.T, d Deps, msgs ...entity.Message) *aggregate.Conversation {
	t.Helper()
	conv, err := aggregate.NewConversation("room")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		conv.Append(m)
	}
	if err := d.Convs.Save(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if _, err := d.Convs.AppendMessage(t.Context(), "room", m); err != nil {
			t.Fatal(err)
		}
	}
	return conv
}

func chatUser(t *testing.T, text string, chat valueobject.ChatSource) entity.Message {
	t.Helper()
	m, err := entity.NewUserMessage(valueobject.UserInput{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	m.SetChat(chat)
	return m
}

func storedTexts(t *testing.T, d Deps) []entity.Message {
	t.Helper()
	msgs, err := d.Convs.LoadAt(t.Context(), "room", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

// A DM contact's brief reaches the provider's system prompt (ADR-0015 §3)
// through the real bind → runTurn wiring, and is nowhere in the stored
// history.
func TestDMBriefInSystemPromptNotInTranscript(t *testing.T) {
	d := personaDeps(t)
	ana, err := aggregate.NewContact("", "Ana", valueobject.ContactPolicyTrusted,
		[]valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := ana.SetBrief("formal Indonesian, precise numbers", time.Now()); err != nil {
		t.Fatal(err)
	}
	adm := aggregate.AdmitSender("telegram", ana, false, nil, enum.UnknownSenderRefuse)
	adm.Access = ownerRules(t)
	d.Contacts = &fakeContactAccess{adm: adm}

	source := valueobject.NewChatSource("telegram", "", false, "", 0)
	source.Actor = &valueobject.ChannelActor{ChatID: "42", Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}}
	conv := seedChatRoom(t, d, chatUser(t, "hello", source))

	bound, _, err := d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := &captureSvc{}
	if err := d.runTurn(bound, "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(svc.sawPrompt, "Chat contact: this chat is with Ana.") ||
		!strings.Contains(svc.sawPrompt, "formal Indonesian, precise numbers") {
		t.Fatalf("system prompt lacks the brief:\n%s", svc.sawPrompt[max(0, len(svc.sawPrompt)-500):])
	}
	for _, m := range storedTexts(t, d) {
		if strings.Contains(m.Content(), "formal Indonesian") || m.Chat().SpeakerBrief != "" {
			t.Fatalf("brief leaked into stored history: %+v", m.Chat())
		}
	}
	for _, m := range conv.Messages() {
		if m.Chat().SpeakerBrief != "" {
			t.Fatalf("brief leaked into the live aggregate: %+v", m.Chat())
		}
	}
}

// In a group, the group's brief sets the register in the system prompt,
// and a briefed member's brief rides only their first replayed line —
// on the replay copy, never the stored message.
func TestGroupSpeakerBriefOnFirstReplayedLineOnly(t *testing.T) {
	d := personaDeps(t)
	group, err := aggregate.NewContactGroup("telegram", "g1", "Team", valueobject.ContactPolicyTrusted, enum.UnknownSenderRefuse, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := group.SetBrief("concise English, no small talk"); err != nil {
		t.Fatal(err)
	}
	ana, err := aggregate.NewContact("", "Ana", valueobject.ContactPolicyTrusted,
		[]valueobject.ContactIdentity{{Channel: "telegram", ExternalID: "ana"}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := ana.SetBrief("my manager at work", time.Now()); err != nil {
		t.Fatal(err)
	}
	adm := aggregate.AdmitSender("telegram", ana, true, group, enum.UnknownSenderRefuse)
	adm.Access = ownerRules(t)
	d.Contacts = &fakeContactAccess{
		adm:      adm,
		speakers: map[string]valueobject.SpeakerNote{"telegram|ana": {ContactID: ana.ID(), Brief: "my manager at work"}},
	}

	groupChat := func(sender, ext string) valueobject.ChatSource {
		s := valueobject.NewChatSource("telegram", sender, false, "", 0)
		s.Actor = &valueobject.ChannelActor{ChatID: "g1", Group: true, Identities: []valueobject.ContactIdentity{{Channel: "telegram", ExternalID: ext}}}
		return s
	}
	source := groupChat("Ana", "ana")
	conv := seedChatRoom(t, d,
		chatUser(t, "first", groupChat("Ana", "ana")),
		chatUser(t, "hello all", groupChat("Bo", "bo")),
		chatUser(t, "second", source),
	)

	bound, _, err := d.bindContactAccess(t.Context(), conv, EnvironmentBundle{}, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := &replaySvc{}
	if err := d.runTurn(bound, "room", conv, EnvironmentBundle{}, nil, entity.Model{}, svc, nil, nil, valueobject.TurnOrigin{}); err != nil {
		t.Fatal(err)
	}
	// The provider also reads the room system prompt off the aggregate.
	if sp := conv.SystemPrompt(); !strings.Contains(sp, "Chat group: this chat is the group Team.") ||
		!strings.Contains(sp, "concise English, no small talk") {
		t.Fatalf("system prompt lacks the group brief:\n%s", sp[max(0, len(sp)-500):])
	}
	briefed := 0
	for _, text := range svc.texts {
		if strings.Contains(text, "[who they are, per the owner: my manager at work]") {
			briefed++
			if !strings.HasSuffix(text, ": first") {
				t.Fatalf("brief on the wrong line: %q", text)
			}
		}
		if strings.Contains(text, "second") && strings.Contains(text, "who they are") {
			t.Fatalf("brief repeated on a later line: %q", text)
		}
		if strings.Contains(text, "hello all") && strings.Contains(text, "who they are") {
			t.Fatalf("brief on a brief-less speaker: %q", text)
		}
	}
	if briefed != 1 {
		t.Fatalf("briefed lines = %d, texts = %q", briefed, svc.texts)
	}
	for _, m := range storedTexts(t, d) {
		if m.Chat().SpeakerBrief != "" || strings.Contains(m.Content(), "my manager at work") {
			t.Fatalf("speaker brief leaked into stored history: %+v", m.Chat())
		}
	}
}
