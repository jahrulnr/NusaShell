package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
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
func (d Deps) roomFusion(ctx context.Context, conv *aggregate.Conversation) (*aggregate.Fusion, bool, error) {
	if d.Fusions == nil {
		return nil, false, nil
	}
	fusionID, sidekick := conv.FusionID(), false
	if lead := conv.SidekickOf(); lead != "" {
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
	f, sidekick, err := d.roomFusion(ctx, conv)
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
