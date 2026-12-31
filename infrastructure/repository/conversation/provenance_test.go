package repoconversation

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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

// A released worker relay line stored "worker":true. The field is gone from the
// record, so the line is simply not read: it loads and renders the ordinary
// relay head, never the removed worker task head.
func TestStoredWorkerRelayFlagIsNotRead(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_oldworker")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	task, err := entity.NewUserMessage(valueobject.UserInput{Text: "scan it"})
	if err != nil {
		t.Fatal(err)
	}
	task.SetUserType(enum.LLMUserTypeRelay)
	task.SetRelay(valueobject.NewRelay("c_parent", "lead", "Lead"))
	if _, err := repo.AppendMessage(t.Context(), room.ID(), task); err != nil {
		t.Fatal(err)
	}
	// Rewrite the stored line into the 0.2.1 shape that carried the flag.
	path := filepath.Join(dir, room.ID(), activeFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	needle := `"relay":{"id":"c_parent","label":"lead","title":"Lead"}`
	if !strings.Contains(string(raw), needle) {
		t.Fatalf("stored line = %s", raw)
	}
	raw = bytes.Replace(raw, []byte(needle), []byte(`"relay":{"id":"c_parent","label":"lead","title":"Lead","worker":true}`), 1)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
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
	relay := msgs[0].Relay()
	if relay.ID != "c_parent" || relay.Label != "lead" || msgs[0].From() != "thread @lead Lead (c_parent)" {
		t.Fatalf("relay = %+v from = %q", relay, msgs[0].From())
	}
	if head := relay.Head(); !strings.HasPrefix(head, "[From thread @lead Lead (c_parent)]\n[Your answer here does not reach that thread") {
		t.Fatalf("stored worker relay head = %q, want the ordinary relay head", head)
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

// A review handoff's checkpoint rides the stored line beside the kind: a
// fresh repository reads the same checkpoint back, and an unknown stored
// value fails the read like an unknown kind does.
func TestHandoffCheckpointRoundTrip(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_review")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	for _, checkpoint := range []enum.Checkpoint{enum.CheckpointPlan, enum.CheckpointResult} {
		h := valueobject.NewHandoff(enum.HandoffNext, "c_lead", "", "").ForReview(checkpoint)
		msg, err := entity.NewUserMessage(valueobject.UserInput{Text: "review this", Handoff: &h})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.AppendMessage(t.Context(), room.ID(), msg); err != nil {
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
	for i, want := range []enum.Checkpoint{enum.CheckpointPlan, enum.CheckpointResult} {
		h := msgs[i].Handoff()
		if h.Checkpoint != want || h.Kind != enum.HandoffNext {
			t.Fatalf("message %d handoff = %+v, want kind next checkpoint %s", i, h, want)
		}
	}
	// An unknown stored checkpoint is a corrupt record, like an unknown kind.
	lines, err := os.ReadFile(filepath.Join(repo.convDir(room.ID()), activeFile))
	if err != nil {
		t.Fatal(err)
	}
	var docs [][]byte
	for line := range strings.SplitSeq(strings.TrimSpace(string(lines)), "\n") {
		var doc map[string]any
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			t.Fatal(err)
		}
		if data, ok := doc["data"].(map[string]any); ok {
			if h, ok := data["handoff"].(map[string]any); ok {
				h["checkpoint"] = "bogus"
			}
		}
		out, _ := json.Marshal(doc)
		docs = append(docs, out)
	}
	if err := os.WriteFile(filepath.Join(repo.convDir(room.ID()), activeFile), []byte(strings.Join(stringLines(docs), "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Load(t.Context(), room.ID()); err == nil || !strings.Contains(err.Error(), "unknown handoff checkpoint") {
		t.Fatalf("bogus checkpoint Load err = %v", err)
	}
}

func stringLines(docs [][]byte) []string {
	out := make([]string, len(docs))
	for i, d := range docs {
		out[i] = string(d)
	}
	return out
}
