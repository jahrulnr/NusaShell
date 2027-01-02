package appconversation

import (
	"context"
	"slices"

	appjob "github.com/jahrulnr/nusashell/application/job"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ContextFooterStats is the estimated live input size and the model's input
// allowance for the context footer (~estimate/total), aligned with compaction.
// A room bound to an agent has no estimate: the agent keeps its own context
// and reports it, so Agent holds that report and Total is its window.
type ContextFooterStats struct {
	Estimate int
	Total    int
	Agent    valueobject.AgentContext
}

// ContextFooterStats loads the conversation's estimated input tokens and
// resolves the input allowance from the bound provider/model. A new room
// (empty or not-yet-persisted convID) still answers the capacity half
// when providerID/modelID name a known model — the footer shows "~/192K"
// before the first send. A room bound to an agent, with no other provider
// picked for its next turn, answers with the agent's own report instead.
func (app *ConversationApp) ContextFooterStats(ctx context.Context, convID, providerID, modelID string) (ContextFooterStats, error) {
	deps := app.depsSnapshot()
	var stats ContextFooterStats
	if convID != "" {
		conv, err := deps.Convs.Load(ctx, convID)
		if err != nil {
			if apperror.As(err).StatusCode() != apperror.StatusNotFound {
				return stats, err
			}
		} else if combo := valueobject.ComboOf(providerID, modelID); combo != "" && combo == conv.ComboID() && (conv.ProviderID() != "" || !conv.Runtime().HarnessOwnsContext()) {
			// The room's own combo: what it last ran on is what it holds.
			return app.ContextFooterStats(ctx, convID, "", "")
		} else if !conv.Runtime().HarnessOwnsContext() && providerID == "" {
			stats.Agent = conv.AgentContext()
			stats.Total = stats.Agent.Size()
			return stats, nil
		} else {
			driver, err := deps.Environment(ctx, conv.Environment(), conv.EnvironmentTargetID())
			if err != nil {
				return stats, err
			}
			// Mirror send/runTurn: the system prompt is the committed
			// head's wire form — code and standing sections applied every
			// request, never restored from the conversation record. The
			// canonical view is the room's upper bound, which is what an
			// estimate wants.
			if conv.SystemPrompt() == "" {
				headModel := modelID
				if headModel == "" {
					headModel = conv.ModelID()
				}
				sp, err := deps.HeadPrompt(dservice.WithModelID(ctx, headModel), conv, driver)
				if err != nil {
					return stats, err
				}
				conv.SetSystemPrompt(sp)
			}
			// The turn's catalog carries the compaction contract's schema
			// too — the estimate must count what the request sends, with
			// the same same-name replacement roomToolSchemas applies.
			tools := appjob.RoomTools(conv, driver, deps.FusionHasCritic(ctx, conv))
			if deps.SummaryTool != nil {
				name := deps.SummaryTool.Schema().Name()
				tools = slices.DeleteFunc(tools, func(s valueobject.ToolSchema) bool { return s.Name() == name })
				tools = append(tools, deps.SummaryTool.Schema())
			}
			conv.SetTools(tools)
			stats.Estimate = conv.EstimatedTokens()
			if providerID == "" {
				providerID = conv.ProviderID()
			}
			if modelID == "" {
				modelID = conv.ModelID()
			}
		}
	}
	if combo := valueobject.ComboOf(providerID, modelID); combo != "" {
		providerID, modelID = comboFooterModel(ctx, deps, combo)
	}
	if providerID == "" || modelID == "" {
		return stats, nil
	}
	prov, err := deps.Providers.Load(ctx, providerID)
	if err != nil {
		return stats, nil
	}
	model, ok := prov.Model(modelID)
	if !ok {
		return stats, nil
	}
	stats.Total = model.CompactionInputAllowance()
	return stats, nil
}

// comboFooterModel is the model a room is measured against before a combo
// has served it: the first member that can run.
func comboFooterModel(ctx context.Context, deps appjob.Deps, comboID string) (providerID, modelID string) {
	if deps.Combos == nil {
		return "", ""
	}
	_, members, err := deps.Combos.Usable(ctx, comboID, dservice.ComboPlace{Agents: true})
	if err != nil {
		return "", ""
	}
	return members[0].Binding().ProviderID(), members[0].Binding().ModelID()
}
