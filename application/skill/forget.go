package skill

import (
	"context"
	"log/slog"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// forgetMissing drops the ownership rows of learned skills whose files were
// deleted outside NusaShell, so a name nobody holds is free again. It is
// housekeeping beside the caller's own work: a failure is logged and the
// caller goes on, because the orphan diagnostic and the orphan-row rule
// still tell the truth about a row that stayed.
func forgetMissing(ctx context.Context, library *LibraryWrites, deletions repository.SkillDeletions, now time.Time) {
	if deletions == nil {
		return
	}
	retirement, err := aggregate.NewSkillProposalRetirement("the skill's file was deleted", now)
	if err != nil {
		slog.Warn("could not forget deleted skills", "err", err)
		return
	}
	var names []string
	err = library.Run(ctx, func(ctx context.Context) error {
		var err error
		names, err = deletions.ForgetMissing(ctx, retirement)
		return err
	})
	if err != nil {
		// A reset being settled owns the library for a moment; the next read
		// tries again, so this pass stays silent. Anything else is worth a
		// line in the log.
		if apperror.As(err).StatusCode() == apperror.StatusConflict {
			return
		}
		slog.Warn("could not forget deleted skills", "err", err)
		return
	}
	if len(names) > 0 {
		slog.Info("forgot learned skills whose files are gone", "skills", names)
	}
}
