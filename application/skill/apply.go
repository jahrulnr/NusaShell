package skill

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// ApplyDeps are the ports one apply or revert needs. Budget is the catalog's
// byte budget, the same one validation enforces; the catalog may have grown
// since the draft was admitted, so it is checked again here.
type ApplyDeps struct {
	Proposals repository.SkillProposals
	Decisions repository.SkillDecisions
	Ownership repository.SkillOwnership
	Catalog   repository.Skills
	Writer    repository.SkillWriter
	Log       repository.Logger
	Budget    int
	// Folders lists the other workspace folders a create's name must be free
	// in. Nil means the workspace is the only one.
	Folders SkillFolders
}

// Apply writes one admitted change to the library at agent level: the skill
// file, then the change and the skill's ownership row in one transaction. A
// patch keeps the exact bytes it replaces, so the owner can revert it. A change
// that no longer matches the world — its target gone or changed, its name
// taken, the catalog full — is refused with a 409 naming the state it found,
// and nothing is written. The write happens before the commit and cannot be
// undone by it: when the commit fails the file stays, the failure is logged,
// and the 500 says the change was not recorded.
func Apply(ctx context.Context, deps ApplyDeps, p *aggregate.SkillProposal, workspace string, now time.Time) error {
	if p.Status() != enum.SkillProposalPending {
		return apperror.New(409, "this change was already applied or retired", nil)
	}
	if now.IsZero() {
		return apperror.New(400, "an apply carries when it was made", nil)
	}

	catalog, taken, err := catalogView(ctx, deps.Catalog, deps.Folders, workspace)
	if err != nil {
		return err
	}
	targetName := p.TargetName()
	rowName := p.Name()
	if p.Op() == enum.SkillProposalPatch {
		rowName = targetName
	}
	var row *aggregate.SkillOwnership
	row, err = deps.Ownership.Get(ctx, enum.SkillRootNusashell, rowName)
	if err != nil {
		if apperror.As(err).StatusCode() != 404 {
			return err
		}
		row = nil
	}
	// A patch is read against a live learned skill whose file and row still
	// describe what the patch was read against. A create's own leftover — the
	// nusashell file an apply whose commit failed left behind — stays open: the
	// write finds those exact bytes and the commit finishes.
	var rows []*aggregate.SkillOwnership
	if row != nil {
		rows = append(rows, row)
	}
	st, err := newLearnedState(catalog.Skills, rows, taken).withOwnDocs(deps.Writer, []*aggregate.SkillProposal{p})
	if err != nil {
		return err
	}
	if !st.open(p) {
		return apperror.New(409, st.supersedeCause(p), nil)
	}
	file, _, cause, unreadable := proposalExactFile(deps.Writer, p)
	if unreadable {
		return apperror.New(409, cause, nil)
	}

	// The catalog byte accounting is validation's, re-checked because the
	// catalog may have grown since: every live name and description, plus the
	// incoming skill's. A patch's target leaves with its old bytes, and so does
	// the loop's own leftover: the write replaces that file, so its bytes are
	// counted once, as the incoming skill's.
	total := len(p.Name()) + len(p.Description())
	for _, s := range catalog.Skills {
		if s.Source == string(enum.SkillRootNusashell) && s.Name == rowName && (p.Op() == enum.SkillProposalPatch || st.own[p.ID()]) {
			continue
		}
		total += len(s.Name) + len(s.Description)
	}
	switch {
	case deps.Budget <= 0:
		return apperror.New(409, "no catalog budget is set; the owner sets it", nil)
	case total > deps.Budget:
		over := total - deps.Budget
		return apperror.New(409, fmt.Sprintf("the catalog would be over its byte budget by %s bytes", withCommas(over)), nil)
	}

	expectDigest := ""
	if p.Op() == enum.SkillProposalPatch {
		expectDigest = p.TargetDigest()
		// The bytes a revert puts back are the ones the patch was read
		// against, proven by their digest; anything else is a moved target.
		_, previous, err := deps.Catalog.Read(ctx, workspace, targetName)
		if err != nil {
			return err
		}
		if deps.Writer.DigestFile(previous) != p.TargetDigest() {
			return apperror.New(409, "the target changed since the change was read", nil)
		}
		if err := p.SetPreviousFile(previous); err != nil {
			return apperror.New(409, err.Error(), nil)
		}
	}
	written, err := deps.Writer.WriteFile(ctx, enum.SkillRootNusashell, file, expectDigest)
	if err != nil {
		// The writer's own refusal names what moved: the name taken on disk
		// for a create, the file changed or gone since a patch was read.
		return err
	}

	if err := p.AcceptWithDigest(written.Path, enum.SkillLevelAgent, now, written.Digest); err != nil {
		return apperror.New(409, err.Error(), nil)
	}
	newRow, err := aggregate.ApplySkillOwnership(row, p, written.Digest)
	if err != nil {
		// The file is already written, so this is a partial write, not a
		// refusal. Nothing flips the row by itself; only an owner move does.
		decideLog(ctx, deps, "skill-apply-row-refused", p, err)
		return apperror.New(500, commitFailedText(p), err)
	}
	if err := deps.Decisions.Commit(context.WithoutCancel(ctx), p, newRow); err != nil {
		decideLog(ctx, deps, "skill-apply-commit-failed", p, err)
		return apperror.New(500, commitFailedText(p), err)
	}
	return nil
}

