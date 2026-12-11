package reposkill

import (
	"context"
	"database/sql"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Decisions is the one write that decides a skill proposal: the decision and
// the ownership row it leaves behind commit in one database transaction, or
// neither does. The preconditions are re-verified inside the transaction —
// the application checked them against its own read, and anything may have
// moved since; a promise only the transaction can keep is kept here.
type Decisions struct{ db *sql.DB }

func NewDecisions(db *sql.DB) *Decisions { return &Decisions{db: db} }

var _ drepo.SkillDecisions = (*Decisions)(nil)

// BeginApply is the write-ahead half of an apply: the pre-image and the
// applying status land before the first filesystem write, so a crash in the
// write leaves a row recovery can settle. The swap is on the pending status
// and the digest the caller read — a proposal decided or edited meanwhile
// refuses.
func (r *Decisions) BeginApply(ctx context.Context, p *aggregate.SkillProposal) error {
	if p.Status() != enum.SkillProposalPending {
		return apperror.New(400, "only a pending proposal begins applying", nil)
	}
	if p.Op() == enum.SkillProposalPatch && p.PreviousFile() == "" {
		return apperror.New(400, "a patch records the file it replaces before it applies", nil)
	}
	res, err := r.db.ExecContext(ctx, `UPDATE skill_proposals
		SET status = ?, previous_file = ?, previous_files = ?
		WHERE id = ? AND status = 'pending' AND current_digest = ?`,
		string(enum.SkillProposalApplying), p.PreviousFile(), skillFilesMapJSON(p.PreviousFiles()), p.ID(), p.CurrentDigest())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return apperror.New(409, "the proposal changed since it was read", nil)
	}
	return nil
}

// ReleaseApply returns an applying row to pending with its pre-image cleared:
// recovery rolled the interrupted write back, so the change is open again and
// a later attempt re-reads what it replaces. The swap is on the applying
// status — anything else means the row was already settled.
func (r *Decisions) ReleaseApply(ctx context.Context, p *aggregate.SkillProposal) error {
	if p.Status() != enum.SkillProposalApplying {
		return apperror.New(400, "only an applying proposal is released", nil)
	}
	res, err := r.db.ExecContext(ctx, `UPDATE skill_proposals
		SET status = ?, previous_file = '', previous_files = ''
		WHERE id = ? AND status = 'applying' AND current_digest = ?`,
		string(enum.SkillProposalPending), p.ID(), p.CurrentDigest())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return apperror.New(409, "the proposal changed since it was read", nil)
	}
	return nil
}

