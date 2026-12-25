package skill

import (
	"context"
	"fmt"
	"strings"
	"time"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// NominateInput is one nomination from a review pass.
type NominateInput struct {
	Topic    string
	Brief    string
	Evidence Citation
	Now      time.Time
}

// NominateDeps are what a nomination needs beyond StartBuild's deps.
type NominateDeps struct {
	Build  BuildDeps
	Manage ManageDeps // its Convs and Passes prove the evidence as skill_manage does
	Limit  func() int // skills.builder.daily_nominations
	// Recent counts builder rooms whose Build.Source is a room id, created
	// at or after since — the rolling day's spent nominations.
	Recent func(ctx context.Context, since time.Time) (int, error)
}

// Nominate proves the evidence against the review pass's facts and starts
// a build whose source is the nominating room. It answers the builder
// room's id.
func Nominate(ctx context.Context, deps NominateDeps, in NominateInput) (string, error) {
	convID := dservice.ConversationID(ctx)
	if convID == "" {
		return "", fmt.Errorf("a nomination runs inside a conversation turn")
	}
	conv, err := deps.Manage.Convs.Load(ctx, convID)
	if err != nil {
		return "", err
	}
	// A room in a local-models-only project never feeds a builder: the
	// nomination's evidence is that room's content and the build room
	// sits outside the rule (ADR-0021 point 5).
	if conv.ProjectID() != "" {
		p, err := deps.Build.Projects.Get(ctx, conv.ProjectID())
		if err != nil {
			return "", err
		}
		if p.LocalModelsOnly() {
			return "", apperror.NewCoded(409, "local_models_only", "This project uses local models only, so its content can only go to threads under the same rule.", nil)
		}
	}
	// The same facts path skill_manage uses: only a review room with a
	// running pass has citable evidence, so anything else gets the 409.
	facts, err := manageFacts(ctx, deps.Manage, conv)
	if err != nil {
		return "", err
	}
	if _, problem := proveEvidence(in.Evidence, facts); problem != "" {
		return "", apperror.New(400, "the nomination's evidence: "+problem, nil)
	}
	limit := deps.Limit()
	if limit <= 0 {
		return "", apperror.NewCoded(409, "nominations_off", "review nominations are off (skills.builder.daily_nominations is 0)", nil)
	}
	recent, err := deps.Recent(ctx, in.Now.Add(-24*time.Hour))
	if err != nil {
		return "", err
	}
	if recent >= limit {
		return "", apperror.NewCoded(409, "nominations_spent", fmt.Sprintf("today's %d review nominations are spent", limit), nil)
	}
	brief := in.Brief + "\n\nNominated by the skill review pass. The evidence it cited: " + citedLine(in.Evidence)
	return StartBuild(ctx, deps.Build, BuildRequest{
		Topic:   in.Topic,
		Brief:   brief,
		Project: conv.ProjectID(),
		Source:  convID,
	})
}

// citedLine renders the nomination's citation for the builder's brief: the
// quoted words, the call it names, or the owner turns a repeat rests on.
func citedLine(c Citation) string {
	switch c.Kind {
	case "call":
		return fmt.Sprintf("call %s (%s)", c.Call, c.Tool)
	case "repeat":
		return "owner turns " + strings.Join(c.Turns, ", ")
	default:
		return c.Quote
	}
}
