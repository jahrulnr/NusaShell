package skill

import (
	"context"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// ResetDeps is the learned root the wipe runs through, plus the audit log
// the successful reset reports to once.
type ResetDeps struct {
	Learned repository.LearnedSkills
	Log     repository.Logger
}

// ResetLearned wipes the learned skill library for good: every folder in
// the nusashell root. Owner, builtin, plugin, and workspace roots are
// never touched, so a name another root holds simply becomes visible
// again. The answer is how many folders went; an empty library answers 0.
func ResetLearned(ctx context.Context, deps ResetDeps) (int, error) {
	if deps.Learned == nil {
		return 0, errors.New("the learned skill root is not configured")
	}
	removed, err := deps.Learned.Reset(ctx)
	if err != nil {
		return removed, err
	}
	if deps.Log != nil {
		_ = deps.Log.Append(ctx, "skills-reset", map[string]int{
			"removedSkills": removed,
		})
	}
	return removed, nil
}
