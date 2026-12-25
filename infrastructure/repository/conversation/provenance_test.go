package repoconversation

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A lead's handoff and a chat's source are part of the stored line: a fresh
// repository over the same directory reads the same records back, and the
// body stays the words alone.
func TestHandoffAndChatRoundTrip(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_provenance")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	brief, err := entity.NewUserMessage(valueobject.UserInput{Text: "add the endpoint", Handoff: &valueobject.Handoff{Kind: enum.HandoffNext}})
	if err != nil {
		t.Fatal(err)
	}
	brief.SetUserType(enum.LLMUserTypeRelay)
	chat := valueobject.NewChatSource("whatsapp", "Ana", true, "shall we?", 1)
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "yes", Chat: &chat})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []entity.Message{brief, line} {
		if _, err := repo.AppendMessage(t.Context(), room.ID(), m); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := NewConversationRepository(dir).Load(t.Context(), room.ID())
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 2 {
		t.Fatalf("history = %d messages, want 2", len(msgs))
	}
	if h := msgs[0].Handoff(); h.Kind != enum.HandoffNext || msgs[0].Content() != "add the endpoint" {
		t.Fatalf("brief = %q %+v", msgs[0].Content(), h)
	}
	if c := msgs[1].Chat(); c != chat || msgs[1].Content() != "yes" {
		t.Fatalf("chat line = %q %+v, want %+v", msgs[1].Content(), c, chat)
	}
}

// The verified sender identities a channel asserted ride the stored line
// beside the display provenance: a reload restores them for the job's
// re-resolution, while the rendered head keeps only the public fields.
func TestChatActorRoundTrip(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_actor")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	chat := valueobject.NewChatSource("telegram", "Ana", false, "", 0)
	chat.Actor = &valueobject.ChannelActor{
		ChatID: "chat-9",
		Group:  true,
		Identities: []valueobject.ContactIdentity{
			{Channel: "telegram", ExternalID: "ana"},
			{Channel: "telegram", ExternalID: "ana-alt"},
		},
	}
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "hi", Chat: &chat})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AppendMessage(t.Context(), room.ID(), line); err != nil {
		t.Fatal(err)
	}
	loaded, err := NewConversationRepository(dir).Load(t.Context(), room.ID())
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 1 {
		t.Fatalf("history = %d messages, want 1", len(msgs))
	}
	got := msgs[0].Chat()
	if got.Actor == nil || got.Actor.ChatID != "chat-9" || !got.Actor.Group || len(got.Actor.Identities) != 2 {
		t.Fatalf("actor = %+v", got.Actor)
	}
	if got.Actor.Identities[0].ExternalID != "ana" || got.Actor.Identities[1].ExternalID != "ana-alt" {
		t.Fatalf("identities = %+v", got.Actor.Identities)
	}
	// The actor never renders: the head the model reads is unchanged.
	if head := msgs[0].Chat().Head(); strings.Contains(head, "ana-alt") || strings.Contains(head, "chat-9") {
		t.Fatalf("actor leaked into head %q", head)
	}
}

func TestResidentRelayRoundTrips(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_receiver")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	m, err := entity.NewUserMessage(valueobject.UserInput{Text: "Make a video"})
	if err != nil {
		t.Fatal(err)
	}
	m.SetUserType(enum.LLMUserTypeRelay)
	r := valueobject.NewRelay("c_resident", "custom-label", "Custom title")
	r.Resident = true
	m.SetRelay(r)
	if _, err := repo.AppendMessage(t.Context(), room.ID(), m); err != nil {
		t.Fatal(err)
	}
	loaded, err := NewConversationRepository(dir).Load(t.Context(), room.ID())
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 1 || msgs[0].Content() != "Make a video" || !strings.HasPrefix(msgs[0].Relay().Head(), "[From resident NusaBoss (c_resident)]\n") {
		t.Fatalf("resident relay was not preserved: %+v", msgs)
	}
}

