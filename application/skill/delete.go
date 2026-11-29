package skill

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// DeleteInput is one learned-skill delete. Digest is the digest of the file
// the caller read; the file, the ownership row, and the pending proposals all
// move under that one precondition. Now is the retirement timestamp.
type DeleteInput struct {
	Name      string
	Workspace string
	Digest    string
	Now       time.Time
}

// DeleteDeps is the read-plus-decision graph a learned-skill delete needs.
type DeleteDeps struct {
	Catalog   repository.Skills
	Ownership repository.SkillOwnership
	Deletions repository.SkillDeletions
	Log       repository.Logger
}

// DeleteLearned deletes a learned skill after the contract's vocabulary:
// unknown or owner-authored first; a missing ownership row is the terminal
// 404 before either digest precondition can answer a retryable 409. The
// catalog row is the effective row the page showed: a same-named workspace or
// global file can shadow the learned file, and in that case the source check
// refuses the owner's file rather than deleting bytes the page did not show.
// Pending proposals are retired with the shared superseded vocabulary, and
// the store adapter makes the row, retirements, and file removal one
// decision.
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
	row, err := deps.Ownership.Get(ctx, enum.SkillRootNusashell, in.Name)
	if err != nil {
		var appErr apperror.IAppError
		if errors.As(err, &appErr) && appErr.StatusCode() == 404 {
			return apperror.New(404, "this skill has no learned ownership row — the delete cannot proceed", nil)
		}
		return err
	}
	// The request digest witnesses only the file the owner read. The ownership
	// row's digest is historical write authority: an owner edit moves the file
	// without moving the row, and must not make the learned skill undeletable.
	// The row is still the transaction's compare-and-swap precondition.
	if entry.Digest != in.Digest {
		return apperror.New(409, "the skill moved since you read it — reload it and retry the delete", nil)
	}
	if in.Now.IsZero() {
		in.Now = time.Now().UTC()
	}
	retirement, err := aggregate.NewSkillProposalRetirement("the skill was deleted", in.Now)
	if err != nil {
		return fmt.Errorf("prepare proposal retirement: %w", err)
	}
	if err := deps.Deletions.DeleteLearned(ctx, row, retirement, in.Digest); err != nil {
		return err
	}
	if deps.Log != nil {
		_ = deps.Log.Append(ctx, "skill-deleted", map[string]string{"name": in.Name})
	}
	return nil
}

// SkillDecision is one row of the decision audit list. Reason is the owner's
// dismissal text (including a superseded retirement) and is empty for an
// accept; Target and Level are empty when the row does not carry them.
type SkillDecision struct {
	ID             string
	Decision       string
	Op             string
	Name           string
	Target         string
	Level          string
	Reason         string
	Edited         bool
	OriginalDigest string
	AcceptedDigest string
	DecidedAt      time.Time
	CreatedAt      time.Time
}

// ListDecisions reads the newest decided proposals. The limit is part of the
// use case so every surface shares the 1..200 vocabulary; a read writes
// nothing.
func ListDecisions(ctx context.Context, proposals repository.SkillProposals, limit int) ([]SkillDecision, error) {
	if limit < 1 || limit > 200 {
		return nil, apperror.New(400, "limit must be an integer from 1 to 200", nil)
	}
	decided, err := proposals.Decided(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]SkillDecision, 0, len(decided))
	for _, p := range decided {
		row := SkillDecision{
			ID:        p.ID(),
			Decision:  string(p.Status()),
			Op:        string(p.Op()),
			Name:      p.Name(),
			Target:    p.TargetName(),
			Reason:    p.DismissReason(),
			DecidedAt: p.DecidedAt(),
			CreatedAt: p.CreatedAt(),
		}
		if p.Status() == enum.SkillProposalAccepted {
			row.Level = string(p.AcceptedLevel())
			row.Reason = ""
			if p.AcceptedDigest() != "" && p.OriginalDigest() != "" && p.AcceptedDigest() != p.OriginalDigest() {
				row.Edited = true
				row.OriginalDigest = p.OriginalDigest()
				row.AcceptedDigest = p.AcceptedDigest()
			}
		}
		out = append(out, row)
	}
	return out, nil
}
