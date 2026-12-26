package job

import (
	"context"
	"errors"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// requiredFusionKey carries the fusion an automation-origin send must run
// on its room's context: the send sets it before resolving the room's
// fusion, so a fusion deleted mid-turn fails the turn's fusion reads
// instead of silently devolving the room to its lead alone.
type requiredFusionKey struct{}

// roomFusion is the fusion a room's part in a fusion comes from: the one the
// room leads, or the one its lead room leads when the room is a sidekick. The
// boolean says the room is the sidekick. A fusion that no longer exists is nil;
// a room that still names it is the caller's to clear.
func (d Deps) roomFusion(ctx context.Context, fusionID, sidekickOf string) (*aggregate.Fusion, bool, error) {
	if d.Fusions == nil {
		return nil, false, nil
	}
	sidekick := false
	if lead := sidekickOf; lead != "" {
		if d.Convs == nil {
			return nil, true, nil
		}
		info, err := d.Convs.Info(ctx, lead)
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return nil, true, nil
		}
		if err != nil {
			return nil, true, err
		}
		fusionID, sidekick = info.FusionID, true
	}
	if fusionID == "" {
		return nil, sidekick, nil
	}
	f, err := d.Fusions.Get(ctx, fusionID)
	if apperror.As(err).StatusCode() == apperror.StatusNotFound {
		// A send that must run on this fusion (an automation's) fails
		// closed: the room's side must not silently drop to the lead.
		if want, ok := ctx.Value(requiredFusionKey{}).(string); ok && want == fusionID {
			return nil, sidekick, err
		}
		return nil, sidekick, nil
	}
	if err != nil {
		return nil, sidekick, err
	}
	return f, sidekick, nil
}

// RoomSide is the fusion side a room runs its turns with: a lead room runs its
// fusion's lead side, and a sidekick room runs the sidekick side of the fusion
// its lead room leads. A room that runs alone, or whose fusion was deleted, has
// none and runs on its own picks. Every runtime resolves a turn's side here, so
// the agent and the model runtime agree on how a fusion's rooms run.
func (d Deps) RoomSide(ctx context.Context, conv *aggregate.Conversation) (valueobject.FusionSide, bool, error) {
	f, sidekick, err := d.roomFusion(ctx, conv.FusionID(), conv.SidekickOf())
	if err != nil || f == nil {
		return valueobject.FusionSide{}, false, err
	}
	if sidekick {
		return f.Sidekick(), true, nil
	}
	return f.Lead(), true, nil
}

// applySelection applies a provider turn's settings to its model: the fusion
// side's effort when the room runs one, else the turn's own pick or the room's.
func (d Deps) applySelection(ctx context.Context, model *entity.Model, conv *aggregate.Conversation, opts SendOptions) error {
	side, hasSide, err := d.RoomSide(ctx, conv)
	if err != nil {
		return err
	}
	var sidePtr *valueobject.FusionSide
	if hasSide {
		sidePtr = &side
	}
	useSelection(model, conv, opts, sidePtr, d.Config.PromptCacheTTL)
	return nil
}

// bindSidekick puts a sidekick room on the runtime its fusion's sidekick side
// names now, at the start of a turn: the fusion owns the room's runtime, so an
// edit reaches the room here and nowhere else. The picks the caller carries —
// a stale tab still sends the model it last drew — are dropped with it. A room
// that is no sidekick, or whose fusion was deleted, keeps its own binding and
// the caller's picks. The side's runtime is not checked against a catalog: the
// executor answers a missing one, with the fallback every room gets.
func (d Deps) bindSidekick(ctx context.Context, conv *aggregate.Conversation, providerID, modelID *string, opts *SendOptions) error {
	if conv == nil || conv.SidekickOf() == "" {
		return nil
	}
	f, sidekick, err := d.roomFusion(ctx, conv.FusionID(), conv.SidekickOf())
	if err != nil || !sidekick || f == nil {
		return err
	}
	binding := f.Sidekick().Binding()
	switch binding.Kind() {
	case enum.RuntimeAgent:
		if err := conv.BindAgent(binding.AgentID()); err != nil {
			if errors.Is(err, aggregate.ErrAgentNeedsLocal) {
				return apperror.New(400, err.Error(), err)
			}
			return roomMoveError(err, "invalid agent")
		}
		conv.SetModelID(strings.TrimSpace(binding.AgentModel()))
	default:
		conv.UnbindAgent()
		conv.SetProviderID(binding.ProviderID())
		conv.SetModelID(binding.ModelID())
	}
	if providerID != nil {
		*providerID = ""
	}
	if modelID != nil {
		*modelID = ""
	}
	if opts != nil {
		opts.Agent = ""
		opts.Effort = ""
		opts.Upstream = ""
		opts.AgentOptions = nil
	}
	return nil
}

// ProjectSidekick puts on a sidekick room's projection the runtime its next
// turn will run, and names the fusion that decides it. Every reader that asks
// "what does this room run" before a turn starts goes through here, so none of
// them answers the binding the last turn left behind. It answers the side's
// session options; ok is false for a room that runs its own picks.
func (d Deps) ProjectSidekick(ctx context.Context, info *drepo.ConversationInfo) (options valueobject.ConfigSelections, ok bool, err error) {
	if info == nil || info.SidekickOf == "" {
		return nil, false, nil
	}
	f, sidekick, err := d.roomFusion(ctx, info.FusionID, info.SidekickOf)
	if err != nil || !sidekick || f == nil {
		return nil, false, err
	}
	side := f.Sidekick()
	binding := side.Binding()
	if binding.Kind() == enum.RuntimeAgent {
		info.AgentID = binding.AgentID()
		info.ProviderID = ""
		info.ModelID = binding.AgentModel()
	} else {
		info.AgentID = ""
		info.ProviderID = binding.ProviderID()
		info.ModelID = binding.ModelID()
	}
	info.Runtime = enum.RuntimeOfBinding(info.AgentID, info.Studio)
	info.SidekickFusionID = f.ID()
	return side.Options(), true, nil
}
