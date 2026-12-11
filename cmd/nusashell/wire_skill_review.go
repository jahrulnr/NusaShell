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
		Now:          time.Now,
		Log:          slog.Default(),
	}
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

// launchSkillReview runs the pass's one turn. A fresh room is created by
// the send itself — title, project, and workspace ride the options — and
// every pass turn is event-origin so it never feeds the cadence again.
func (e *engine) launchSkillReview(ctx context.Context, req appskill.ReviewLaunch) (string, error) {
	opts := appjob.SendOptions{
		Origin:        valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "skill_review"},
		SystemPayload: true,
	}
	if req.ConvID == "" {
		opts.Title = req.Title
		opts.Project = req.Project
		opts.Workspace = req.Workspace
	}
	res, err := e.conversations.Send(ctx, req.ConvID, req.ProviderID, req.ModelID, req.Message, nil, opts, nil)
	if err != nil {
		return "", err
	}
	return res.ConversationID, nil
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