// A worker relay's flag is part of the stored provenance: the parent's task
// prompt reloads still marked, while an ordinary relay — whose record never
// wrote the field — reads back clear.
func TestRelayWorkerFlagRoundTrips(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_relayworker")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	worker := valueobject.NewRelay("c_parent", "lead", "Lead")
	worker.Worker = true
	task, err := entity.NewUserMessage(valueobject.UserInput{Text: "scan it"})
	if err != nil {
		t.Fatal(err)
	}
	task.SetUserType(enum.LLMUserTypeRelay)
	task.SetRelay(worker)
	line, err := entity.NewUserMessage(valueobject.UserInput{Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	line.SetUserType(enum.LLMUserTypeRelay)
	line.SetRelay(valueobject.NewRelay("c_other", "", "Other"))
	for _, m := range []entity.Message{task, line} {
		if _, err := repo.AppendMessage(t.Context(), room.ID(), m); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := NewConversationRepository(dir).Load(t.Context(), room.ID())
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 2 {
		t.Fatalf("history = %d messages, want 2", len(msgs))
	}
	if r := msgs[0].Relay(); !r.Worker || r.ID != "c_parent" {
		t.Fatalf("worker relay = %+v, want Worker set on c_parent", r)
	}
	if r := msgs[1].Relay(); r.Worker {
		t.Fatalf("plain relay = %+v, want Worker clear", r)
	}
	// The flag is omitted when false, so the stored shape of an ordinary
	// relay is unchanged — a record written before the field existed decodes
	// to the same zero value.
	raw, err := json.Marshal(relayOf(valueobject.NewRelay("c_old", "l", "t")))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "worker") {
		t.Fatalf("ordinary relay record carries the flag: %s", raw)
	}
}

// The routine flag on a heartbeat copy is part of the stored provenance: a
// fresh repository over the same directory reads it back, a finding copy
// stores no flag at all, and a record written before the field existed
// decodes to false — absent means finding, never routine.
func TestHeartbeatRoutineRoundTrips(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_heartbeat")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	routine, err := entity.NewMessage(enum.RoleAssistant, valueobject.QuietReply)
	if err != nil {
		t.Fatal(err)
	}
	routine.SetHeartbeat(valueobject.HeartbeatRef{Room: "c_watch", Run: "run_1", Routine: true})
	finding, err := entity.NewMessage(enum.RoleAssistant, "Disk is at 95%")
	if err != nil {
		t.Fatal(err)
	}
	finding.SetHeartbeat(valueobject.HeartbeatRef{Room: "c_watch", Run: "run_2"})
	for _, m := range []entity.Message{routine, finding} {
		if _, err := repo.AppendMessage(t.Context(), room.ID(), m); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := NewConversationRepository(dir).Load(t.Context(), room.ID())
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.Messages()
	if len(msgs) != 2 {
		t.Fatalf("history = %d messages, want 2", len(msgs))
	}
	if hb := msgs[0].Heartbeat(); !hb.IsRoutine() || hb.Room != "c_watch" || hb.Run != "run_1" {
		t.Fatalf("routine copy = %+v", hb)
	}
	if hb := msgs[1].Heartbeat(); hb.Routine || !hb.Set() {
		t.Fatalf("finding copy = %+v, want the flag clear", hb)
	}
	// False is omitted on disk: an old record's heartbeat object carries
	// only room and run, and it hydrates as a finding copy.
	raw, err := json.Marshal(heartbeatOf(valueobject.HeartbeatRef{Room: "c_watch", Run: "run_2"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "routine") {
		t.Fatalf("finding record carries the flag: %s", raw)
	}
	old, err := decodeMessage(messageRecord{ID: "m_old", Role: enum.RoleAssistant.String(), Content: "Disk is at 95%", Heartbeat: &heartbeatRecord{Room: "c_watch", Run: "run_2"}})
	if err != nil {
		t.Fatal(err)
	}
	if hb := old.Heartbeat(); !hb.Set() || hb.Routine {
		t.Fatalf("legacy record = %+v, want a set ref with routine clear", hb)
	}
}
