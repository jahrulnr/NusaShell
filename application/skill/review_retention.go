package skill

import (
	"context"
	"errors"
	"fmt"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// reviewRetentionAge is how long a review room is kept: strictly more than
// a day from creation, then the sweep may delete it. The boundary itself
// stays — "older than a day", not "a day or older".
const reviewRetentionAge = 24 * time.Hour

// CleanupReviewRooms deletes every review room created strictly more than
// reviewRetentionAge before now. A review room is machinery — each pass
// mints a fresh one — so only ReviewOf marks eligibility: ordinary rooms,
// builder rooms, and rooms whose creation time was never recorded are
// never offered to the delete. Age is the room's own CreatedAt, not its
// last activity.
//
// deleteIdle is the idle-guarded delete: a room with a running or queued
// turn is refused, not preempted, and a later sweep retries it. One
// room's failure never stops the others — each is wrapped with its id and
// the sweep returns them joined. A list failure ends the sweep before any
// delete; a canceled context stops it between deletes, joined with the
// failures already seen. The pass's state row and telemetry are untouched:
// a deleted room's model calls stay in the ledger, and the state row keeps
// naming the room it last ran until the next pass rewrites it.
func CleanupReviewRooms(ctx context.Context, rooms drepo.Conversation, deleteIdle func(context.Context, string) error, now time.Time) error {
	infos, err := rooms.List(ctx)
	if err != nil {
		return err
	}
	cutoff := now.Add(-reviewRetentionAge)
	var errs []error
	for _, info := range infos {
		if info.ReviewOf == "" || info.CreatedAt.IsZero() || !info.CreatedAt.Before(cutoff) {
			continue
		}
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			return errors.Join(errs...)
		}
		if err := deleteIdle(ctx, info.ID); err != nil {
			errs = append(errs, fmt.Errorf("review room %s: %w", info.ID, err))
		}
	}
	return errors.Join(errs...)
}
