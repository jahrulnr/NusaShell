package appcontrol

import (
	"context"

	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ADR-0021 point 5: the content of a project with "local models only" on
// stays with readers under the same rule — otherwise a cloud thread could
// read a local thread and send it out in its own turn. These are the two
// refusals the conversation tools answer with; the gate's own texts cover
// the model calls themselves.
const (
	localReadText  = "This thread belongs to a project that uses local models only. Only threads under the same rule can read it."
	localWriteText = "This project uses local models only, so its content can only go to threads under the same rule."
	localReadCode  = "local_models_only"
)

// localRule answers the point-5 questions for one call: whether the calling
// room sits inside a switched-on project, and whether a room's or project's
// content is under the rule. Project flags are read once per call and
// cached, so a listing of two hundred rooms does not re-read one project.
// An unreadable project or caller fails closed — the call is refused.
type localRule struct {
	app    *App
	self   string
	flags  map[string]bool
	caller *bool
}

func (a *App) ruleFor(self string) *localRule {
	return &localRule{app: a, self: self, flags: map[string]bool{}}
}

// on reports whether the project has the switch on. An empty id — a room
// in no project — is never on.
func (r *localRule) on(ctx context.Context, projectID string) (bool, error) {
	if projectID == "" {
		return false, nil
	}
	if on, ok := r.flags[projectID]; ok {
		return on, nil
	}
	p, err := r.app.projects.Get(ctx, projectID)
	if err != nil {
		return false, err
	}
	on := p.LocalModelsOnly()
	r.flags[projectID] = on
	return on, nil
}

// inside reports whether the calling room sits in a switched-on project.
// An empty self — a spawn the board or another system caller opened — is
// outside the rule.
func (r *localRule) inside(ctx context.Context) (bool, error) {
	if r.caller != nil {
		return *r.caller, nil
	}
	inside := false
	if r.self != "" {
		info, err := r.app.rooms.Info(ctx, r.self)
		if err != nil {
			return false, err
		}
		on, err := r.on(ctx, info.ProjectID)
		if err != nil {
			return false, err
		}
		inside = on
	}
	r.caller = &inside
	return inside, nil
}

// mayRead guards a call that returns a room's or a project's content:
// refused only when the content is under the rule and the caller is not.
func (r *localRule) mayRead(ctx context.Context, projectID string) error {
	on, err := r.on(ctx, projectID)
	if err != nil {
		return err
	}
	if !on {
		return nil
	}
	inside, err := r.inside(ctx)
	if err != nil {
		return err
	}
	if inside {
		return nil
	}
	return apperror.NewCoded(403, localReadCode, localReadText, nil)
}

// mayWrite guards handing the caller's content to a room or a project:
// refused only when the caller is under the rule and the target is not.
func (r *localRule) mayWrite(ctx context.Context, projectID string) error {
	inside, err := r.inside(ctx)
	if err != nil {
		return err
	}
	if !inside {
		return nil
	}
	on, err := r.on(ctx, projectID)
	if err != nil {
		return err
	}
	if on {
		return nil
	}
	return apperror.NewCoded(403, localReadCode, localWriteText, nil)
}

// visible reports whether the caller's listing may name a room of this
// project. An outside caller never sees rooms of switched-on projects; an
// inside caller sees every room. An unreadable caller or project answers
// false — the room is left out rather than listed on a guess, which is the
// safe direction for a listing (mayWrite keeps the strict read).
func (r *localRule) visible(ctx context.Context, projectID string) bool {
	inside, err := r.inside(ctx)
	if err != nil {
		inside = false
	}
	if inside {
		return true
	}
	on, err := r.on(ctx, projectID)
	if err != nil {
		r.app.log.Warn("local-models rule: project unreadable, room left out", "project", projectID, "err", err)
		return false
	}
	return !on
}
