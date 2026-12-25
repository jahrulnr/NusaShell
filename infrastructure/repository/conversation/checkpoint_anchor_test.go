package repoconversation

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// A checkpoint's anchor is part of the stored line: a fresh repository over
// the same directory reads the same record back, and a message without one
// writes no checkpointAnchor key at all.
func TestCheckpointAnchorRoundTrip(t *testing.T) {
	dir := t.TempDir()
	repo := NewConversationRepository(dir)
	room := newConv(t, "c_anchor")
	if err := repo.Save(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	cp, err := entity.NewMessage(enum.RoleUser, "[COMPACTION CHECKPOINT]\n\n…")
	if err != nil {
		t.Fatal(err)
	}
	cp.SetUserType(enum.LLMUserTypeCompaction)
	anchor := valueobject.CheckpointAnchor{
		Requests: []string{"first request", "second request"},
		Omitted:  3,
		Plan: []valueobject.PlanStep{
			{Step: "do the work", Status: "in_progress"},
			{Step: "verify", Status: "completed"},
		},
	}
	cp.SetCheckpointAnchor(anchor)
	plain, err := entity.NewMessage(enum.RoleUser, "no anchor here")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []entity.Message{cp, plain} {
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
	got := msgs[0].CheckpointAnchor()
	if !slices.Equal(got.Requests, anchor.Requests) || got.Omitted != anchor.Omitted ||
		!slices.Equal(got.Plan, anchor.Plan) {
		t.Fatalf("anchor = %+v, want %+v", got, anchor)
	}
	if msgs[1].CheckpointAnchor().Set() {
		t.Fatal("a message without an anchor read one back")
	}
	// On disk the plain line's record carries no checkpointAnchor key, and
	// the checkpoint's does — old records simply lack the field.
	raw, err := json.Marshal(encodeMessage(plain))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "checkpointAnchor") {
		t.Fatalf("plain record carries the key: %s", raw)
	}
	raw, err = json.Marshal(encodeMessage(cp))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"checkpointAnchor"`) {
		t.Fatalf("checkpoint record lost the key: %s", raw)
	}
}
