package appconversation

import (
	"context"
	"errors"
	"fmt"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// CleanupDetachedSidekicks deletes every detached sidekick whose retention
// deadline has arrived. Selection reads only the detach mark: live
// sidekicks, ordinary rooms, and every other machine room are never offered
// to deletion. The idle-guarded delete means a room that somehow has work
// is refused and retried by the next sweep; not-found and busy are already
// the sweep's desired end state or a later retry, so they are not failures.
// Other per-room failures join without stopping the remaining rooms; a
// canceled context stops the sweep between deletes.
func CleanupDetachedSidekicks(ctx context.Context, rooms drepo.Conversation, deleteIdle func(context.Context, string) error, now time.Time) error {
	infos, err := rooms.List(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, info := range infos {
		if info.SidekickDetachedAt.IsZero() || now.Before(valueobject.SidekickRetentionDeadline(info.SidekickDetachedAt)) {
			continue
		}
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			return errors.Join(errs...)
		}
		if err := deleteIdle(ctx, info.ID); err != nil {
			status := apperror.As(err).StatusCode()
			if status == apperror.StatusNotFound || status == 409 {
				continue
			}
			errs = append(errs, fmt.Errorf("detached sidekick %s: %w", info.ID, err))
		}
	}
	return errors.Join(errs...)
}
