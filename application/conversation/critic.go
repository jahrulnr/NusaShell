package appconversation

import (
	"context"
	"time"

	appagent "github.com/jahrulnr/nusashell/application/agent"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/prompt"
)

// CritiqueRequest is one fusion critic review: the lead room it serves, the
// critic side the fusion picked, and what the lead asked to review.
type CritiqueRequest struct {
	// LeadConversationID is the lead room the review serves: the calls
	// record under its id and it names the room whose folders the critic
	// reads.
	LeadConversationID string
	// Side is the fusion's critic side: a provider model or an agent, with
	// how it runs.
	Side valueobject.FusionSide
	// Checkpoint is what is reviewed: "plan" or "result".
	Checkpoint string
	// Message is what the lead asked the critic to review, complete on its
	// own.
	Message string
}

// Critique runs one fusion critic review and stores nothing in the lead's
// history: a provider-model critic runs the bounded read-and-search loop
// under the lead room's own driver, an agent critic runs one read-only
// one-shot session on this computer. Either way the review text is the
// answer, and the agent's call records its own model_calls row under
// purpose critic with the lead's id.
func (app *ConversationApp) Critique(ctx context.Context, req CritiqueRequest) (string, error) {
	deps := app.depsSnapshot()
	b := req.Side.Binding()
	if b.Kind() != enum.RuntimeAgent {
		return deps.Critique(ctx, appjob.CritiqueInput{
			ConversationID: req.LeadConversationID,
			Side:           req.Side,
			Checkpoint:     req.Checkpoint,
			Message:        req.Message,
		})
	}
	conv, err := deps.Convs.Load(ctx, req.LeadConversationID)
	if err != nil {
		return "", err
	}
	if conv.Environment() != enum.EnvironmentLocal {
		// Agents run only on this computer: a thread on an SSH machine has
		// no agent to review for it, and refuses before any session opens.
		return "", apperror.New(409, "the critic is an agent, and agents run on this computer only", nil)
	}
	driver, err := deps.Environment(ctx, conv.Environment(), conv.EnvironmentTargetID())
	if err != nil {
		return "", err
	}
	dir := appjob.TurnWorkspace(conv, driver)
	if deps.Agents == nil || deps.AgentRuntime == nil {
		return "", apperror.New(503, "agent runtime unavailable", nil)
	}
	start := time.Now()
	ctx = dservice.WithConversationID(ctx, req.LeadConversationID)
	res, err := appagent.OneShot(ctx, deps.Agents, deps.AgentRuntime, appagent.OneShotRequest{
		AgentID: b.AgentID(), Model: b.AgentModel(), Options: req.Side.Options(), ReadOnly: true,
		Workspace: dir, Instructions: prompt.SystemPrompt("fusion-critic"),
		User: appjob.CritiqueUserMessage(req.Checkpoint, dir, req.Message),
	})
	if err == nil && res.Finish == enum.FinishReasonLength {
		// An answer cut at the output limit is a failure, not a review: it
		// keeps the provider path's 502.
		err = apperror.New(502, "the model's answer was cut at its output limit", nil)
	}
	app.recordUtilityCall(ctx, req.LeadConversationID, b.AgentID(), res.Model, b.AgentModel(), enum.CallPurposeCritic, start, res.Usage, res.CostUSD, err)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}
