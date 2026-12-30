package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// prepareSides reserves the side rooms an ACP fusion lead will activate
// with their first handoffs: always the sidekick, and the critic only when
// the fusion has one. A reserved room carries no binding and runs no turn
// here: its first Send re-checks the fusion side through bindSide, so this
// preparation only makes the room stores exist early enough for the lead's
// session to attach them. The ids come back sidekick first.
func (d Deps) prepareSides(ctx context.Context, conv *aggregate.Conversation) ([]string, error) {
	if conv.LedFusion() == "" || d.Fusions == nil || d.Convs == nil {
		return nil, nil
	}
	f, err := d.roomFusion(ctx, conv.FusionID(), conv.Marks())
	if err != nil || f == nil {
		return nil, err
	}
	var roles []enum.RoomRole
	roles = append(roles, enum.RoomSidekick)
	if _, ok := f.Critic(); ok {
		roles = append(roles, enum.RoomCritic)
	}
	ids := make([]string, 0, len(roles))
	for _, role := range roles {
		if side, ok, err := d.Convs.SideRoom(ctx, conv.ID(), role); err != nil {
			return nil, err
		} else if ok {
			ids = append(ids, side.ID)
			continue
		}
		side, err := aggregate.NewConversation("")
		if err != nil {
			return nil, err
		}
		if err := side.SetSideOf(role, conv.ID()); err != nil {
			return nil, err
		}
		if err := side.MarkSidePrepared(); err != nil {
			return nil, err
		}
		title := conv.Title()
		if title == "" {
			title = f.Name()
		}
		side.SetTitle(role.TitlePrefix() + title)
		// A side room's handle is its lead's, suffixed with the role:
		// the lead's own label when it has one, the role alone when it
		// does not.
		if err := side.SetLabelBase(valueobject.RoleLabelSuffix(conv.Label(), role.String())); err != nil {
			return nil, err
		}
		if conv.ProjectID() != "" {
			if err := side.SetProject(conv.ProjectID()); err != nil {
				return nil, err
			}
		}
		if conv.Environment() != enum.EnvironmentLocal || conv.EnvironmentTargetID() != "" {
			if err := side.SetEnvironment(conv.Environment(), conv.EnvironmentTargetID()); err != nil {
				return nil, err
			}
		}
		if conv.Workspace() != "" {
			side.SetWorkspace(conv.Workspace())
		}
		if err := d.Convs.Save(ctx, side); err != nil {
			return nil, err
		}
		ids = append(ids, side.ID())
	}
	return ids, nil
}
