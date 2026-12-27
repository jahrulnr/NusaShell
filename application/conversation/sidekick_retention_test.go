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

func TestCleanupDetachedSidekicksSelectsOnlyExpiredMarks(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	expiredAt := now.Add(-valueobject.SidekickRetention)
	repo := retentionListRepo{infos: []drepo.ConversationInfo{
		{ID: "ordinary"},
		{ID: "live-side", SidekickOf: "lead"},
		{ID: "young", SidekickOf: "lead", SidekickDetachedAt: now.Add(-valueobject.SidekickRetention + time.Nanosecond)},
		{ID: "boundary", SidekickOf: "lead", SidekickDetachedAt: expiredAt},
		{ID: "busy", SidekickOf: "lead", SidekickDetachedAt: expiredAt.Add(-time.Hour)},
		{ID: "gone", SidekickOf: "lead", SidekickDetachedAt: expiredAt.Add(-time.Hour)},
		{ID: "failed", SidekickOf: "lead", SidekickDetachedAt: expiredAt.Add(-time.Hour)},
		{ID: "after-failure", SidekickOf: "lead", SidekickDetachedAt: expiredAt.Add(-time.Hour)},
	}}
	var deleted []string
	err := CleanupDetachedSidekicks(context.Background(), repo, func(_ context.Context, id string) error {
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

func TestCleanupDetachedSidekicksStopsOnCanceledContext(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	at := now.Add(-valueobject.SidekickRetention)
	repo := retentionListRepo{infos: []drepo.ConversationInfo{
		{ID: "one", SidekickDetachedAt: at},
		{ID: "two", SidekickDetachedAt: at},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	var deleted []string
	err := CleanupDetachedSidekicks(ctx, repo, func(context.Context, string) error {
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