// RevertInput is the owner's revert of one applied change. Reason is the
// owner's why, optional; it is what the loop reads back as a refusal.
// Workspace selects the catalog the revert is read against.
type RevertInput struct {
	ID        string
	Reason    string
	Workspace string
	Now       time.Time
}

// Revert undoes one applied change and records it as the owner's refusal, so
// the loop does not apply the same change again inside the cooldown. A create
// is moved to the archive and its ownership row removed; a patch has the bytes
// it replaced written back, and its row follows them. The skill must still be
// exactly as the change left it — a later change or an owner edit makes the
// revert a 409 that names why, and nothing is written. When the file moved but
// the revert could not be recorded, the 500 says so and the failure is logged.
func Revert(ctx context.Context, deps ApplyDeps, in RevertInput) error {
	if in.Now.IsZero() {
		return apperror.New(400, "a revert carries when it was made", nil)
	}
	p, err := deps.Proposals.Get(ctx, in.ID)
	if err != nil {
		return err
	}
	if p.Status() != enum.SkillProposalAccepted && p.Status() != enum.SkillProposalReverted {
		return apperror.New(404, "no such skill change", nil)
	}
	st, err := learnedNow(ctx, deps.Catalog, deps.Folders, deps.Ownership, deps.Writer, in.Workspace, nil)
	if err != nil {
		return err
	}
	if block := revertBlock(st, p); block != "" {
		return apperror.New(409, block, nil)
	}
	name := changedSkill(p)
	if err := p.Revert(in.Reason, in.Now); err != nil {
		return apperror.New(400, err.Error(), nil)
	}

	if p.Op() == enum.SkillProposalCreate {
		if err := deps.Writer.Archive(ctx, enum.SkillRootNusashell, name, p.AcceptedDigest()); err != nil {
			return err
		}
		if err := deps.Decisions.CommitRevert(context.WithoutCancel(ctx), p, nil); err != nil {
			decideLog(ctx, deps, "skill-revert-commit-failed", p, err)
			return apperror.New(500, "the skill file was archived, but the revert was not recorded", err)
		}
		return nil
	}

	row := st.rows[name]
	if row == nil {
		return apperror.New(409, "the skill has no ownership row to restore", nil)
	}
	written, err := deps.Writer.WriteFile(ctx, enum.SkillRootNusashell, p.PreviousFile(), p.AcceptedDigest())
	if err != nil {
		return err
	}
	restored, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, row.Level(), written.Digest)
	if err != nil {
		decideLog(ctx, deps, "skill-revert-row-refused", p, err)
		return apperror.New(500, "the earlier skill file was written back, but the revert was not recorded", err)
	}
	if err := deps.Decisions.CommitRevert(context.WithoutCancel(ctx), p, restored); err != nil {
		decideLog(ctx, deps, "skill-revert-commit-failed", p, err)
		return apperror.New(500, "the earlier skill file was written back, but the revert was not recorded", err)
	}
	return nil
}

