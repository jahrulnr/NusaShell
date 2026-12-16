package repoconversation

import (
	"slices"
	"testing"
)

func TestHistorySnapshotSurvivesRoomClear(t *testing.T) {
	r := NewConversationRepository(t.TempDir())
	writer := NewConversationRepository(r.path)
	room := roomWithHistory(t, r, "c_snapshot")
	meta, lines, err := r.snapshotHistory(room.ID(), true)
	if err != nil {
		t.Fatal(err)
	}
	room.SetTitle("cleared")
	if err := writer.Clear(t.Context(), room); err != nil {
		t.Fatal(err)
	}
	fresh, err := r.Load(t.Context(), room.ID())
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Title() != "cleared" || len(fresh.Messages()) != 0 {
		t.Fatalf("fresh read: title = %q, messages = %d", fresh.Title(), len(fresh.Messages()))
	}
	msgs, err := messagesFromLines(lines)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, msg := range msgs {
		got = append(got, msg.Content())
	}
	want := []string{"first", "second", "checkpoint", "third"}
	if meta.Title != "release notes" || !slices.Equal(got, want) {
		t.Fatalf("snapshot after clear: title = %q, messages = %q, want %q", meta.Title, got, want)
	}
}
