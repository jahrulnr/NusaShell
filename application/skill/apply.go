package skill

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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
	// Library is the shared write gate Revert runs its whole read-decide-
	// write under. Apply never takes it — its callers already hold the
	// lock, and the gate is not reentrant. Nil runs ungated.
	Library *LibraryWrites
}

// Apply writes one admitted change to the library at agent level in three
// phases: the pre-image and the applying marker are stored first, the skill
// file and its manifest second, and the decision plus the skill's ownership
// row last. A patch keeps the exact bytes it replaces, so the owner can
// revert it. A change that no longer matches the world — its target gone or
// changed, its name taken, the catalog full — is refused with a 409 naming
// the state it found, and nothing is written. The commit cannot be undone by
// the write: when it fails the file stays, the row remains applying, startup
// recovery finishes or rolls it back, and the 500 says the change was not
// recorded.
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
	if p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge {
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
	// A merge's removed sources answer to the same open rule as its survivor:
	// their rows must still describe the files the change was read against,
	// so each one's row is loaded beside the survivor's.
	if p.Op() == enum.SkillProposalMerge {
		for _, s := range p.Sources() {
			srow, err := deps.Ownership.Get(ctx, enum.SkillRootNusashell, s.Name)
			if err != nil {
				if apperror.As(err).StatusCode() != 404 {
					return err
				}
				continue
			}
			rows = append(rows, srow)
		}
	}
	st, err := newLearnedState(catalog.Skills, rows, taken).withOwnDocs(deps.Writer, []*aggregate.SkillProposal{p})
	if err != nil {
		return err
	}
	if !st.open(p) {
		return apperror.New(409, st.supersedeCause(p), nil)
	}
	// A delete renders no file — its write is the quarantine below — so the
	// document render is skipped for it.
	file := ""
	if p.Op() != enum.SkillProposalDelete {
		var cause string
		var unreadable bool
		file, _, cause, unreadable = proposalExactFile(deps.Writer, p)
		if unreadable {
			return apperror.New(409, cause, nil)
		}
	}

	// The catalog byte accounting is validation's, re-checked because the
	// catalog may have grown since: every live name and description, plus the
	// incoming skill's — a delete adds none. A patch's or a merge's survivor
	// leaves with its old bytes, a merge's removed sources and a delete's
	// target leave whole, and the loop's own leftover is counted once, as the
	// incoming skill's.
	total := 0
	if p.Op() != enum.SkillProposalDelete {
		total = aggregate.SkillCatalogBytes(p.Name(), p.Description())
	}
	mergeSources := map[string]bool{}
	for _, s := range p.Sources() {
		mergeSources[s.Name] = true
	}
	for _, s := range catalog.Skills {
		if s.Source != string(enum.SkillRootNusashell) {
			total += aggregate.SkillCatalogBytes(s.Name, s.Description)
			continue
		}
		switch {
		case s.Name == rowName && (p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge || st.own[p.ID()]):
			continue
		case p.Op() == enum.SkillProposalMerge && mergeSources[s.Name]:
			continue
		case p.Op() == enum.SkillProposalDelete && s.Name == targetName:
			continue
		}
		total += aggregate.SkillCatalogBytes(s.Name, s.Description)
	}
	switch {
	case deps.Budget <= 0:
		return apperror.New(409, "no catalog budget is set; the owner sets it", nil)
	case total > deps.Budget:
		over := total - deps.Budget
		return apperror.New(409, fmt.Sprintf("the catalog would be over its byte budget by %s bytes", withCommas(over)), nil)
	}

	expectDigest := ""
	var previousFiles map[string]string
	// evidencePrevious is the file-evidence pre-image: for a patch or a merge's
	// survivor the skill's own manifest; for a merge the union rule — a
	// supporting file whose bytes some touched skill already held at that path
	// is carried, not authored, and owes no new citation.
	var evidencePrevious map[string]string
	if p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge {
		expectDigest = p.TargetDigest()
		// The bytes a revert puts back are the ones the change was read
		// against, proven by their manifest digest; anything else is a moved
		// target. The pre-image is the whole manifest — SKILL.md plus the
		// supporting files — because the revert restores all of it.
		_, previous, err := deps.Catalog.Read(ctx, workspace, targetName)
		if err != nil {
			return err
		}
		previousFiles, err = deps.Writer.ReadFiles(ctx, enum.SkillRootNusashell, targetName)
		if err != nil {
			return err
		}
		if valueobject.SkillManifestDigest(previous, manifestFilesOf(previousFiles)) != p.TargetDigest() {
			return apperror.New(409, "the target changed since the change was read", nil)
		}
		if err := p.SetPreviousFile(previous); err != nil {
			return apperror.New(409, err.Error(), nil)
		}
		if err := p.SetPreviousFiles(previousFiles); err != nil {
			return apperror.New(409, err.Error(), nil)
		}
		evidencePrevious = previousFiles
	}
	// A merge removes every source but its survivor and a delete removes its
	// target: each one's exact bytes are recorded before the first filesystem
	// write, proven against the manifest digest the change was admitted at,
	// so a revert can put them back and a moved source refuses the apply.
	var sourceManifests []map[string]string
	for _, s := range p.Sources() {
		_, file, err := deps.Catalog.Read(ctx, workspace, s.Name)
		if err != nil {
			return err
		}
		files, err := deps.Writer.ReadFiles(ctx, enum.SkillRootNusashell, s.Name)
		if err != nil {
			return err
		}
		if valueobject.SkillManifestDigest(file, manifestFilesOf(files)) != s.Digest {
			return apperror.New(409, fmt.Sprintf("the merged-away skill %s changed since the change was read", s.Name), nil)
		}
		if err := p.RecordSourcePreimage(s.Name, file, files); err != nil {
			return apperror.New(409, err.Error(), nil)
		}
		sourceManifests = append(sourceManifests, files)
	}
	if p.Op() == enum.SkillProposalMerge {
		evidencePrevious = carriedEvidencePrevious(p.Files(), append([]map[string]string{previousFiles}, sourceManifests...)...)
	}
	// The manifest's own rules are checked before anything touches disk; the
	// writer checks them again at the boundary. So is the evidence shape:
	// every file the change introduces or rewrites carries a citation of a
	// kind its class allows — proof already happened at admission.
	if vs := aggregate.CheckSkillFiles(p.Files()); len(vs) > 0 {
		msgs := make([]string, len(vs))
		for i, v := range vs {
			msgs[i] = v.Message
		}
		return apperror.New(400, "the skill manifest is invalid: "+strings.Join(msgs, "; "), nil)
	}
	if vs := aggregate.CheckSkillFileEvidence(p.Files(), evidencePrevious); len(vs) > 0 {
		msgs := make([]string, len(vs))
		for i, v := range vs {
			msgs[i] = v.Message
		}
		return apperror.New(400, "the skill manifest is invalid: "+strings.Join(msgs, "; "), nil)
	}
	// The content scan is the unattended path's guardrail: a skill carrying a
	// standing instruction, a credential read, or a download-and-run shape is
	// refused outright — there is no reviewer to ask. It runs here, before the
	// write, for every producer of a change.
	if vs := aggregate.CheckSkillContentRisk(contentRiskFields(p)); len(vs) > 0 {
		msgs := make([]string, len(vs))
		for i, v := range vs {
			msgs[i] = v.Message
		}
		return apperror.New(400, "the skill content is refused: "+strings.Join(msgs, "; "), nil)
	}
	// The sweep set comes from recorded manifests and recorded bytes only: of
	// the pre-image's supporting files, the ones some accepted change of this
	// skill recorded — and whose disk bytes still equal what it recorded —
	// that the new manifest does not name. A file the owner keeps in a class
	// directory is in no change's manifest, and a file whose content moved is
	// no longer the recorded bytes, so neither is ever removed.
	var remove map[string]string
	if p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge {
		recorded, err := recordedSkillFiles(ctx, deps.Proposals, targetName)
		if err != nil {
			return err
		}
		remove = recordedSweep(recorded, previousFiles, manifestFilesMap(p.Files()))
	}
	// Phase 1 of the write-ahead protocol: the pre-image and the applying
	// marker are durable before the first filesystem write, so a crash in the
	// write leaves a row recovery can settle — never a pending row with no
	// pre-image and debris no pass ever saw.
	if err := deps.Decisions.BeginApply(ctx, p); err != nil {
		return err
	}
	if err := p.BeginApply(); err != nil {
		return apperror.New(500, "the apply marker could not be set on the proposal", err)
	}
	var written repository.SkillWritten
	var deletion repository.SkillFileDelete
	switch p.Op() {
	case enum.SkillProposalDelete:
		// The delete's whole write is the quarantine: SKILL.md and the
		// manifest directories hidden behind a restorable handle, guarded by
		// the digest the change was read against. Finish makes it permanent
		// only after the decision commits.
		deletion, err = deps.Writer.PrepareDelete(ctx, enum.SkillRootNusashell, targetName, p.TargetDigest())
		if err != nil {
			return err
		}
	default:
		written, err = deps.Writer.WriteManifestFile(ctx, enum.SkillRootNusashell, file, manifestFilesMap(p.Files()), remove, expectDigest)
		if err != nil {
			// The writer's own refusal names what moved: the name taken on
			// disk for a create, the manifest changed or gone since a patch
			// or merge survivor was read. The row stays applying; startup
			// recovery settles it.
			return err
		}
		// A merge's survivor is committed first — its SKILL.md is the commit
		// point — and only then are the removed sources archived, each
		// guarded by the digest the change was admitted at. A source whose
		// bytes moved refuses the whole apply with the survivor already
		// written; recovery finishes the removal and the decision.
		if p.Op() == enum.SkillProposalMerge {
			for _, s := range p.Sources() {
				if err := deps.Writer.Archive(ctx, enum.SkillRootNusashell, s.Name, s.Digest); err != nil {
					return err
				}
			}
		}
	}

	acceptPath, acceptDigest := "", p.TargetDigest()
	if p.Op() != enum.SkillProposalDelete {
		acceptPath, acceptDigest = written.Path, written.Digest
	} else {
		// A delete writes nothing; the path it records is the skill it
		// removed, and the digest is the state it verified gone.
		acceptPath = p.Sources()[0].Path
	}
	if err := p.AcceptWithDigest(acceptPath, enum.SkillLevelAgent, now, acceptDigest); err != nil {
		return apperror.New(409, err.Error(), nil)
	}
	var newRow *aggregate.SkillOwnership
	if p.Op() != enum.SkillProposalDelete {
		newRow, err = aggregate.ApplySkillOwnership(row, p, written.Digest)
		if err != nil {
			// The file is already written, so this is a partial write, not a
			// refusal. Nothing flips the row by itself; only an owner move does.
			decideLog(ctx, deps, "skill-apply-row-refused", p, err)
			return apperror.New(500, commitFailedText(p), err)
		}
	}
	if err := deps.Decisions.Commit(context.WithoutCancel(ctx), p, newRow); err != nil {
		decideLog(ctx, deps, "skill-apply-commit-failed", p, err)
		return apperror.New(500, commitFailedText(p), err)
	}
	if deletion != nil {
		// The decision is recorded and the row is gone; the quarantined bytes
		// are debris. A finish that fails is cleanup boot recovery repeats —
		// the delete already stands, so it warns rather than fails.
		if err := deletion.Finish(ctx); err != nil {
			decideLog(ctx, deps, "skill-delete-finish-failed", p, err)
		}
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
	// The whole read-decide-write is one library write phase: a reset that
	// interleaved between the catalog read and the decision's commit would
	// leave the wipe's result and this revert's result fighting over rows
	// and files neither side saw whole.
	return deps.Library.Run(ctx, func(ctx context.Context) error {
		return revert(ctx, deps, in)
	})
}

func revert(ctx context.Context, deps ApplyDeps, in RevertInput) error {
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

	if p.Op() == enum.SkillProposalDelete {
		// The delete's pre-image is its one source record: the exact
		// SKILL.md and manifest the pass read, written back create-only —
		// a same-named skill that landed meanwhile refuses the write, and
		// revertBlock already answered that case.
		src := p.Sources()[0]
		written, err := deps.Writer.WriteManifestFile(ctx, enum.SkillRootNusashell, src.File, src.Files, nil, "")
		if err != nil {
			return err
		}
		restored, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, enum.SkillLevelAgent, written.Digest)
		if err != nil {
			decideLog(ctx, deps, "skill-revert-row-refused", p, err)
			return apperror.New(500, "the removed skill was written back, but the revert was not recorded", err)
		}
		if err := deps.Decisions.CommitRevert(context.WithoutCancel(ctx), p, restored); err != nil {
			decideLog(ctx, deps, "skill-revert-commit-failed", p, err)
			return apperror.New(500, "the removed skill was written back, but the revert was not recorded", err)
		}
		return nil
	}

	row := st.rows[name]
	if row == nil {
		return apperror.New(409, "the skill has no ownership row to restore", nil)
	}
	// The pre-image is the whole manifest the change replaced: SKILL.md bytes
	// and the supporting files map, restored verbatim. The sweep set is the
	// change's own recorded manifest minus the pre-image — the files the
	// change introduced, each removed only while disk still holds the bytes
	// the change wrote — so an owner file the pre-image carries, or one that
	// landed on an introduced path since, is never removed, and a change
	// whose recorded manifest is empty removes nothing.
	remove := introducedSweep(p.Files(), p.PreviousFiles())
	written, err := deps.Writer.WriteManifestFile(ctx, enum.SkillRootNusashell, p.PreviousFile(), p.PreviousFiles(), remove, p.AcceptedDigest())
	if err != nil {
		return err
	}
	restored, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, row.Level(), written.Digest)
	if err != nil {
		decideLog(ctx, deps, "skill-revert-row-refused", p, err)
		return apperror.New(500, "the earlier skill file was written back, but the revert was not recorded", err)
	}
	// A merge also puts every removed source back, each from its own
	// pre-image, create-only: a source whose name was taken meanwhile
	// refuses before the decision is recorded.
	if p.Op() == enum.SkillProposalMerge {
		for _, s := range p.Sources() {
			if _, err := deps.Writer.WriteManifestFile(ctx, enum.SkillRootNusashell, s.File, s.Files, nil, ""); err != nil {
				return err
			}
		}
	}
	if err := deps.Decisions.CommitRevert(context.WithoutCancel(ctx), p, restored); err != nil {
		decideLog(ctx, deps, "skill-revert-commit-failed", p, err)
		return apperror.New(500, "the earlier skill file was written back, but the revert was not recorded", err)
	}
	return nil
}

