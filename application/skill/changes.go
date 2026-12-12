package skill

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The two states an applied change can be in, as the owner reads them.
const (
	ChangeApplied  = "applied"
	ChangeReverted = "reverted"
)

// SkillChange is one change the loop applied to the library. Skill is the
// skill it wrote — a create's own name, a patch's target. RevertBlock is why
// the owner cannot revert it now, empty when Revertable; RevertReason is the
// owner's reason once reverted, and may be empty.
type SkillChange struct {
	ID           string
	Op           string
	Kind         string
	Skill        string
	Description  string
	Tool         string
	Reason       string
	EvidenceKind string
	Evidence     string
	EvidenceAt   time.Time
	Status       string
	RevertReason string
	AppliedAt    time.Time
	RevertedAt   time.Time
	Revertable   bool
	RevertBlock  string
}

// ChangeRead is one change with the files it moved between: File is the whole
// SKILL.md the change wrote, PreviousFile the one a patch replaced (empty for
// a create, and for a patch applied before earlier versions were kept).
// Unreadable is set, with its cause, when the written file cannot be rendered.
type ChangeRead struct {
	SkillChange
	File            string
	PreviousFile    string
	Unreadable      bool
	UnreadableCause string
}

// ListChanges reads the newest applied changes, standing or reverted, and
// whether each can be reverted against the workspace's catalog now. The limit
// is part of the use case so every surface shares the 1..200 vocabulary; a
// read writes nothing.
func ListChanges(ctx context.Context, deps ListDeps, workspace string, limit int) ([]SkillChange, error) {
	if limit < 1 || limit > 200 {
		return nil, apperror.New(400, "limit must be an integer from 1 to 200", nil)
	}
	changes, err := deps.Proposals.Changes(ctx, limit)
	if err != nil {
		return nil, apperror.New(500, "the skill change log cannot be read: "+err.Error(), err)
	}
	st, err := learnedNow(ctx, deps.Catalog, deps.Folders, deps.Ownership, deps.Writer, workspace, nil)
	if err != nil {
		return nil, err
	}
	out := make([]SkillChange, 0, len(changes))
	for _, p := range changes {
		out = append(out, skillChangeOf(st, p))
	}
	return out, nil
}

// ReadChange returns one applied change and the files it moved between. An
// id that is not an applied change — unknown, or retired without being
// applied — is not found.
func ReadChange(ctx context.Context, deps ListDeps, id, workspace string) (ChangeRead, error) {
	p, err := deps.Proposals.Get(ctx, id)
	if err != nil {
		return ChangeRead{}, err
	}
	if p.Status() != enum.SkillProposalAccepted && p.Status() != enum.SkillProposalReverted {
		return ChangeRead{}, apperror.New(404, "no such skill change", nil)
	}
	st, err := learnedNow(ctx, deps.Catalog, deps.Folders, deps.Ownership, deps.Writer, workspace, nil)
	if err != nil {
		return ChangeRead{}, err
	}
	out := ChangeRead{SkillChange: skillChangeOf(st, p), PreviousFile: p.PreviousFile()}
	// A delete wrote no SKILL.md — its record is the removal, so there is
	// no file to render.
	if p.Op() == enum.SkillProposalDelete {
		return out, nil
	}
	file, _, cause, unreadable := proposalExactFile(deps.Writer, p)
	if unreadable {
		out.Unreadable, out.UnreadableCause = true, cause
		return out, nil
	}
	out.File = file
	return out, nil
}

func skillChangeOf(st learnedState, p *aggregate.SkillProposal) SkillChange {
	c := SkillChange{
		ID:           p.ID(),
		Op:           string(p.Op()),
		Kind:         string(p.Kind()),
		Skill:        changedSkill(p),
		Description:  p.Description(),
		Tool:         p.Tool(),
		Reason:       p.Reason(),
		EvidenceKind: string(p.EvidenceKind()),
		Evidence:     p.Evidence(),
		EvidenceAt:   p.EvidenceAt(),
		Status:       ChangeApplied,
		AppliedAt:    p.DecidedAt(),
	}
	if p.Status() == enum.SkillProposalReverted {
		c.Status, c.RevertReason, c.RevertedAt = ChangeReverted, p.DismissReason(), p.RevertedAt()
	}
	c.RevertBlock = revertBlock(st, p)
	c.Revertable = c.RevertBlock == ""
	return c
}
