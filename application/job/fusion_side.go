package job

import (
	"context"
	"errors"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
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
// room leads, or the one its lead room leads when the room works for one. A
// fusion that no longer exists is nil; a room that still names it is the
// caller's to clear.
func (d Deps) roomFusion(ctx context.Context, fusionID string, marks valueobject.RoomMarks) (*aggregate.Fusion, error) {
	if d.Fusions == nil {
		return nil, nil
	}
	if marks.Role().WorksForLead() {
		if d.Convs == nil {
			return nil, nil
		}
		info, err := d.Convs.Info(ctx, marks.Parent())
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		fusionID = info.FusionID
	}
	if fusionID == "" {
		return nil, nil
	}
	f, err := d.Fusions.Get(ctx, fusionID)
	if apperror.As(err).StatusCode() == apperror.StatusNotFound {
		// A send that must run on this fusion (an automation's) fails
		// closed: the room's side must not silently drop to the lead.
		if want, ok := ctx.Value(requiredFusionKey{}).(string); ok && want == fusionID {
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return f, nil
}

// RoomSide is the fusion side a room runs its turns with: a lead room runs its
// fusion's lead side, and a side room runs its role's side of the fusion its
// lead room leads. A room that runs alone, whose fusion was deleted, or whose
// role the fusion does not have, has none and runs on its own picks. Every
// runtime resolves a turn's side here, so the agent and the model runtime
// agree on how a fusion's rooms run.
//
// A room on a model combo runs the serving member's settings, on a fusion
// side as anywhere else.
func (d Deps) RoomSide(ctx context.Context, conv *aggregate.Conversation) (valueobject.FusionSide, bool, error) {
	if ct := comboTurnFrom(ctx); ct != nil && ct.convID == conv.ID() {
		return ct.member.FusionSide, true, nil
	}
	if conv.ComboID() != "" && d.Combos != nil {
		combo, err := d.Combos.Get(ctx, conv.ComboID())
		if err != nil && !errors.Is(err, appcombo.ErrGone) {
			return valueobject.FusionSide{}, false, err
		}
		if err == nil {
			member, ok := combo.Member(boundRuntime(conv))
			return member, ok, nil
		}
	}
	f, err := d.roomFusion(ctx, conv.FusionID(), conv.Marks())
	if err != nil || f == nil {
		return valueobject.FusionSide{}, false, err
	}
	side, ok := f.Side(conv.Role())
	return side, ok, nil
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

// bindSide puts a side room on the runtime its fusion's side of the room's
// role names now, at the start of a turn: the fusion owns the room's
// runtime, so an edit reaches the room here and nowhere else. The picks the
// caller carries — a stale tab still sends the model it last drew — are
// dropped with it. A room that works for no lead, or whose fusion was
// deleted or lacks the room's role, keeps its own binding and the caller's
// picks. The side's runtime is not checked against a catalog: the executor
// answers a missing one, with the fallback every room gets.
func (d Deps) bindSide(ctx context.Context, conv *aggregate.Conversation, providerID, modelID *string, opts *SendOptions) error {
	if conv == nil || !conv.Role().WorksForLead() {
		return nil
	}
	f, err := d.roomFusion(ctx, conv.FusionID(), conv.Marks())
	if err != nil {
		return err
	}
	side, ok := valueobject.FusionSide{}, false
	if f != nil {
		side, ok = f.Side(conv.Role())
	}
	if !ok {
		return nil
	}
	binding := side.Binding()
	if err := conv.SetCombo(binding.Combo()); err != nil {
		return apperror.New(400, "invalid model combo", err)
	}
	if binding.Combo() == "" {
		if err := bindMember(conv, binding); err != nil {
			return err
		}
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

// ProjectSide puts on a side room's projection the runtime its next turn
// will run, and names the fusion that decides it. Every reader that asks
// "what does this room run" before a turn starts goes through here, so none
// of them answers the binding the last turn left behind. It answers the
// side's session options; ok is false for a room that runs its own picks.
func (d Deps) ProjectSide(ctx context.Context, info *drepo.ConversationInfo) (options valueobject.ConfigSelections, ok bool, err error) {
	if info == nil || !info.Role().WorksForLead() {
		return nil, false, nil
	}
	f, err := d.roomFusion(ctx, info.FusionID, info.Marks)
	if err != nil {
		return nil, false, err
	}
	side, ok := valueobject.FusionSide{}, false
	if f != nil {
		side, ok = f.Side(info.Role())
	}
	if !ok {
		return nil, false, nil
	}
	binding := side.Binding()
	info.ComboID = binding.Combo()
	if info.ComboID != "" {
		// The room's own binding is the member that served last; which one
		// serves next is decided when the turn starts.
		info.SideFusionID = f.ID()
		return nil, true, nil
	}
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
	info.SideFusionID = f.ID()
	return side.Options(), true, nil
}
