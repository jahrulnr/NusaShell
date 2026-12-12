package skill

import (
	"context"
	"fmt"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// RecoverDeps are the ports the startup manifest recovery needs: the
// recorded changes and the write-ahead rows, the decisions and ownership
// rows their settlement commits through, the catalog the files are read
// back through, and the writer that heals them.
type RecoverDeps struct {
	Proposals repository.SkillProposals
	Decisions repository.SkillDecisions
	Ownership repository.SkillOwnership
	Catalog   repository.Skills
	Writer    repository.SkillWriter
}

// RecoverManifests heals the half-written state a crash can leave inside a
// manifest write. SKILL.md is the commit point and the manifest digest
// covers it with the supporting files, so a state between "supporting files
// published" and "SKILL.md renamed" — or between "SKILL.md renamed" and
// "recorded removals swept" — matches no recorded digest and is never a
// valid skill. For every skill with a recorded applied change, the pass
// decides from recorded data alone:
//
//   - SKILL.md still holds the recorded pre-image: the write never
//     committed, so the files the change introduced are removed and its
//     pre-image files are republished — a rollback to the recorded state.
//   - SKILL.md holds the change's committed bytes: the write committed, so
//     the recorded removals the sweep never reached are finished.
//   - anything else: no guess — the skill is reported and left untouched.
//
// A proposal still marked applying carries its pre-image durably, so the
// pass settles it the same way: SKILL.md at the pre-image (or absent, for a
// create) means the write never committed — the change's files are rolled
// back and the row returns to pending; SKILL.md at the committed bytes means
// the write landed — the recorded sweep is finished and the decision and
// ownership row commit; anything else is reported and left untouched.
//
// Only paths recorded manifests name are ever removed, and only while the
// bytes on disk still equal the recorded ones: a file the owner keeps in a
// class directory, or one whose content moved since it was recorded —
// including content recreated at a path automation once used — survives
// every heal. A skill with no recorded applied change and no applying row
// is not this pass's business and is never touched. It returns one
// diagnostic line per skill or change it could not settle, naming the skill
// and the recorded SKILL.md digests it compared against.
func RecoverManifests(ctx context.Context, deps RecoverDeps) ([]string, error) {
	applying, err := deps.Proposals.Applying(ctx, recordedChangesScan)
	if err != nil {
		return nil, err
	}
	changes, err := deps.Proposals.Changes(ctx, recordedChangesScan)
	if err != nil {
		return nil, err
	}
	latest, names := latestAccepted(changes)
	if len(names) == 0 && len(applying) == 0 {
		return nil, nil
	}
	catalog, err := deps.Catalog.List(ctx, "")
	if err != nil {
		return nil, err
	}
	live := map[string]repository.Skill{}
	for _, s := range catalog.Skills {
		if s.Source == string(enum.SkillRootNusashell) {
			live[s.Name] = s
		}
	}
	var diagnostics []string
	// Write-ahead rows settle first: a finish commits its decision, so the
	// accepted-change read is taken again below and sees the state disk can
	// actually match.
	for _, p := range applying {
		line, err := healApplying(ctx, deps, live, p)
		if err != nil {
			return diagnostics, err
		}
		if line != "" {
			diagnostics = append(diagnostics, line)
		}
	}
	if len(applying) > 0 {
		changes, err = deps.Proposals.Changes(ctx, recordedChangesScan)
		if err != nil {
			return diagnostics, err
		}
		latest, names = latestAccepted(changes)
	}
	for _, name := range names {
		p := latest[name]
		entry, onDisk := live[name]
		if !onDisk {
			// A delete's committed state is the skill's absence; anything
			// else recorded-but-not-live is a half-write to report.
			if p.Op() != enum.SkillProposalDelete {
				diagnostics = append(diagnostics, fmt.Sprintf("skill %s: a change is recorded but the skill is not live — nothing touched", name))
			}
			continue
		}
		_, content, err := deps.Catalog.Read(ctx, "", name)
		if err != nil {
			diagnostics = append(diagnostics, fmt.Sprintf("skill %s: the skill file cannot be read (%v) — nothing touched", name, err))
			continue
		}
		committedFile, _, cause, unreadable := proposalExactFile(deps.Writer, p)
		if unreadable {
			diagnostics = append(diagnostics, fmt.Sprintf("skill %s: the recorded change cannot be rendered (%s) — nothing touched", name, cause))
			continue
		}
		previous := p.PreviousFile()
		switch {
		case p.Op() == enum.SkillProposalDelete:
			// A delete's committed state is absence, which is what the live
			// catalog just showed is not the case — a same-named skill is
			// back and is not this pass's to move.
			diagnostics = append(diagnostics, fmt.Sprintf("skill %s: a delete is recorded but the skill is live again — nothing touched", name))
		case previous != "" && content == previous:
			// The commit point never moved: roll back to the recorded
			// pre-image. The sweep set is the change's own recorded manifest
			// minus the pre-image — the files it introduced.
			remove := introducedSweep(p.Files(), p.PreviousFiles())
			if _, err := deps.Writer.WriteManifestFile(ctx, enum.SkillRootNusashell, previous, p.PreviousFiles(), remove, entry.Digest); err != nil {
				diagnostics = append(diagnostics, fmt.Sprintf("skill %s: rollback heal failed: %v", name, err))
			}
		case content == committedFile:
			// The commit point holds the change's bytes: finish the sweep
			// the write may have died before reaching — the recorded
			// pre-image paths this change dropped whose bytes still match.
			recorded, err := recordedSkillFiles(ctx, deps.Proposals, name)
			if err != nil {
				return diagnostics, err
			}
			remove := recordedSweep(recorded, p.PreviousFiles(), manifestFilesMap(p.Files()))
			if _, err := deps.Writer.WriteManifestFile(ctx, enum.SkillRootNusashell, content, manifestFilesMap(p.Files()), remove, entry.Digest); err != nil {
				diagnostics = append(diagnostics, fmt.Sprintf("skill %s: sweep heal failed: %v", name, err))
			}
		default:
			diagnostics = append(diagnostics, fmt.Sprintf("skill %s: SKILL.md matches neither recorded state (preimage %s, committed %s) — nothing touched",
				name, valueobject.SkillDigest(previous), valueobject.SkillDigest(committedFile)))
		}
	}
	return diagnostics, nil
}

// latestAccepted folds the applied-change read into the newest accepted
// change per skill, in the order they were seen. Changes answers newest
// apply first, so the first accepted change seen for a skill is the one
// whose recorded state disk can still match. A reverted change describes a
// state that was undone; the change before it carries the standing record.
func latestAccepted(changes []*aggregate.SkillProposal) (map[string]*aggregate.SkillProposal, []string) {
	latest := map[string]*aggregate.SkillProposal{}
	var names []string
	for _, c := range changes {
		if c.Status() != enum.SkillProposalAccepted {
			continue
		}
		name := changedSkill(c)
		if _, seen := latest[name]; !seen {
			latest[name] = c
			names = append(names, name)
		}
	}
	return latest, names
}

// healApplying settles one write-ahead row and returns its diagnostic line,
// or "" when the row was settled. The commit point decides: SKILL.md still
// the recorded pre-image — or absent, for a create — means the write never
// committed, so the change's files are rolled back and the row returns to
// pending; the committed bytes mean the write landed, so the recorded sweep
// is finished and the decision commits with its ownership row.
func healApplying(ctx context.Context, deps RecoverDeps, live map[string]repository.Skill, p *aggregate.SkillProposal) (string, error) {
	name := changedSkill(p)
	// A delete renders no committed file — its write is the quarantine — so
	// the render check applies to every other op.
	committedFile := ""
	if p.Op() != enum.SkillProposalDelete {
		var cause string
		var unreadable bool
		committedFile, _, cause, unreadable = proposalExactFile(deps.Writer, p)
		if unreadable {
			return fmt.Sprintf("skill %s: the applying change cannot be rendered (%s) — nothing touched", name, cause), nil
		}
	}
	entry, onDisk := live[name]
	var content string
	if onDisk {
		_, read, err := deps.Catalog.Read(ctx, "", name)
		if err != nil {
			return fmt.Sprintf("skill %s: the skill file cannot be read (%v) — nothing touched", name, err), nil
		}
		content = read
	}
	switch {
	case p.Op() == enum.SkillProposalCreate && !onDisk:
		// The commit point never landed: roll back every file the change
		// introduced — each removed only while disk still holds the recorded
		// bytes — and return the row to pending.
		if err := deps.Writer.RemoveManifestFiles(ctx, enum.SkillRootNusashell, name, introducedSweep(p.Files(), nil)); err != nil {
			return fmt.Sprintf("skill %s: rollback heal failed: %v", name, err), nil
		}
		return "", releaseApplying(ctx, deps, p)
	case (p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge) && onDisk && content == p.PreviousFile():
		// The commit point still holds the pre-image: roll back to it — the
		// pre-image files republished, the introduced ones swept. A merge's
		// sources were never touched: their removal runs only after the
		// survivor's write commits.
		remove := introducedSweep(p.Files(), p.PreviousFiles())
		if _, err := deps.Writer.WriteManifestFile(ctx, enum.SkillRootNusashell, p.PreviousFile(), p.PreviousFiles(), remove, entry.Digest); err != nil {
			return fmt.Sprintf("skill %s: rollback heal failed: %v", name, err), nil
		}
		return "", releaseApplying(ctx, deps, p)
	case p.Op() == enum.SkillProposalDelete && onDisk && content == p.Sources()[0].File:
		// The quarantine never ran or recovery already restored it: the
		// skill reads exactly as the delete found it, so the row returns
		// to pending with nothing else owed.
		return "", releaseApplying(ctx, deps, p)
	case p.Op() == enum.SkillProposalDelete && !onDisk:
		// The quarantine hid the skill and the decision never committed —
		// the ownership row survived, so the hidden bytes go back live.
		// RecoverDeletes settles the same quarantine from the row's side;
		// this arm covers a pass that reaches the row first.
		pending, err := deps.Writer.PendingDeletes(ctx, enum.SkillRootNusashell)
		if err != nil {
			return fmt.Sprintf("skill %s: the interrupted delete's quarantine cannot be listed (%v) — nothing touched", name, err), nil
		}
		for _, d := range pending {
			if d.Name() != name {
				continue
			}
			if err := d.Restore(ctx); err != nil {
				return fmt.Sprintf("skill %s: rollback heal failed: %v", name, err), nil
			}
			return "", releaseApplying(ctx, deps, p)
		}
		return fmt.Sprintf("skill %s: the skill is gone and no quarantine holds it — nothing touched", name), nil
	case onDisk && content == committedFile:
		// The commit point holds the change's bytes: finish the recorded
		// sweep the write may have died before reaching, then commit the
		// decision and its ownership row — the apply did land. A merge
		// removes its sources only after the survivor's write, so an
		// interrupted apply can leave them live: each still-live source is
		// archived at the digest it was admitted with before the decision
		// commits, and one that moved blocks the finish.
		if p.Op() == enum.SkillProposalMerge {
			for _, s := range p.Sources() {
				if _, still := live[s.Name]; !still {
					continue
				}
				if err := deps.Writer.Archive(ctx, enum.SkillRootNusashell, s.Name, s.Digest); err != nil {
					return fmt.Sprintf("skill %s: a merge source could not be removed (%v) — nothing touched", name, err), nil
				}
			}
		}
		var remove map[string]string
		if p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge {
			recorded, err := recordedSkillFiles(ctx, deps.Proposals, name)
			if err != nil {
				return "", err
			}
			remove = recordedSweep(recorded, p.PreviousFiles(), manifestFilesMap(p.Files()))
		}
		written, err := deps.Writer.WriteManifestFile(ctx, enum.SkillRootNusashell, committedFile, manifestFilesMap(p.Files()), remove, entry.Digest)
		if err != nil {
			return fmt.Sprintf("skill %s: finish heal failed: %v", name, err), nil
		}
		if err := p.AcceptWithDigest(written.Path, enum.SkillLevelAgent, time.Now(), written.Digest); err != nil {
			return fmt.Sprintf("skill %s: the recorded change cannot be accepted (%v) — nothing touched", name, err), nil
		}
		current, err := deps.Ownership.Get(ctx, enum.SkillRootNusashell, name)
		if err != nil {
			if apperror.As(err).StatusCode() != 404 {
				return "", err
			}
			current = nil
		}
		row, err := aggregate.ApplySkillOwnership(current, p, written.Digest)
		if err != nil {
			return fmt.Sprintf("skill %s: the ownership row refuses the recorded write (%v) — nothing touched", name, err), nil
		}
		if err := deps.Decisions.Commit(ctx, p, row); err != nil {
			return fmt.Sprintf("skill %s: the decision could not be recorded (%v) — nothing touched", name, err), nil
		}
		return "", nil
	default:
		previous := p.PreviousFile()
		return fmt.Sprintf("skill %s: SKILL.md matches neither recorded state (preimage %s, committed %s) — nothing touched",
			name, valueobject.SkillDigest(previous), valueobject.SkillDigest(committedFile)), nil
	}
}

// releaseApplying returns a rolled-back write-ahead row to pending: the
// store's swap lands first, then the proposal's own state follows it.
func releaseApplying(ctx context.Context, deps RecoverDeps, p *aggregate.SkillProposal) error {
	if err := deps.Decisions.ReleaseApply(ctx, p); err != nil {
		return fmt.Errorf("the proposal's release could not be recorded: %w", err)
	}
	return p.ReleaseApply()
}
