package appconversation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type retentionListRepo struct {
	drepo.Conversation
	infos []drepo.ConversationInfo
	err   error
}

func (r retentionListRepo) List(context.Context) ([]drepo.ConversationInfo, error) {
	return append([]drepo.ConversationInfo(nil), r.infos...), r.err
}

func TestCleanupDetachedSidesSelectsOnlyExpiredMarks(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	expiredAt := now.Add(-valueobject.SideRetention)
	repo := retentionListRepo{infos: []drepo.ConversationInfo{
		{ID: "ordinary"}, {ID: "live-side", Marks: valueobject.RoomMarks{SidekickOf: "lead"}}, {ID: "young", SideDetachedAt: now.Add(-valueobject.SideRetention + time.Nanosecond), Marks: valueobject.RoomMarks{SidekickOf: "lead"}}, {ID: "boundary", SideDetachedAt: expiredAt, Marks: valueobject.RoomMarks{SidekickOf: "lead"}}, {ID: "busy", SideDetachedAt: expiredAt.Add(-time.Hour), Marks: valueobject.RoomMarks{SidekickOf: "lead"}}, {ID: "gone", SideDetachedAt: expiredAt.Add(-time.Hour), Marks: valueobject.RoomMarks{SidekickOf: "lead"}}, {ID: "failed", SideDetachedAt: expiredAt.Add(-time.Hour), Marks: valueobject.RoomMarks{SidekickOf: "lead"}}, {ID: "after-failure", SideDetachedAt: expiredAt.Add(-time.Hour), Marks: valueobject.RoomMarks{SidekickOf: "lead"}}}}
	var deleted []string
	err := CleanupDetachedSides(context.Background(), repo, func(_ context.Context, id string) error {
		deleted = append(deleted, id)
		switch id {
		case "busy":
			return apperror.New(409, "busy", nil)
		case "gone":
			return apperror.NewNotFoundError("conversation gone", nil)
		case "failed":
			return errors.New("disk failed")
		}
		return nil
	}, now)
	if err == nil || !strings.Contains(err.Error(), "detached sidekick failed") {
		t.Fatalf("sweep err=%v, want the one real delete failure", err)
	}
	want := []string{"boundary", "busy", "gone", "failed", "after-failure"}
	if strings.Join(deleted, ",") != strings.Join(want, ",") {
		t.Fatalf("deleted = %v, want %v", deleted, want)
	}
}

func TestCleanupDetachedSidesStopsOnCanceledContext(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	at := now.Add(-valueobject.SideRetention)
	repo := retentionListRepo{infos: []drepo.ConversationInfo{
		{ID: "one", SideDetachedAt: at},
		{ID: "two", SideDetachedAt: at},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	var deleted []string
	err := CleanupDetachedSides(ctx, repo, func(context.Context, string) error {
		deleted = append(deleted, "x")
		cancel()
		return nil
	}, now)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("sweep err=%v, want context canceled", err)
	}
	if len(deleted) != 1 {
		t.Fatalf("deletes after cancellation = %d, want the sweep to stop after one", len(deleted))
	}
}
