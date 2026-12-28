package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// prepareFusionSidekick reserves the sidekick room an ACP fusion lead will
// activate with its first handoff. The room carries no binding and runs no
// turn here: its first Send re-checks the fusion side through bindSidekick,
// so this preparation only makes the room store exist early enough for the
// lead's session to attach it.
func (d Deps) prepareFusionSidekick(ctx context.Context, conv *aggregate.Conversation) ([]string, error) {
	if conv.FusionID() == "" || conv.SidekickOf() != "" || d.Fusions == nil || d.Convs == nil {
		return nil, nil
	}
	f, _, err := d.roomFusion(ctx, conv.FusionID(), conv.SidekickOf())
	if err != nil || f == nil {
		return nil, err
	}
	if side, ok, err := d.Convs.Sidekick(ctx, conv.ID()); err != nil || ok {
		if err != nil {
			return nil, err
		}
		return []string{side.ID}, nil
	}

	side, err := aggregate.NewConversation("")
	if err != nil {
		return nil, err
	}
	if err := side.SetSidekickOf(conv.ID()); err != nil {
		return nil, err
	}
	if err := side.MarkSidekickPrepared(); err != nil {
		return nil, err
	}
	title := conv.Title()
	if title == "" {
		title = f.Name()
	}
	side.SetTitle("Sidekick · " + title)
	// The sidekick's handle is its lead's, suffixed: the lead's own label
	// when it has one, "sidekick" alone when it does not.
	if err := side.SetLabelBase(valueobject.RoleLabelSuffix(conv.Label(), "sidekick")); err != nil {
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
	return []string{side.ID()}, nil
}
