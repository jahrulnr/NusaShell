package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	appjob "github.com/jahrulnr/nusashell/application/job"
	appleaderboard "github.com/jahrulnr/nusashell/application/leaderboard"
	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
	repoleaderboard "github.com/jahrulnr/nusashell/infrastructure/repository/leaderboard"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

// skillReview assembles the review pass's ports. The state rows and
// telemetry are the same stores the Skills page and Manage use; the
// launch is a real room turn — event origin, review model binding — and
// the room's compaction budget resolves through Deps.TurnLimits, the same
// per-room mechanism the tool allowlist uses.
func (e *engine) skillReview(fallback string) appskill.ReviewDeps {
	return appskill.ReviewDeps{
		Convs:        e.convs,
		Projects:     e.projectRepo,
		State:        reposkill.NewReviewStates(e.db),
		Calls:        e.calls,
		Verdict:      e.leaderboardVerdict(),
		Fallback:     fallback,
		Launch:       e.launchSkillReview,
		Passes:       e.skillPasses,
		Catalog:      e.skills,
		Ownership:    reposkill.NewOwnership(e.db),
		Budget:       e.skillCatalogBudget,
		Resolve:      e.resolveReviewModel,
		Instructions: prompt.UserPrompt("skill-review"),
		Cadence:      e.reviewCadence,
		Mode:         e.skillImprovementMode,
		Now:          time.Now,
		Log:          slog.Default(),
	}
}

// leaderboardVerdict answers the review brief's tier buckets through the
// #166 cache — the same snapshot file and the same settings serve.go feeds
// the leaderboard page, re-derived here because the page's service is
// composed after the skill surface. The service is read-only: no fetcher,
// no providers, no Run — Verdict is Cache.Load plus the domain decision,
// so the pass never touches the network. A config or cache that cannot be
// read answers nil, which the pass renders as bucket "unknown" everywhere.
func (e *engine) leaderboardVerdict() func(ctx context.Context, providerID, modelID string, effort enum.Effort) (valueobject.Verdict, error) {
	c, err := e.liveConfig()
	if err != nil {
		return nil
	}
	cache, err := repoleaderboard.New(filepath.Join(e.storageDir, "leaderboard", "cache.json"))
	if err != nil {
		return nil
	}
	lb := c.Leaderboard
	settings := appleaderboard.Settings{
		Thresholds: valueobject.Thresholds{
			FrontierMin: lb.Thresholds.Arena.FrontierMin,
			MidMin:      lb.Thresholds.Arena.MidMin,
		},
		Overrides: make(map[string]valueobject.Tier, len(lb.Overrides)),
		Aliases:   make(map[string]string, len(lb.Aliases)),
	}
	for key, raw := range lb.Overrides {
		if tier, ok := valueobject.ParseTier(raw); ok && tier != valueobject.TierUnknown {
			settings.Overrides[key] = tier
		}
	}
	for key, raw := range lb.Aliases {
		settings.Aliases[key] = strings.TrimSpace(raw)
	}
	svc := appleaderboard.New(appleaderboard.Deps{Cache: cache, Settings: settings})
	return svc.Verdict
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
	if u.Agent != "" {
		return "", "", fmt.Errorf("models.utility names agent %q, which cannot serve the review pass (it needs the harness tool surface) — set skills.review.model", u.Agent)
	}
	return u.Provider, u.Model, nil
}

// launchSkillReview runs the pass's one turn. The pass has already minted
// and stored the room id it is sending to, and every pass opens its own
// room, so the title — stamped with the pass's time — the project, the
// workspace, and the review mark all ride the options on that first turn.
// Every pass turn is event-origin so it never feeds the cadence again.
func (e *engine) launchSkillReview(ctx context.Context, req appskill.ReviewLaunch) (string, error) {
	if req.ConvID == "" {
		// Never let the transport mint an id the state does not know: that
		// room would run its first turn outside the review allowlist.
		return "", fmt.Errorf("the review pass has no room bound")
	}
	opts := appjob.SendOptions{
		Origin:        valueobject.TurnOrigin{Kind: enum.TurnOriginEvent, Name: "skill_review"},
		SystemPayload: true,
		Title:         req.Title,
		Project:       req.Project,
		Workspace:     req.Workspace,
		ReviewOf:      req.ReviewOf,
	}
	res, err := e.conversations.Send(ctx, req.ConvID, req.ProviderID, req.ModelID, req.Message, nil, opts, nil)
	// The room exists whether or not the turn settled — the state already
	// names it — so the id answers even on a failed send.
	return res.ConversationID, err
}

// reviewToolAllowlister is the production Deps.ToolAllowlist resolver: the
// room's own review mark names which rooms are review rooms, and exactly
// those get the read-and-manage surface. Every other room stays unbound —
// and a room without the mark can never reach skill_manage, because the
// tool itself is allowlist-only.
func reviewToolAllowlister() func(conv *aggregate.Conversation) ([]string, bool) {
	return func(conv *aggregate.Conversation) ([]string, bool) {
		if conv == nil || conv.ReviewOf() == "" {
			return nil, false
		}
		return dservice.ReviewRoomTools, true
	}
}

// reviewTurnLimiter is the production Deps.TurnLimits resolver: a review
// room's turns run under the pass's compaction budget — budget_percent,
// read live so a Settings change reaches the next pass — while the step
// cap stays the shared conversation.max_turn_steps every turn uses.
// Every other room stays unbound and runs the shared config.
func reviewTurnLimiter(live func() (config.Config, error)) func(conv *aggregate.Conversation) (dservice.TurnLimits, bool) {
	return func(conv *aggregate.Conversation) (dservice.TurnLimits, bool) {
		if conv == nil || conv.ReviewOf() == "" {
			return dservice.TurnLimits{}, false
		}
		c, err := live()
		if err != nil {
			return dservice.TurnLimits{}, false
		}
		return dservice.TurnLimits{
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
