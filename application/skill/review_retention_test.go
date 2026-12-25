package skill

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// retentionConvs answers List with a fixed projection — the sweep reads
// nothing else through the port.
type retentionConvs struct {
	drepo.Conversation
	infos []drepo.ConversationInfo
	err   error
}

func (f *retentionConvs) List(context.Context) ([]drepo.ConversationInfo, error) {
	return f.infos, f.err
}

// Only a review room created strictly more than a day before now is
// offered to the delete: ordinary and builder rooms never are, the exact
// 24-hour boundary stays, a nanosecond past it goes, and a room with no
// recorded creation time is not eligible.
func TestCleanupReviewRoomsSelectsOnlyExpiredReviews(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-reviewRetentionAge)
	infos := []drepo.ConversationInfo{
		{ID: "ordinary-old", CreatedAt: now.Add(-72 * time.Hour)},
		{ID: "review-expired", ReviewOf: "conv:c_src", CreatedAt: now.Add(-25 * time.Hour)},
		{ID: "builder-old", Build: valueobject.SkillBuild{Source: valueobject.SkillBuildOwner}, CreatedAt: now.Add(-72 * time.Hour)},
		{ID: "review-boundary", ReviewOf: "conv:c_src", CreatedAt: cutoff},
		{ID: "review-past-boundary", ReviewOf: "conv:c_src", CreatedAt: cutoff.Add(-time.Nanosecond)},
		{ID: "review-no-time", ReviewOf: "conv:c_src"},
		{ID: "review-recent", ReviewOf: "conv:c_src", CreatedAt: now.Add(-time.Hour)},
	}
	var deleted []string
	err := CleanupReviewRooms(t.Context(), &retentionConvs{infos: infos}, func(_ context.Context, id string) error {
		deleted = append(deleted, id)
		return nil
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"review-expired", "review-past-boundary"}
	if !slices.Equal(deleted, want) {
		t.Fatalf("deleted = %v, want %v", deleted, want)
	}
}

// A refused delete does not stop the sweep: the next eligible room is
// still offered, and the returned error names the room that failed.
func TestCleanupReviewRoomsDeleteErrorDoesNotStopSweep(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	old := now.Add(-48 * time.Hour)
	infos := []drepo.ConversationInfo{
		{ID: "review-a", ReviewOf: "conv:c_src", CreatedAt: old},
		{ID: "review-b", ReviewOf: "conv:c_src", CreatedAt: old},
	}
	sentinel := errors.New("delete refused")
	var deleted []string
	err := CleanupReviewRooms(t.Context(), &retentionConvs{infos: infos}, func(_ context.Context, id string) error {
		deleted = append(deleted, id)
		if id == "review-a" {
			return sentinel
		}
		return nil
	}, now)
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want it to wrap the delete failure", err)
	}
	if !strings.Contains(err.Error(), "review-a") {
		t.Fatalf("error must name the failed room: %v", err)
	}
	if !slices.Equal(deleted, []string{"review-a", "review-b"}) {
		t.Fatalf("deleted = %v, want both rooms attempted", deleted)
	}
}

// A list failure ends the sweep before any delete runs.
func TestCleanupReviewRoomsListError(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	listErr := errors.New("list failed")
	infos := []drepo.ConversationInfo{
		{ID: "review-a", ReviewOf: "conv:c_src", CreatedAt: now.Add(-48 * time.Hour)},
	}
	calls := 0
	err := CleanupReviewRooms(t.Context(), &retentionConvs{infos: infos, err: listErr}, func(context.Context, string) error {
		calls++
		return nil
	}, now)
	if !errors.Is(err, listErr) {
		t.Fatalf("error = %v, want the list failure", err)
	}
	if calls != 0 {
		t.Fatalf("delete ran %d times after a list failure", calls)
	}
}

// A canceled context stops the sweep between deletes: an already-canceled
// context deletes nothing, and a cancel inside one delete keeps the next
// eligible room. The context error joins any earlier failures.
func TestCleanupReviewRoomsCanceledContext(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	old := now.Add(-48 * time.Hour)
	infos := []drepo.ConversationInfo{
		{ID: "review-a", ReviewOf: "conv:c_src", CreatedAt: old},
		{ID: "review-b", ReviewOf: "conv:c_src", CreatedAt: old},
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var deleted []string
	err := CleanupReviewRooms(ctx, &retentionConvs{infos: infos}, func(_ context.Context, id string) error {
		deleted = append(deleted, id)
		return nil
	}, now)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	if len(deleted) != 0 {
		t.Fatalf("deleted = %v under a canceled context", deleted)
	}

	ctx, cancel = context.WithCancel(t.Context())
	deleted = nil
	first := true
	err = CleanupReviewRooms(ctx, &retentionConvs{infos: infos}, func(_ context.Context, id string) error {
		deleted = append(deleted, id)
		if first {
			first = false
			cancel()
		}
		return nil
	}, now)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-sweep error = %v, want context.Canceled", err)
	}
	if !slices.Equal(deleted, []string{"review-a"}) {
		t.Fatalf("deleted = %v, want the sweep to stop after the first", deleted)
	}
}
