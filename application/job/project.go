package job

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// applyProject points a room that belongs to a project at the project's
// folders: the primary folder becomes the room's workspace, and the extra
// folders come back for runtimes that can work in several. A project that
// no longer exists releases the room instead of failing its turn.
func (d Deps) applyProject(ctx context.Context, conv *aggregate.Conversation) (extra []string, err error) {
	if conv.ProjectID() == "" || d.Projects == nil {
		return nil, nil
	}
	primary, extra, missing, err := projectFolders(ctx, d.Projects, conv.ProjectID())
	if err == nil && !missing && conv.Environment() != enum.EnvironmentLocal {
		return nil, nil // a container has a folder of its own
	}
	if missing {
		_ = conv.SetProject("")
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if conv.Marks().Confined() {
		// A sandboxed room's file tools and exec must see the same folder
		// list the sandbox grants (ADR-0019 §8): the project's folders
		// resolved to real paths, outermost only — the same answer the
		// confinement's folder rule gives the turn. The workspace becomes
		// the outermost folder covering the primary, and the rest ride
		// as extras.
		primary, extra = sandboxedProjectFolders(primary, extra)
	}
	conv.SetWorkspace(primary)
	return extra, nil
}

// sandboxedProjectFolders answers the workspace and extra folders a
// sandboxed room binds: the project's folders resolved and reduced to
// the outermost set, with the workspace being the folder that covers
// the primary. The primary's own spelling may be a dropped nested
// folder or a link, so the covering folder — never the spelling — is
// what the room works in.
func sandboxedProjectFolders(primary string, extra []string) (string, []string) {
	kept := system.OutermostFolders(append([]string{primary}, extra...))
	real := system.RealPath(primary)
	workspace := ""
	var rest []string
	for _, folder := range kept {
		if workspace == "" && system.PathWithin(folder, real) {
			workspace = folder
			continue
		}
		rest = append(rest, folder)
	}
	if workspace == "" {
		// The primary's real path sits outside every kept folder — its
		// spelling named a nested link that resolves elsewhere. The room
		// still works, in the project's first granted folder, rather
		// than binding a path the rules do not cover.
		workspace = kept[0]
		rest = kept[1:]
	}
	return workspace, rest
}

// ProjectInstructions answers the owner's instructions for the room's
// project as this turn may see them: none outside a project or for a project
// that no longer exists, and none for a contact-scoped turn whose grant does
// not carry owner memory — the same gate the owner profile passes. Project
// instructions are owner context; they never widen access.
func (d Deps) ProjectInstructions(ctx context.Context, conv *aggregate.Conversation) (string, error) {
	if conv.ProjectID() == "" || d.Projects == nil {
		return "", nil
	}
	if access, scoped := dservice.ContactAccessFrom(ctx); scoped && !access.AllowsOwnerMemory() {
		return "", nil
	}
	p, err := d.Projects.Get(ctx, conv.ProjectID())
	if apperror.As(err).StatusCode() == apperror.StatusNotFound {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return p.Instructions(), nil
}

// projectFolders is the one project read both the mutating turn path and the
// read-only workspace query use.
func projectFolders(ctx context.Context, projects drepo.Project, id string) (primary string, extra []string, missing bool, err error) {
	p, err := projects.Get(ctx, id)
	if apperror.As(err).StatusCode() == apperror.StatusNotFound {
		return "", nil, true, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	return p.Primary(), p.Extra(), false, nil
}

// ResolveTurnWorkspace answers the primary working directory a turn in this
// room would use, without mutating the room. A project room in a container
// works in the container's folder, not in the project's.
func ResolveTurnWorkspace(ctx context.Context, conv *aggregate.Conversation, driver EnvironmentDriver, projects drepo.Project) (string, error) {
	if conv.ProjectID() == "" || projects == nil || conv.Environment() != enum.EnvironmentLocal {
		return TurnWorkspace(conv, driver), nil
	}
	primary, _, missing, err := projectFolders(ctx, projects, conv.ProjectID())
	if missing {
		// applyProject would release the room; the stored binding it already
		// had remains the working directory for this read.
		return TurnWorkspace(conv, driver), nil
	}
	if err != nil {
		return "", err
	}
	if primary != "" {
		return primary, nil
	}
	return driver.FallbackRoot(), nil
}
