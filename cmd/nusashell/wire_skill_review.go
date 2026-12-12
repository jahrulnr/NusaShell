package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

// skillReview assembles the review pass's ports. The state rows and
// telemetry are the same stores the Skills page and Manage use; the
// launch is a real room turn — event origin, review model binding — and
// the room's own turn budgets resolve through Deps.TurnLimits, the same
// per-room mechanism the tool allowlist uses.
func (e *engine) skillReview(fallback string) appskill.ReviewDeps {
	return appskill.ReviewDeps{
		Convs:        e.convs,
		Projects:     e.projectRepo,
		State:        reposkill.NewReviewStates(e.db),
		Calls:        e.calls,
		Fallback:     fallback,
		Launch:       e.launchSkillReview,
		Resolve:      e.resolveReviewModel,
		Instructions: prompt.UserPrompt("skill-review"),
		Cadence:      e.reviewCadence,
		Mode:         e.skillImprovementMode,
		Now:          time.Now,
		Log:          slog.Default(),
	}
}

// skillImprovementMode reads skills.improvement from the live settings on
// every finished turn's gate — a Settings change reaches the next turn
// without a restart. An unreadable file answers "off": the loop stays
// closed rather than guessing at a mode.
func (e *engine) skillImprovementMode() string {
	c, err := e.liveConfig()
	if err != nil {
		return "off"
	}
	return c.Skills.Improvement
}

// skillCatalogBudget reads skills.catalog_max_bytes from the live settings
// on every check — a skill_manage call and the page's budget line both
// see the current value without a restart. An unreadable file answers 0,
// which the budget rules treat as "no budget set" and refuse writes with;
// it never means unlimited.
func (e *engine) skillCatalogBudget() int {
	c, err := e.liveConfig()
	if err != nil {
		return 0
	}
	return c.Skills.CatalogBudget()
}

// reviewCadence reads the pass cadence from live config on every trigger —
// a Settings change reaches the next finished turn without a restart. A
// config that fails to load answers 0, which disables the pass rather than
// guessing at a cadence.
func (e *engine) reviewCadence() int {
	c, err := e.liveConfig()
	if err != nil || c.Skills.Review.Cadence == nil {
		return 0
	}
	return *c.Skills.Review.Cadence
}

// resolveReviewModel answers the provider and model the review room binds:
// skills.review.model when set, the utility role otherwise — never the
// source room's model. An agent role cannot serve the pass: the review
// room's work is the harness tool surface, which an agent runtime does not
// have, so it is an unavailable pass with the reason recorded, not a silent
// fallback.
func (e *engine) resolveReviewModel(ctx context.Context) (string, string, error) {
	c, err := e.liveConfig()
	if err != nil {
		return "", "", err
	}
	r := c.Skills.Review.Model
	if r.Agent != "" {
		return "", "", fmt.Errorf("skills.review.model agent %q cannot serve the review pass: it needs the harness tool surface", r.Agent)
	}
	if r.Provider != "" && r.Model != "" {
		return r.Provider, r.Model, nil
	}
	u := c.Models.Utility
	return u.Provider, u.Model, nil
}

// launchSkillReview runs the pass's one turn. The pass has already minted
// and stored the room id it is sending to, so a fresh room is created under
// that id and its title, project, and workspace ride the options on that
// first turn only — a recorded room keeps its metadata and binding. Every
// pass turn is event-origin so it never feeds the cadence again.
func (e *engine) launchSkillReview(ctx context.Context, req appskill.ReviewLaunch) (string, error) {
	if req.ConvID == "" {
		// Never let the transport mint an id the state does not know: that
		// room would run its first turn outside the review allowlist.
		return "", fmt.Errorf("the review pass has no room bound")
	}
	opts := appjob.SendOptions{
		Origin:        valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "skill_review"},
		SystemPayload: true,
	}
	if req.Fresh {
		opts.Title = req.Title
		opts.Project = req.Project
		opts.Workspace = req.Workspace
	}
	res, err := e.conversations.Send(ctx, req.ConvID, req.ProviderID, req.ModelID, req.Message, nil, opts, nil)
	// The room exists whether or not the turn settled — the state already
	// names it — so the id answers even on a failed send.
	return res.ConversationID, err
}

// reviewToolAllowlister is the production Deps.ToolAllowlist resolver: the
// review state names which rooms are review rooms, and exactly those get
// the read-and-manage surface. Every other room stays unbound — and a room
// the state does not name can never reach skill_manage, because the tool
// itself is allowlist-only.
func reviewToolAllowlister(db *sql.DB) func(conv *aggregate.Conversation) ([]string, bool) {
	states := reposkill.NewReviewStates(db)
	return func(conv *aggregate.Conversation) ([]string, bool) {
		if conv == nil {
			return nil, false
		}
		if _, ok, err := states.RoomScope(context.Background(), conv.ID()); err == nil && ok {
			return dservice.ReviewRoomTools, true
		}
		return nil, false
	}
}

// reviewTurnLimiter is the production Deps.TurnLimits resolver: a review
// room's turns run under the configured pass budgets — max_iterations as
// the step cap, budget_percent as the compaction threshold — read live so
// a Settings change reaches the next pass. Every other room stays unbound
// and runs the shared config.
func reviewTurnLimiter(db *sql.DB, live func() (config.Config, error)) func(conv *aggregate.Conversation) (dservice.TurnLimits, bool) {
	states := reposkill.NewReviewStates(db)
	return func(conv *aggregate.Conversation) (dservice.TurnLimits, bool) {
		if conv == nil {
			return dservice.TurnLimits{}, false
		}
		if _, ok, err := states.RoomScope(context.Background(), conv.ID()); err != nil || !ok {
			return dservice.TurnLimits{}, false
		}
		c, err := live()
		if err != nil {
			return dservice.TurnLimits{}, false
		}
		return dservice.TurnLimits{
			MaxSteps:         c.Skills.Review.MaxIterations,
			CompactBudgetPct: c.Skills.Review.BudgetPercent,
		}, true
	}
}

// liveConfig reads the settings file fresh, the same way the utility and
// guard roles do — model and cadence changes apply to the next trigger.
func (e *engine) liveConfig() (config.Config, error) {
	var c config.Config
	err := c.Load(e.configStore, e.configPath)
	return c, err
}
