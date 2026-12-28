package skill

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// skillRoomRetentionAge is how long a skill room is kept: strictly more
// than a day from creation, then the sweep may delete it. The boundary
// itself stays — "older than a day", not "a day or older".
const skillRoomRetentionAge = 24 * time.Hour

// refusedBuildRetentionAge is how long a builder room whose skill was
// refused is kept: a week from creation, so the owner can read the reason
// and submit the same call again. An installed build's room is machinery
// like any other and keeps the day.
const refusedBuildRetentionAge = 7 * 24 * time.Hour

// CleanupSkillRooms deletes every skill room — review or builder — created
// strictly more than its retention age before now. Both kinds are
// machinery, and the room's own mark makes it eligible: ReviewOf for a
// review room, Build for a builder room. Ordinary rooms, automation rooms,
// and rooms whose creation time was never recorded are never offered to
// the delete. Age is the room's own CreatedAt, not its last activity. A
// builder room whose recorded outcome is refused is kept for
// refusedBuildRetentionAge instead, so its refusal stays readable and its
// create submittable.
//
// deleteIdle is the idle-guarded delete: a room with a running or queued
// turn is refused, not preempted, and a later sweep retries it. One
// room's failure never stops the others — each is wrapped with its id and
// the sweep returns them joined. A list failure ends the sweep before any
// delete; a canceled context stops it between deletes, joined with the
// failures already seen. The pass's state row and telemetry are untouched:
// a deleted room's model calls stay in the ledger, and the state row keeps
// naming the room it last ran until the next pass rewrites it.
//
// outcomes is the builder rooms' recorded results: it decides which builder
// rooms earn the week and, after the deletes, which outcome rows are pruned
// — every builder room on the list keeps its row, a gone room's row older
// than now goes. When the outcomes cannot be read, builder rooms are
// skipped in that sweep and the error is joined; review rooms are still
// swept. A nil store skips builder rooms the same way, silently.
func CleanupSkillRooms(ctx context.Context, rooms drepo.Conversation, outcomes drepo.SkillBuildOutcomes, deleteIdle func(context.Context, string) error, now time.Time) error {
	infos, err := rooms.List(ctx)
	if err != nil {
		return err
	}
	var byRoom map[string]drepo.SkillBuildOutcome
	var outcomesErr error
	if outcomes != nil {
		byRoom, outcomesErr = outcomes.All(ctx)
	}
	outcomesOK := outcomes != nil && outcomesErr == nil
	cutoff := now.Add(-skillRoomRetentionAge)
	refusedCutoff := now.Add(-refusedBuildRetentionAge)
	keep := make([]string, 0, len(infos))
	var errs []error
	if outcomesErr != nil {
		errs = append(errs, outcomesErr)
	}
	for _, info := range infos {
		if info.Build.IsZero() && info.ReviewOf == "" {
			continue
		}
		if !info.Build.IsZero() {
			keep = append(keep, info.ID)
		}
		if info.CreatedAt.IsZero() {
			continue
		}
		builder := !info.Build.IsZero()
		if builder && !outcomesOK {
			continue
		}
		age := cutoff
		if builder {
			if o, ok := byRoom[info.ID]; ok && o.Result == enum.SkillBuildRefused {
				age = refusedCutoff
			}
		}
		if !info.CreatedAt.Before(age) {
			continue
		}
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			return errors.Join(errs...)
		}
		if err := deleteIdle(ctx, info.ID); err != nil {
			errs = append(errs, fmt.Errorf("skill room %s: %w", info.ID, err))
		}
	}
	errs = append(errs, pruneOutcomes(ctx, outcomes, keep, now))
	return errors.Join(errs...)
}

// pruneOutcomes drops the outcome rows of builder rooms that are gone. It
// runs after the deletes with the ids the list read at the start held, so
// a room this sweep deleted keeps its row until the next pass — keep never
// shrinks mid-sweep, and a canceled sweep never reaches it. A nil store or
// a failed prune is reported, never fatal to the sweep's deletes.
func pruneOutcomes(ctx context.Context, outcomes drepo.SkillBuildOutcomes, keep []string, now time.Time) error {
	if outcomes == nil {
		return nil
	}
	return outcomes.Prune(ctx, keep, now)
}
