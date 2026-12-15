package skill

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

// learnedFrozenReason says why no learned change can pass the budget, or ""
// while one still can. A create needs room the learned bytes have not used up.
// A patch, merge, or delete needs a learned skill the loop owns at agent level
// to rewrite or remove. With no room and no such skill, every draft a pass
// could make is refused, so the model call would be spent on a certain refusal.
// A budget of zero or less refuses every change, whatever the library holds.
func learnedFrozenReason(budget int, live []LiveSkill) string {
	if budget <= 0 {
		return "no learned-skill budget is set"
	}
	used, owned := 0, 0
	for _, s := range live {
		used += aggregate.LearnedCatalogBytes(s.Root, s.Name, s.Description)
		if s.Root == enum.SkillRootNusashell && s.Level == enum.SkillLevelAgent {
			owned++
		}
	}
	if used < budget || owned > 0 {
		return ""
	}
	return "the learned skills leave no room for a new one, and the loop owns none of them to patch or remove"
}

// learnedFrozen answers learnedFrozenReason for the library a pass would
// review: the catalog and ownership reads the Skills page makes, read live.
func (deps ReviewDeps) learnedFrozen(ctx context.Context, workspace string) (string, error) {
	catalog, err := deps.Catalog.List(ctx, workspace)
	if err != nil {
		return "", err
	}
	live, err := candidateLive(ctx, deps.Ownership, catalog.Skills)
	if err != nil {
		return "", err
	}
	return learnedFrozenReason(deps.Budget(), live), nil
}
