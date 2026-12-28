package skill

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// triageScope is the state row a triage pass runs under. It is no project
// and no room, so it can never collide with a review scope: a project scope
// starts with "p_" and a room scope with "conv:".
const triageScope = "library"

// triageLabel is what the Skills page calls that row.
const triageLabel = "Skill library"

// triageCooldown is the least time between two triage passes.
const triageCooldown = 24 * time.Hour

// triageShare is the part of the budget a triage pass tries to free: a tenth.
const triageShare = 10

// triageDue answers the library row's state when a triage pass should run
// in place of the review that was due: the instructions are configured,
// the learned library has no room for a new skill, at least two learned
// skills are the loop's to merge, the row's own day has passed, and its
// in-flight claim is free. A failed read logs skill_triage at WARN and the
// ordinary review goes on — a missed triage is cheap.
func (deps ReviewDeps) triageDue(ctx context.Context, now time.Time) (drepo.SkillReviewState, bool) {
	var none drepo.SkillReviewState
	if deps.TriageInstructions == "" {
		return none, false
	}
	budget := deps.Budget()
	if budget <= 0 {
		return none, false
	}
	live, err := deps.learnedLive(ctx, deps.Fallback)
	if err != nil {
		deps.log().Warn("skill_triage", "err", err)
		return none, false
	}
	used, owned := learnedUse(live)
	if aggregate.LearnedLibraryHasRoom(used, budget) || owned < 2 {
		return none, false
	}
	st, _, err := deps.State.Get(ctx, triageScope)
	if err != nil {
		deps.log().Warn("skill_triage", "scope", triageScope, "err", err)
		return none, false
	}
	if !st.LastPassAt.IsZero() && now.Sub(st.LastPassAt) < triageCooldown {
		return none, false
	}
	if st.InFlightUntil.After(now) {
		return none, false
	}
	won, err := deps.State.ClaimInFlight(ctx, triageScope, now, now.Add(deps.inFlightTTL()))
	if err != nil {
		deps.log().Warn("skill_triage", "scope", triageScope, "err", err)
		return none, false
	}
	if !won {
		return none, false
	}
	st.Scope, st.Label = triageScope, triageLabel
	st.InFlightUntil = now.Add(deps.inFlightTTL())
	if err := deps.State.Save(ctx, st); err != nil {
		deps.log().Warn("skill_triage", "scope", triageScope, "err", err)
	}
	return st, true
}

// triagePass runs one claimed triage pass: read the live library once for
// the brief's numbers and index, then hand the shared pass runner the
// triage room's launch fields. The room's reviewOf mark is the library
// scope itself, its facts are empty on purpose — only a read citation can
// be proven — and its outcome lands on the library row like any pass's.
func (deps ReviewDeps) triagePass(st drepo.SkillReviewState, triggerAt time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), deps.sendTimeout())
	defer cancel()
	live, err := deps.learnedLive(ctx, deps.Fallback)
	if err != nil {
		deps.recordPass(st, "", triggerAt, st.RoomID, reviewResultUnavailable, err.Error()+" (no turn ran)", "", 0, 0, 0)
		return
	}
	budget := deps.Budget()
	used, _ := learnedUse(live)
	target := used - (budget - budget/triageShare)
	launch := ReviewLaunch{
		ReviewOf:  triageScope,
		Title:     "Skill triage · " + triggerAt.Format("2 Jan 15:04"),
		LabelBase: valueobject.RoleLabel("skill-triage"),
		Workspace: deps.Fallback,
		Message:   triageBrief(deps.TriageInstructions, used, budget, target, triageIndex(live)),
	}
	deps.runPass(ctx, st, "", triggerAt, launch, Facts{})
}

// triageIndex is the brief's {{index}}: one line per learned skill the loop
// owns at agent level — the only skills a merge may touch — sorted by name,
// each with the bytes its name and description cost and its full
// description on one line.
func triageIndex(live []LiveSkill) string {
	var rows []LiveSkill
	for _, s := range live {
		if s.Root == enum.SkillRootNusashell && s.Level == enum.SkillLevelAgent {
			rows = append(rows, s)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	var b strings.Builder
	for _, s := range rows {
		desc := strings.ReplaceAll(s.Description, "\n", " ")
		fmt.Fprintf(&b, "- %s (%d bytes): %s\n", s.Name,
			aggregate.LearnedCatalogBytes(s.Root, s.Name, s.Description), desc)
	}
	return strings.TrimRight(b.String(), "\n")
}

// triageBrief renders the triage instruction asset: how full the library
// is, the bytes the pass aims to free, and the index of skills it may
// merge.
func triageBrief(instructions string, used, budget, target int, index string) string {
	return strings.NewReplacer(
		"{{library}}", fmt.Sprintf("learned skills use %d of %d bytes, names and descriptions together.", used, budget),
		"{{target}}", fmt.Sprint(target),
		"{{index}}", index,
	).Replace(instructions)
}
