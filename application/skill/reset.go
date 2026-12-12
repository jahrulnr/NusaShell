package skill

import (
	"context"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// ResetDeps are the ports the learned-library reset needs: the store
// adapter that owns the quarantine protocol, the shared write gate that
// serializes the wipe with every ordinary write, and the audit log the
// successful reset reports to once.
type ResetDeps struct {
	Resets  repository.SkillResets
	Library *LibraryWrites
	Log     repository.Logger
}

// ResetLearned wipes the learned skill library for good: every discoverable
// skill directory in the nusashell root — .archive included — and every
// stored proposal and nusashell ownership row, pending and decided alike.
// Owner, builtin, plugin, and workspace roots are never touched, so a name
// another root holds simply becomes visible again. The wipe runs under the
// library gate's locked section — the one place allowed to write while a
// marker stands — and a successful one is audited once as "skills-reset".
func ResetLearned(ctx context.Context, deps ResetDeps) (repository.SkillResetResult, error) {
	if deps.Resets == nil {
		return repository.SkillResetResult{}, errors.New("the skill reset store is not configured")
	}
	var result repository.SkillResetResult
	err := deps.Library.Locked(ctx, func(ctx context.Context) error {
		var err error
		result, err = deps.Resets.ResetLearned(ctx)
		return err
	})
	if err != nil {
		return result, err
	}
	if deps.Log != nil {
		_ = deps.Log.Append(ctx, "skills-reset", map[string]int{
			"removedSkills":    result.RemovedSkills,
			"removedProposals": result.RemovedProposals,
		})
	}
	return result, nil
}