// changedSkill is the name of the skill a change wrote: a create's own name,
// a patch's or a merge's survivor, a delete's target.
func changedSkill(p *aggregate.SkillProposal) string {
	if p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge {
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
	name := changedSkill(p)
	if p.Op() == enum.SkillProposalDelete {
		// The delete's end state is the skill's absence; a same-named skill
		// back on disk is someone else's, and the revert would overwrite it.
		if _, live := st.onDisk[name]; live {
			return "a skill of that name is in the library again; the revert would overwrite it"
		}
		return ""
	}
	digest, live := st.onDisk[name]
	switch {
	case !live:
		return "the skill is no longer in the library"
	case p.AcceptedDigest() == "" || digest != p.AcceptedDigest():
		return "the skill changed since this change was applied"
	case (p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge) && p.PreviousFile() == "":
		return "no earlier version of the skill was kept for this change"
	}
	if p.Op() == enum.SkillProposalMerge {
		// Every removed source must still be gone: one back on disk is a
		// skill the revert would duplicate, not restore.
		for _, s := range p.Sources() {
			if _, live := st.onDisk[s.Name]; live {
				return "a merged-away skill is in the library again; the revert would duplicate it"
			}
		}
	}
	return ""
}

// commitFailedText says what a failed commit left. The row stays applying —
// the write-ahead record is durable — so startup recovery finishes the
// decision when the committed bytes are on disk, or rolls the write back when
// they are not. A create's leftover is the loop's own until then.
func commitFailedText(p *aggregate.SkillProposal) string {
	switch p.Op() {
	case enum.SkillProposalPatch, enum.SkillProposalMerge:
		return "the loop wrote the skill file, but recording the change failed; the next start finishes or rolls it back, and the skill reads as changed by hand until its level is set on the Skills page"
	case enum.SkillProposalDelete:
		return "the skill's files are quarantined but the change was not recorded; the next start restores them or finishes the removal"
	}
	return "the skill file is written but the change was not recorded; the next start finishes or rolls it back"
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
