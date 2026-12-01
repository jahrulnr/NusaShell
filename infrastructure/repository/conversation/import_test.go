package repoconversation

import (
	"context"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func testRoom(id string, messages []entity.Message) ImportedRoom {
	return ImportedRoom{
		ID: id, Title: "Imported", Label: "fox", AgentID: "a_test", ProjectID: "prj_test",
		Workspace: "/tmp/ws", Environment: "local", Pinned: true,
		Usage:     ImportedUsage{InputTokens: 10, OutputTokens: 4},
		CreatedAt: time.UnixMilli(1700000000001).UTC(), UpdatedAt: time.UnixMilli(1700000000101).UTC(),
		Messages: messages,
	}
}

func testMessage(t *testing.T, id, role, content string, at time.Time) entity.Message {
	t.Helper()
	r, ok := enum.ParseRole(role)
	if !ok {
		t.Fatalf("role %s", role)
	}
	m, err := entity.NewMessage(r, content)
	if err != nil {
		t.Fatal(err)
	}
	m.SetID(id)
	m.SetCreatedAt(at)
	return m
}

func TestImportRoundTripsThroughLoad(t *testing.T) {
	ctx := context.Background()
	repo := NewConversationRepository(t.TempDir())
	at := time.UnixMilli(1700000000201).UTC()
	messages := []entity.Message{
		testMessage(t, "m_one", "user", "hello", at),
		testMessage(t, "m_two", "assistant", "world", at.Add(time.Second)),
	}
	room := testRoom("c_importtest01", messages)
	if err := repo.Import(ctx, room); err != nil {
		t.Fatalf("Import: %v", err)
	}
	// Identical re-import is a no-op.
	if err := repo.Import(ctx, room); err != nil {
		t.Fatalf("re-import: %v", err)
	}
	// Different content under the same id conflicts.
	changed := testRoom("c_importtest01", messages)
	changed.Title = "Changed"
	if err := repo.Import(ctx, changed); err == nil {
		t.Fatal("different content must conflict")
	}

	digest1, err := repo.ImportDigest(ctx, room.ID)
	if err != nil {
		t.Fatal(err)
	}
	digest2, err := repo.ImportDigest(ctx, room.ID)
	if err != nil || digest1 != digest2 {
		t.Fatal("digest unstable")
	}

	loaded, err := repo.Load(ctx, room.ID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.ID() != room.ID || loaded.Title() != "Imported" || loaded.Label() != "fox" || !loaded.Pinned() {
		t.Fatalf("meta mismatch: %+v", loaded)
	}
	history := loaded.Messages()
	if len(history) != 2 || history[0].ID() != "m_one" || history[1].ID() != "m_two" {
		t.Fatalf("messages out of order: %+v", history)
	}
	if !history[0].CreatedAt().Equal(at) {
		t.Fatalf("timestamp not preserved: %v", history[0].CreatedAt())
	}
}
