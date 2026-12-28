package skill

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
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

// retentionOutcomes is the sweep's outcome store double: a fixed map, an
// optional read failure, and a record of the prune it was asked for.
type retentionOutcomes struct {
	byRoom      map[string]drepo.SkillBuildOutcome
	err         error
	pruneKeep   []string
	pruneBefore time.Time
	pruned      int
}

func (f *retentionOutcomes) Record(context.Context, drepo.SkillBuildOutcome) error { return nil }

func (f *retentionOutcomes) All(context.Context) (map[string]drepo.SkillBuildOutcome, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.byRoom, nil
}

func (f *retentionOutcomes) Prune(_ context.Context, keep []string, before time.Time) error {
	f.pruned++
	f.pruneKeep = keep
	f.pruneBefore = before
	return nil
}

// emptyOutcomes is a store with no rows — every builder room reads as
// having submitted nothing.
func emptyOutcomes() *retentionOutcomes {
	return &retentionOutcomes{byRoom: map[string]drepo.SkillBuildOutcome{}}
}

// Only a skill room — review or builder — created strictly more than a
// day before now is offered to the delete: ordinary and automation rooms
// never are, the exact 24-hour boundary stays, a nanosecond past it goes,
// and a room with no recorded creation time is not eligible.
func TestCleanupSkillRoomsSelectsOnlyExpiredSkillRooms(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-skillRoomRetentionAge)
	infos := []drepo.ConversationInfo{
		{ID: "ordinary-old", CreatedAt: now.Add(-72 * time.Hour)},
		{ID: "automation-old", AutomationID: "au_1", CreatedAt: now.Add(-72 * time.Hour)},
		{ID: "review-expired", ReviewOf: "conv:c_src", CreatedAt: now.Add(-25 * time.Hour)},
		{ID: "build-owner-expired", Build: valueobject.SkillBuild{Source: valueobject.SkillBuildOwner}, CreatedAt: now.Add(-25 * time.Hour)},
		{ID: "build-nominated-expired", Build: valueobject.SkillBuild{Source: "c_src"}, CreatedAt: now.Add(-25 * time.Hour)},
		{ID: "build-boundary", Build: valueobject.SkillBuild{Source: valueobject.SkillBuildOwner}, CreatedAt: cutoff},
		{ID: "build-young", Build: valueobject.SkillBuild{Source: valueobject.SkillBuildOwner}, CreatedAt: now.Add(-time.Hour)},
		{ID: "build-no-time", Build: valueobject.SkillBuild{Source: valueobject.SkillBuildOwner}},
		{ID: "review-boundary", ReviewOf: "conv:c_src", CreatedAt: cutoff},
		{ID: "review-past-boundary", ReviewOf: "conv:c_src", CreatedAt: cutoff.Add(-time.Nanosecond)},
		{ID: "review-no-time", ReviewOf: "conv:c_src"},
		{ID: "review-recent", ReviewOf: "conv:c_src", CreatedAt: now.Add(-time.Hour)},
	}
	var deleted []string
	err := CleanupSkillRooms(t.Context(), &retentionConvs{infos: infos}, emptyOutcomes(), func(_ context.Context, id string) error {
		deleted = append(deleted, id)
		return nil
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"review-expired", "build-owner-expired", "build-nominated-expired", "review-past-boundary"}
	if !slices.Equal(deleted, want) {
		t.Fatalf("deleted = %v, want %v", deleted, want)
	}
}

// A refused delete does not stop the sweep: the next eligible room is
// still offered, and the returned error names the room that failed.
func TestCleanupSkillRoomsDeleteErrorDoesNotStopSweep(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	old := now.Add(-48 * time.Hour)
	infos := []drepo.ConversationInfo{
		{ID: "skill-a", ReviewOf: "conv:c_src", CreatedAt: old},
		{ID: "skill-b", ReviewOf: "conv:c_src", CreatedAt: old},
	}
	sentinel := errors.New("delete refused")
	var deleted []string
	err := CleanupSkillRooms(t.Context(), &retentionConvs{infos: infos}, emptyOutcomes(), func(_ context.Context, id string) error {
		deleted = append(deleted, id)
		if id == "skill-a" {
			return sentinel
		}
		return nil
	}, now)
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want it to wrap the delete failure", err)
	}
	if !strings.Contains(err.Error(), "skill-a") {
		t.Fatalf("error must name the failed room: %v", err)
	}
	if !slices.Equal(deleted, []string{"skill-a", "skill-b"}) {
		t.Fatalf("deleted = %v, want both rooms attempted", deleted)
	}
}