func (r *Decisions) Commit(ctx context.Context, p *aggregate.SkillProposal, row *aggregate.SkillOwnership) error {
	// Input validation before anything writes: the decision must be one, and
	// the row must be exactly the one the decision leaves behind.
	switch p.Status() {
	case enum.SkillProposalAccepted:
		if row == nil {
			return apperror.New(400, "an accepted proposal commits with its ownership row", nil)
		}
	case enum.SkillProposalDismissed:
		if row != nil {
			return apperror.New(400, "only an accepted proposal commits an ownership row", nil)
		}
	default:
		return apperror.New(400, "a pending proposal has no decision to commit", nil)
	}
	if row != nil {
		name := p.Name()
		if p.Op() == enum.SkillProposalPatch {
			name = p.TargetName()
		}
		switch {
		case row.Root() != enum.SkillRootNusashell:
			return apperror.New(400, "a learned skill's row lives in the nusashell root, not "+string(row.Root()), nil)
		case row.Name() != name:
			return apperror.New(400, "the ownership row is not for the skill this proposal names", nil)
		case row.Level() != p.AcceptedLevel():
			return apperror.New(400, "the ownership row's level is not the level the owner accepted", nil)
		}
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// A missing proposal and a decided one both write nothing, but they are
	// not the same answer; the transaction reads the status first.
	var status, currentDigest string
	err = tx.QueryRowContext(ctx, `SELECT status, current_digest FROM skill_proposals WHERE id = ?`, p.ID()).Scan(&status, &currentDigest)
	if err == sql.ErrNoRows {
		return apperror.New(404, "no such skill proposal", err)
	}
	if err != nil {
		return err
	}
	// The status the decision must find is the write-ahead protocol's: an
	// accept commits only a row still marked applying — the pre-image was
	// recorded before the write — and a dismissal only a pending one.
	prior := string(enum.SkillProposalPending)
	if p.Status() == enum.SkillProposalAccepted {
		prior = string(enum.SkillProposalApplying)
	}
	switch {
	case status == prior:
	case p.Status() == enum.SkillProposalAccepted && status == string(enum.SkillProposalPending):
		return apperror.New(409, "the change was never marked applying, so its write has no recorded pre-image", nil)
	case status == string(enum.SkillProposalApplying):
		return apperror.New(409, "the change is being applied; its decision is not recordable yet", nil)
	default:
		return apperror.New(409, "this skill proposal was already decided", nil)
	}
	if currentDigest != p.CurrentDigest() {
		return apperror.New(409, "the proposal changed since it was read", nil)
	}
	res, err := tx.ExecContext(ctx, `UPDATE skill_proposals
		SET status = ?, accepted_path = ?, accepted_level = ?, dismiss_reason = ?, accepted_digest = ?, decided_at = ?, decided_open = ?, previous_file = ?, previous_files = ?
		WHERE id = ? AND status = ? AND current_digest = ?`,
		string(p.Status()), p.AcceptedPath(), string(p.AcceptedLevel()), p.DismissReason(), p.AcceptedDigest(), ms(p.DecidedAt()), boolInt(p.DecidedOpen()), p.PreviousFile(), skillFilesMapJSON(p.PreviousFiles()), p.ID(), prior, p.CurrentDigest())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return apperror.New(409, "the proposal changed since it was read", nil)
	}

	if row != nil {
		if err := commitRow(ctx, tx, p, row); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// commitRow persists the accept's ownership row with its precondition inside
// the transaction: a create's name must still be free, a patch's row must
// still carry the digest and level the decision was read against.
func commitRow(ctx context.Context, tx *sql.Tx, p *aggregate.SkillProposal, row *aggregate.SkillOwnership) error {
	if p.Op() == enum.SkillProposalCreate {
		_, err := tx.ExecContext(ctx, `INSERT INTO skill_ownership (root, name, level, digest) VALUES (?, ?, ?, ?)`,
			string(row.Root()), row.Name(), string(row.Level()), row.Digest())
		if isUniqueViolation(err) {
			return apperror.New(409, "the skill's name was taken while the decision was written", err)
		}
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE skill_ownership SET level = ?, digest = ?
		WHERE root = ? AND name = ? AND digest = ? AND level = ?`,
		string(row.Level()), row.Digest(), string(row.Root()), row.Name(), p.TargetDigest(), string(p.TargetLevel()))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return apperror.New(409, "the ownership row moved while the decision was written", nil)
	}
	return nil
}

// CommitRevert writes the owner's revert and the ownership row it leaves in
// one transaction. The proposal must still be applied: a second revert, or one
// racing another, updates no row and is a conflict. A create's row is removed;
// a patch's row is set to the restored file's digest, guarded by the digest
// the change applied, so a row that moved since is a conflict too.
func (r *Decisions) CommitRevert(ctx context.Context, p *aggregate.SkillProposal, row *aggregate.SkillOwnership) error {
	if p.Status() != enum.SkillProposalReverted {
		return apperror.New(400, "only a reverted change commits a revert", nil)
	}
	name := p.Name()
	if p.Op() == enum.SkillProposalPatch {
		name = p.TargetName()
		if row == nil {
			return apperror.New(400, "a reverted patch commits the restored skill's ownership row", nil)
		}
	} else if row != nil {
		return apperror.New(400, "a reverted create removes its ownership row", nil)
	}
	if row != nil && (row.Root() != enum.SkillRootNusashell || row.Name() != name) {
		return apperror.New(400, "the ownership row is not for the skill this change names", nil)
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE skill_proposals SET status = ?, dismiss_reason = ?, reverted_at = ?
		WHERE id = ? AND status = 'accepted'`,
		string(p.Status()), p.DismissReason(), ms(p.RevertedAt()), p.ID())
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return apperror.New(409, "this change is no longer applied", nil)
	}
	if row == nil {
		res, err = tx.ExecContext(ctx, `DELETE FROM skill_ownership WHERE root = ? AND name = ? AND digest = ?`,
			string(enum.SkillRootNusashell), name, p.AcceptedDigest())
	} else {
		res, err = tx.ExecContext(ctx, `UPDATE skill_ownership SET level = ?, digest = ?
			WHERE root = ? AND name = ? AND digest = ?`,
			string(row.Level()), row.Digest(), string(row.Root()), row.Name(), p.AcceptedDigest())
	}
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return apperror.New(409, "the skill's ownership row moved since this change was applied", nil)
	}
	return tx.Commit()
}