// changedSkill is the name of the skill a change wrote: a create's own name,
// a patch's target.
func changedSkill(p *aggregate.SkillProposal) string {
	if p.Op() == enum.SkillProposalPatch {
		return p.TargetName()
	}
	return p.Name()
}

// revertBlock is why the owner cannot revert a change now, in the owner's
// terms, or "" when a revert would go through. The skill on disk must be the
// exact file the change wrote: a later change of the same skill, or the
// owner's own edit, moved it, and reverting under it would drop that work.
// A later change that was itself reverted puts the file back, so this one is
// revertable again.
func revertBlock(st learnedState, p *aggregate.SkillProposal) string {
	if p.Status() == enum.SkillProposalReverted {
		return "this change was already reverted"
	}
	digest, live := st.onDisk[changedSkill(p)]
	switch {
	case !live:
		return "the skill is no longer in the library"
	case p.AcceptedDigest() == "" || digest != p.AcceptedDigest():
		return "the skill changed since this change was applied"
	case p.Op() == enum.SkillProposalPatch && p.PreviousFile() == "":
		return "no earlier version of the skill was kept for this change"
	}
	return ""
}

// commitFailedText says what a failed commit left. A create's leftover is the
// loop's own: the next pass archives it when it retires the change. A patch's
// new bytes sit under the old row, which no longer describes them, so the
// skill reads as the owner's until its level is set again on the Skills page.
func commitFailedText(p *aggregate.SkillProposal) string {
	if p.Op() == enum.SkillProposalPatch {
		return "the loop wrote the skill file, but the change was not recorded; the skill reads as changed by hand until its level is set on the Skills page"
	}
	return "the skill file is written but the change was not recorded"
}

// ownFileRelease is what closing a proposal did to the file on disk.
type ownFileRelease int

const (
	ownFileLeft ownFileRelease = iota
	ownFileArchived
	ownFileAlreadyGone
)

// releaseOwnFile archives the loop's own leftover of a create before the create
// is closed. An accept whose commit failed leaves the file with no ownership row,
// and once the proposal is closed nothing would ever remove it: a live nusashell
// skill with no row is worse than an unaccepted proposal. A patch's leftover is
// not archived: its row still describes the file the patch read, and the owner
// settles its level on the Skills page. The archive is guarded by the digest the
// decision read, so a file edited since is refused, not moved. A file already
// gone is what closing wanted, so it is not an error.
func releaseOwnFile(ctx context.Context, writer repository.SkillWriter, st learnedState, p *aggregate.SkillProposal) (ownFileRelease, error) {
	if p.Op() != enum.SkillProposalCreate {
		return ownFileLeft, nil
	}
	if !st.own[p.ID()] {
		if _, present := st.onDisk[p.Name()]; !present {
			return ownFileAlreadyGone, nil
		}
		return ownFileLeft, nil
	}
	err := writer.Archive(ctx, enum.SkillRootNusashell, p.Name(), st.onDisk[p.Name()])
	if err != nil && apperror.As(err).StatusCode() == 404 {
		return ownFileAlreadyGone, nil
	}
	if err != nil {
		return ownFileLeft, err
	}
	return ownFileArchived, nil
}

// withCommas writes a byte count with thousands separators, the way the owner
// reads it in a sentence.
func withCommas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// decideLog records the apply and revert failures that leave the file and the
// database inconsistent — the owner chose logging over rollback, because a
// rollback can overwrite a concurrent edit while the flip-to-user rule heals
// the rest.
func decideLog(ctx context.Context, deps ApplyDeps, kind string, p *aggregate.SkillProposal, cause error) {
	if deps.Log == nil {
		return
	}
	_ = deps.Log.Append(ctx, kind, map[string]string{
		"proposal": p.ID(),
		"name":     p.Name(),
		"error":    cause.Error(),
	})
}