// A list failure ends the sweep before any delete runs.
func TestCleanupSkillRoomsListError(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	listErr := errors.New("list failed")
	infos := []drepo.ConversationInfo{
		{ID: "skill-a", ReviewOf: "conv:c_src", CreatedAt: now.Add(-48 * time.Hour)},
	}
	calls := 0
	err := CleanupSkillRooms(t.Context(), &retentionConvs{infos: infos, err: listErr}, emptyOutcomes(), func(context.Context, string) error {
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
func TestCleanupSkillRoomsCanceledContext(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	old := now.Add(-48 * time.Hour)
	infos := []drepo.ConversationInfo{
		{ID: "skill-a", ReviewOf: "conv:c_src", CreatedAt: old},
		{ID: "skill-b", ReviewOf: "conv:c_src", CreatedAt: old},
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var deleted []string
	err := CleanupSkillRooms(ctx, &retentionConvs{infos: infos}, emptyOutcomes(), func(_ context.Context, id string) error {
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
	err = CleanupSkillRooms(ctx, &retentionConvs{infos: infos}, emptyOutcomes(), func(_ context.Context, id string) error {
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
	if !slices.Equal(deleted, []string{"skill-a"}) {
		t.Fatalf("deleted = %v, want the sweep to stop after the first", deleted)
	}
}

// A canceled sweep returns before the prune: keep would still name rooms
// the sweep never reached, so pruning on it could drop their rows.
func TestCleanupSkillRoomsCancelSkipsPrune(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	old := now.Add(-72 * time.Hour)
	build := valueobject.SkillBuild{Source: valueobject.SkillBuildOwner}
	infos := []drepo.ConversationInfo{
		{ID: "builder-a", Build: build, CreatedAt: old},
		{ID: "builder-b", Build: build, CreatedAt: old},
	}
	outcomes := emptyOutcomes()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := CleanupSkillRooms(ctx, &retentionConvs{infos: infos}, outcomes, func(context.Context, string) error {
		return nil
	}, now)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if outcomes.pruned != 0 {
		t.Fatalf("prune ran %d times under a canceled context", outcomes.pruned)
	}
}

// A builder room whose recorded outcome is refused is kept for a week from
// creation — at 25 hours and at exactly 7 days — while an installed build's
// room, a room with no outcome, and every review room keep the day.
func TestCleanupSkillRoomsRefusedBuildRetention(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	build := valueobject.SkillBuild{Source: valueobject.SkillBuildOwner}
	infos := []drepo.ConversationInfo{
		{ID: "refused-25h", Build: build, CreatedAt: now.Add(-25 * time.Hour)},
		{ID: "refused-7d", Build: build, CreatedAt: now.Add(-refusedBuildRetentionAge)},
		{ID: "refused-past-7d", Build: build, CreatedAt: now.Add(-refusedBuildRetentionAge - time.Nanosecond)},
		{ID: "installed-25h", Build: build, CreatedAt: now.Add(-25 * time.Hour)},
		{ID: "no-outcome-25h", Build: build, CreatedAt: now.Add(-25 * time.Hour)},
		{ID: "review-25h", ReviewOf: "conv:c_src", CreatedAt: now.Add(-25 * time.Hour)},
	}
	outcomes := &retentionOutcomes{byRoom: map[string]drepo.SkillBuildOutcome{
		"refused-25h":     {RoomID: "refused-25h", Result: enum.SkillBuildRefused},
		"refused-7d":      {RoomID: "refused-7d", Result: enum.SkillBuildRefused},
		"refused-past-7d": {RoomID: "refused-past-7d", Result: enum.SkillBuildRefused},
		"installed-25h":   {RoomID: "installed-25h", Result: enum.SkillBuildInstalled},
	}}
	var deleted []string
	err := CleanupSkillRooms(t.Context(), &retentionConvs{infos: infos}, outcomes, func(_ context.Context, id string) error {
		deleted = append(deleted, id)
		return nil
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"refused-past-7d", "installed-25h", "no-outcome-25h", "review-25h"}
	if !slices.Equal(deleted, want) {
		t.Fatalf("deleted = %v, want %v", deleted, want)
	}
	// The prune kept every builder room on the list — refused ones included.
	if outcomes.pruned != 1 {
		t.Fatalf("prune ran %d times, want once", outcomes.pruned)
	}
	for _, id := range []string{"refused-25h", "refused-7d", "refused-past-7d", "installed-25h", "no-outcome-25h"} {
		if !slices.Contains(outcomes.pruneKeep, id) {
			t.Errorf("prune keep lacks builder room %s", id)
		}
	}
	if !outcomes.pruneBefore.Equal(now) {
		t.Errorf("prune before = %v, want the sweep's now", outcomes.pruneBefore)
	}
}

// When the outcomes cannot be read, builder rooms are skipped in that
// sweep — none is deleted — the error is joined into the answer, review
// rooms are still swept, and the prune still runs with every builder
// room's id so no live room loses its row.
func TestCleanupSkillRoomsOutcomesErrorSkipsBuilders(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	old := now.Add(-72 * time.Hour)
	build := valueobject.SkillBuild{Source: valueobject.SkillBuildOwner}
	readErr := errors.New("outcomes store gone")
	infos := []drepo.ConversationInfo{
		{ID: "builder-old", Build: build, CreatedAt: old},
		{ID: "review-old", ReviewOf: "conv:c_src", CreatedAt: old},
	}
	outcomes := &retentionOutcomes{err: readErr}
	var deleted []string
	err := CleanupSkillRooms(t.Context(), &retentionConvs{infos: infos}, outcomes, func(_ context.Context, id string) error {
		deleted = append(deleted, id)
		return nil
	}, now)
	if !errors.Is(err, readErr) {
		t.Fatalf("error = %v, want it to wrap the outcomes read failure", err)
	}
	if !slices.Equal(deleted, []string{"review-old"}) {
		t.Fatalf("deleted = %v, want only the review room", deleted)
	}
	if outcomes.pruned != 1 || !slices.Equal(outcomes.pruneKeep, []string{"builder-old"}) {
		t.Fatalf("prune = %d keep %v, want one run keeping the builder room", outcomes.pruned, outcomes.pruneKeep)
	}
}
