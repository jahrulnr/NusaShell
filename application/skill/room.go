package skill

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// learnedUse sums the learned bytes and counts the agent-owned learned
// skills a live list holds — the two reads learnedFrozenReason judges.
func learnedUse(live []LiveSkill) (used, owned int) {
	for _, s := range live {
		used += aggregate.LearnedCatalogBytes(s.Root, s.Name, s.Description)
		if s.Root == enum.SkillRootNusashell && s.Level == enum.SkillLevelAgent {
			owned++
		}
	}
	return used, owned
}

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
	used, owned := learnedUse(live)
	if used < budget || owned > 0 {
		return ""
	}
	return "the learned skills leave no room for a new one, and the loop owns none of them to patch or remove"
}

// learnedLive is the catalog and ownership read every learned-library
// judgment shares: the skills a workspace's catalog lists, resolved to the
// live rows the loop may change.
func (deps ReviewDeps) learnedLive(ctx context.Context, workspace string) ([]LiveSkill, error) {
	catalog, err := deps.Catalog.List(ctx, workspace)
	if err != nil {
		return nil, err
	}
	return candidateLive(ctx, deps.Ownership, catalog.Skills)
}

// learnedFrozen answers learnedFrozenReason for the library a pass would
// review: the catalog and ownership reads the Skills page makes, read live.
// It also answers the used bytes and the budget it judged, so the brief's
// library line reads the same catalog list the frozen check did.
func (deps ReviewDeps) learnedFrozen(ctx context.Context, workspace string) (frozen string, used, budget int, err error) {
	live, err := deps.learnedLive(ctx, workspace)
	if err != nil {
		return "", 0, 0, err
	}
	budget = deps.Budget()
	used, _ = learnedUse(live)
	return learnedFrozenReason(budget, live), used, budget, nil
}

// LearnedUse answers the learned-skill bytes the live catalog holds.
func LearnedUse(ctx context.Context, catalog drepo.Skills, workspace string) (int, error) {
	cat, err := catalog.List(ctx, workspace)
	if err != nil {
		return 0, err
	}
	used := 0
	for _, s := range cat.Skills {
		used += aggregate.LearnedCatalogBytes(enum.SkillRoot(s.Source), s.Name, s.Description)
	}
	return used, nil
}
