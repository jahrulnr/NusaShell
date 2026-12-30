package skill

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DeleteInput is one learned-skill delete. Digest is the digest of the file
// the caller read; the learned root re-checks it right before the folder
// moves, so a file that changed since answers a conflict.
type DeleteInput struct {
	Name      string
	Workspace string
	Digest    string
}

// DeleteDeps is what a learned-skill delete needs: the catalog that names
// the effective row the page showed, the learned root that removes the
// folder, and the audit log.
type DeleteDeps struct {
	Catalog repository.Skills
	Learned repository.LearnedSkills
	Log     repository.Logger
}

// DeleteLearned deletes a learned skill after the contract's vocabulary:
// unknown name first; a skill of another root is refused — the catalog row
// is the effective row the page showed, so a same-named workspace or global
// file that shadows the learned one answers as that root's skill, never as
// a delete of bytes the page did not show. The learned root then removes
// the folder, re-checking the digest at the last moment.
func DeleteLearned(ctx context.Context, deps DeleteDeps, in DeleteInput) error {
	if in.Name == "" {
		return apperror.New(400, "a delete names its skill", nil)
	}
	if in.Digest == "" {
		return apperror.New(400, "digest is required", nil)
	}
	catalog, err := deps.Catalog.List(ctx, in.Workspace)
	if err != nil {
		return err
	}
	var entry *repository.Skill
	for i := range catalog.Skills {
		if catalog.Skills[i].Name == in.Name {
			entry = &catalog.Skills[i]
			break
		}
	}
	if entry == nil {
		return apperror.New(404, "the skill "+in.Name+" is no longer live — reload the page", nil)
	}
	if entry.Source != string(enum.SkillRootNusashell) {
		var what string
		if entry.Source == string(enum.SkillRootBuiltin) {
			what = "a builtin skill"
		} else {
			what = "the owner's " + entry.Source + " file"
		}
		return apperror.New(400, "only a learned skill can be deleted; "+in.Name+" is "+what, nil)
	}
	if entry.Digest != in.Digest {
		return apperror.New(409, "the skill moved since you read it — reload it and retry the delete", nil)
	}
	if err := deps.Learned.Delete(ctx, *entry, in.Digest); err != nil {
		return err
	}
	if deps.Log != nil {
		_ = deps.Log.Append(ctx, "skill-deleted", map[string]string{"name": in.Name})
	}
	return nil
}
