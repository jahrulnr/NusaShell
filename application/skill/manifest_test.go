package skill

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// A created skill carries its supporting files; reverting archives the whole
// manifest — SKILL.md and every file — with nothing left live.
func TestCreateWithManifestFilesRevertsClean(t *testing.T) {
	w, deps := decideSetup()
	p, err := aggregate.NewSkillProposal("sprop_manifest", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files: evidencedFiles([]valueobject.SkillFile{
			{Path: "references/api.md", Content: "api notes"},
			{Path: "scripts/run.sh", Content: "echo run"},
		}),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("proposal with files: %v", err)
	}
	w.proposals[p.ID()] = p
	if err := applyStored(context.Background(), deps, p.ID()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	key := "nusashell/release-notes"
	if w.files[key] == "" {
		t.Fatal("the skill file was not written")
	}
	support := w.support[key]
	if support["references/api.md"] != "api notes" || support["scripts/run.sh"] != "echo run" || len(support) != 2 {
		t.Fatalf("supporting files = %v", support)
	}
	// The row records the manifest digest, not the SKILL.md digest.
	row := w.rows[key]
	if row == nil || row.Digest() != decideManifestDigest(w.files[key], support) {
		t.Fatalf("row digest = %v, want the manifest digest", row)
	}
	if err := Revert(context.Background(), deps, revertInput(p.ID())); err != nil {
		t.Fatalf("revert: %v", err)
	}
	if _, ok := w.files[key]; ok {
		t.Error("the created SKILL.md survived the revert")
	}
	if len(w.support[key]) != 0 {
		t.Errorf("supporting files survived the revert: %v", w.support[key])
	}
}

// A patch replaces the whole manifest; the revert restores SKILL.md and the
// supporting files byte-identical and sweeps what the change introduced. The
// skill being patched is one the loop itself wrote, so its pre-image is a
// recorded manifest — the sweep may take exactly what that record drops.
func TestPatchWithManifestFilesRevertsByteIdentical(t *testing.T) {
	w, deps := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"
	support := map[string]string{
		"references/api.md": "api v1",
		"references/old.md": "the overwritten file",
		"scripts/run.sh":    "echo run",
	}
	// The producing change: a create whose recorded manifest is the pre-image.
	create, err := aggregate.NewSkillProposal("sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files:        evidencedFiles(manifestFilesOf(support)),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("create proposal: %v", err)
	}
	w.proposals[create.ID()] = create
	if err := applyStored(ctx, deps, create.ID()); err != nil {
		t.Fatalf("create apply: %v", err)
	}
	content := w.files[key]
	digest := w.rows[key].Digest()
	beforeSKILL := sha(content)
	beforeFiles := map[string]string{}
	for p, c := range support {
		beforeFiles[p] = sha(c)
	}

	in := aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: digest, TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{
			{Path: "references/api.md", Content: "api v2"},
			{Path: "references/new.md", Content: "added by the patch"},
			{Path: "scripts/run.sh", Content: "echo run"},
		}),
	}
	p, err := aggregate.NewSkillProposal("sprop_patch", in, validateTurnAt)
	if err != nil {
		t.Fatalf("patch proposal: %v", err)
	}
	w.proposals[p.ID()] = p
	if err := applyStored(ctx, deps, p.ID()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got := w.support[key]
	if got["references/api.md"] != "api v2" || got["references/new.md"] != "added by the patch" || got["scripts/run.sh"] != "echo run" || len(got) != 3 {
		t.Fatalf("manifest after patch = %v", got)
	}
	if _, ok := got["references/old.md"]; ok {
		t.Error("the recorded file the patch dropped survived the apply")
	}
	if w.files[key] == content {
		t.Fatal("the patch did not change SKILL.md")
	}

	if err := Revert(ctx, deps, revertInput(p.ID())); err != nil {
		t.Fatalf("revert: %v", err)
	}
	// SKILL.md is the pre-image byte for byte.
	if w.files[key] != content || sha(w.files[key]) != beforeSKILL {
		t.Errorf("SKILL.md after revert = sha %s, want %s", sha(w.files[key]), beforeSKILL)
	}
	// Every pre-image supporting file is back byte-identical.
	restored := w.support[key]
	for path, sum := range beforeFiles {
		if restored[path] == "" || sha(restored[path]) != sum {
			t.Errorf("%s after revert sha = %s, want %s", path, sha(restored[path]), sum)
		}
	}
	if len(restored) != len(beforeFiles) {
		t.Errorf("manifest after revert = %v, want exactly the pre-image set", restored)
	}
	// The file the change introduced leaves no trace.
	if _, ok := restored["references/new.md"]; ok {
		t.Error("the patch-introduced file survived the revert")
	}
	// And the row follows the restored manifest.
	row := w.rows[key]
	if row == nil || row.Digest() != decideManifestDigest(content, support) {
		t.Errorf("row after revert = %v, want the pre-image manifest digest", row)
	}
}

// A file the owner keeps inside a class directory is in no change's recorded
// manifest, so neither an apply nor a revert may delete it — even while the
// sweep takes the recorded files around it.
func TestUnrecordedOwnerFileSurvivesApplyAndRevert(t *testing.T) {
	w, deps := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"
	support := map[string]string{"references/api.md": "api v1"}
	create, err := aggregate.NewSkillProposal("sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files:        evidencedFiles(manifestFilesOf(support)),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("create proposal: %v", err)
	}
	w.proposals[create.ID()] = create
	if err := applyStored(ctx, deps, create.ID()); err != nil {
		t.Fatalf("create apply: %v", err)
	}
	// The owner drops a note into references/ and re-levels the skill: the
	// catalog digest — and the row — now cover it, but no change recorded it.
	content := w.files[key]
	w.support[key]["references/keep.md"] = "owner notes"
	ownerDigest := decideManifestDigest(content, w.support[key])
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, ownerDigest)
	if err != nil {
		t.Fatalf("owner row: %v", err)
	}
	w.rows[key] = row

	patch, err := aggregate.NewSkillProposal("sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: ownerDigest, TargetLevel: enum.SkillLevelAgent,
		// The patch drops the recorded api.md and adds a script; the owner
		// file is nobody's manifest but the disk's.
		Files: evidencedFiles([]valueobject.SkillFile{{Path: "scripts/run.sh", Content: "echo run"}}),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("patch proposal: %v", err)
	}
	w.proposals[patch.ID()] = patch
	if err := applyStored(ctx, deps, patch.ID()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got := w.support[key]
	if got["references/keep.md"] != "owner notes" {
		t.Fatalf("the owner file did not survive the apply: %v", got)
	}
	if _, ok := got["references/api.md"]; ok {
		t.Error("the recorded file the patch dropped survived the apply")
	}
	if got["scripts/run.sh"] != "echo run" || len(got) != 2 {
		t.Fatalf("manifest after patch = %v", got)
	}

	if err := Revert(ctx, deps, revertInput(patch.ID())); err != nil {
		t.Fatalf("revert: %v", err)
	}
	restored := w.support[key]
	if restored["references/keep.md"] != "owner notes" {
		t.Fatalf("the owner file did not survive the revert: %v", restored)
	}
	if restored["references/api.md"] != "api v1" || len(restored) != 2 {
		t.Fatalf("manifest after revert = %v, want the pre-image plus the owner file", restored)
	}
	if _, ok := restored["scripts/run.sh"]; ok {
		t.Error("the patch-introduced file survived the revert")
	}
}

// A change recorded before manifests existed carries empty files and
// previous_files — the released rows. Reverting one restores its SKILL.md
// pre-image and must not delete a single supporting file, recorded or not.
func TestRevertOfChangeWithEmptyRecordedManifestDeletesNothing(t *testing.T) {
	w, deps := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"
	current := "release-notes\nUse when writing release notes\n## Steps\n1. new way"
	previous := "release-notes\nUse when writing release notes\n## Steps\n1. old way"
	support := map[string]string{
		"references/keep.md": "owner notes",
		"references/old.md":  "written before manifests",
	}
	w.files[key] = current
	w.supportMap()[key] = map[string]string{}
	for p, c := range support {
		w.support[key][p] = c
	}
	digest := decideManifestDigest(current, support)
	moveRow(t, w, "release-notes", enum.SkillLevelAgent, digest)

	// The stored accepted patch exactly as a pre-0042 row hydrates: a
	// previous_file but no recorded manifest on either side.
	p, err := aggregate.NewSkillProposal("sprop_released", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. new way\n2. then check",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: "whatever", TargetLevel: enum.SkillLevelAgent,
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("proposal: %v", err)
	}
	if err := p.SetPreviousFile(previous); err != nil {
		t.Fatalf("preimage: %v", err)
	}
	if err := p.AcceptWithDigest(key+"/SKILL.md", enum.SkillLevelAgent, validateTurnAt.AddDate(0, 0, 1), digest); err != nil {
		t.Fatalf("accept: %v", err)
	}
	w.proposals[p.ID()] = p

	if err := Revert(ctx, deps, revertInput(p.ID())); err != nil {
		t.Fatalf("revert: %v", err)
	}
	if w.files[key] != previous {
		t.Errorf("SKILL.md after revert = %q, want the pre-image", w.files[key])
	}
	got := w.support[key]
	if len(got) != len(support) || got["references/keep.md"] != "owner notes" || got["references/old.md"] != "written before manifests" {
		t.Fatalf("the released-row revert deleted supporting files: %v", got)
	}
}

// A patch whose manifest only adds files records no removal at all: every
// pre-image file stays, byte-identical.
func TestPatchThatOnlyAddsFilesDeletesNothing(t *testing.T) {
	w, deps := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"
	support := map[string]string{
		"references/api.md": "api v1",
		"references/old.md": "still wanted",
	}
	create, err := aggregate.NewSkillProposal("sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files:        evidencedFiles(manifestFilesOf(support)),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("create proposal: %v", err)
	}
	w.proposals[create.ID()] = create
	if err := applyStored(ctx, deps, create.ID()); err != nil {
		t.Fatalf("create apply: %v", err)
	}
	digest := w.rows[key].Digest()

	patch, err := aggregate.NewSkillProposal("sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: digest, TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{
			{Path: "references/api.md", Content: "api v2"},
			{Path: "references/old.md", Content: "still wanted"},
			{Path: "references/new.md", Content: "added by the patch"},
		}),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("patch proposal: %v", err)
	}
	w.proposals[patch.ID()] = patch
	if err := applyStored(ctx, deps, patch.ID()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got := w.support[key]
	if len(got) != 3 || got["references/api.md"] != "api v2" || got["references/old.md"] != "still wanted" || got["references/new.md"] != "added by the patch" {
		t.Fatalf("manifest after additive patch = %v", got)
	}
}

// The sweep's content check is what makes a recorded path safe to name
// forever: a file the owner recreated at a path automation once used no
// longer holds the recorded bytes, so the next patch leaves it alone —
// while a recorded path whose bytes still match is still swept.
func TestRecordedPathWithOwnerBytesSurvivesTheSweep(t *testing.T) {
	w, deps := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"

	// The producing change recorded automation bytes at this path.
	create, err := aggregate.NewSkillProposal("sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files: evidencedFiles([]valueobject.SkillFile{
			{Path: "references/api.md", Content: "api v1"},
			{Path: "references/recreated.md", Content: "automation bytes"},
		}),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("create proposal: %v", err)
	}
	w.proposals[create.ID()] = create
	if err := applyStored(ctx, deps, create.ID()); err != nil {
		t.Fatalf("create apply: %v", err)
	}
	// The owner put their own bytes at the recorded path and re-leveled: the
	// row and the catalog now cover the owner's manifest.
	w.support[key]["references/recreated.md"] = "owner bytes"
	ownerDigest := decideManifestDigest(w.files[key], w.support[key])
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, ownerDigest)
	if err != nil {
		t.Fatalf("owner row: %v", err)
	}
	w.rows[key] = row

	// A patch that drops api.md and adds a script must not take the owner's
	// file: the recorded bytes no longer sit there.
	patch, err := aggregate.NewSkillProposal("sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: ownerDigest, TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{{Path: "scripts/run.sh", Content: "echo run"}}),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("patch proposal: %v", err)
	}
	w.proposals[patch.ID()] = patch
	if err := applyStored(ctx, deps, patch.ID()); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got := w.support[key]
	if got["references/recreated.md"] != "owner bytes" {
		t.Fatalf("the owner's recreated file did not survive the sweep: %v", got)
	}
	if _, ok := got["references/api.md"]; ok {
		t.Error("the recorded file whose bytes still matched survived the sweep")
	}
	if got["scripts/run.sh"] != "echo run" || len(got) != 2 {
		t.Fatalf("manifest after patch = %v", got)
	}
}

// A reverted change's manifest describes a state that was undone, so its
// paths are not automation's to sweep either: the owner recreating one of
// them is safe from the next patch by construction.
func TestRevertedPathsAreNotSweepable(t *testing.T) {
	w, deps := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"

	create, err := aggregate.NewSkillProposal("sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files:        evidencedFiles([]valueobject.SkillFile{{Path: "references/api.md", Content: "api v1"}}),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("create proposal: %v", err)
	}
	w.proposals[create.ID()] = create
	if err := applyStored(ctx, deps, create.ID()); err != nil {
		t.Fatalf("create apply: %v", err)
	}

	// A patch adds recreated.md with automation bytes, then the owner
	// reverts it: the introduced file is swept and the pre-image restored.
	patch1, err := aggregate.NewSkillProposal("sprop_patch1", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: w.rows[key].Digest(), TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{
			{Path: "references/api.md", Content: "api v1"},
			{Path: "references/recreated.md", Content: "automation bytes"},
		}),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("patch proposal: %v", err)
	}
	w.proposals[patch1.ID()] = patch1
	if err := applyStored(ctx, deps, patch1.ID()); err != nil {
		t.Fatalf("patch apply: %v", err)
	}
	if err := Revert(ctx, deps, revertInput(patch1.ID())); err != nil {
		t.Fatalf("revert: %v", err)
	}
	if _, ok := w.support[key]["references/recreated.md"]; ok {
		t.Fatal("the reverted patch's file survived its own revert")
	}
	// The owner recreates the path with their own bytes.
	w.support[key]["references/recreated.md"] = "owner bytes"
	ownerDigest := decideManifestDigest(w.files[key], w.support[key])
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, ownerDigest)
	if err != nil {
		t.Fatalf("owner row: %v", err)
	}
	w.rows[key] = row

	patch2, err := aggregate.NewSkillProposal("sprop_patch2", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area and month",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: ownerDigest, TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{{Path: "scripts/run.sh", Content: "echo run"}}),
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("second patch proposal: %v", err)
	}
	w.proposals[patch2.ID()] = patch2
	if err := applyStored(ctx, deps, patch2.ID()); err != nil {
		t.Fatalf("second patch apply: %v", err)
	}
	got := w.support[key]
	if got["references/recreated.md"] != "owner bytes" {
		t.Fatalf("the owner's file at a reverted path did not survive: %v", got)
	}
	if _, ok := got["references/api.md"]; ok {
		t.Error("the still-recorded file the patch dropped survived the sweep")
	}
	if got["scripts/run.sh"] != "echo run" || len(got) != 2 {
		t.Fatalf("manifest after second patch = %v", got)
	}
}

// A delete takes the whole manifest with it: the file and every supporting
// file leave together, and nothing is left under the skill's name.
func TestDeleteWithManifestFilesLeavesNoOrphans(t *testing.T) {
	w, deps := deleteSetup()
	content := "release-notes\nUse when writing release notes\n## Steps"
	support := map[string]string{
		"references/api.md": "api notes",
		"scripts/run.sh":    "echo run",
		"templates/t.txt":   "template",
	}
	w.files["nusashell/release-notes"] = content
	w.supportMap()["nusashell/release-notes"] = support
	digest := decideManifestDigest(content, support)
	moveRow(t, w, "release-notes", enum.SkillLevelAgent, digest)
	deleteProposal(t, w, "sprop_same", "release-notes")

	if err := DeleteLearned(context.Background(), deps, DeleteInput{Name: "release-notes", Digest: digest, Now: time.Unix(200, 0).UTC()}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	key := "nusashell/release-notes"
	if _, ok := w.files[key]; ok {
		t.Error("the SKILL.md survived the delete")
	}
	if len(w.support[key]) != 0 {
		t.Errorf("supporting files survived the delete: %v", w.support[key])
	}
	if _, ok := w.rows[key]; ok {
		t.Error("the ownership row survived the delete")
	}
}

// The manifest digest is the change's identity: two changes that render the
// same SKILL.md but carry different supporting files are different changes.
func TestManifestDigestMovesWhenOnlyASupportingFileChanges(t *testing.T) {
	w, deps := decideSetup()
	doc := func(content string) repository.SkillDocument {
		return repository.SkillDocument{
			Name: "release-notes", Description: "Use when writing release notes",
			Body:  "## Steps\n1. read the log\n2. group by area",
			Files: evidencedFiles([]valueobject.SkillFile{{Path: "references/api.md", Content: content}}),
		}
	}
	first, err := deps.Writer.WriteManifest(context.Background(), enum.SkillRootNusashell, doc("v1"), nil, "")
	if err != nil {
		t.Fatalf("write v1: %v", err)
	}
	// Same SKILL.md, one supporting file different: the digest must move even
	// though the rendered file is byte-identical.
	rendered1, _, err := deps.Writer.Render(doc("v1"))
	if err != nil {
		t.Fatal(err)
	}
	rendered2, _, err := deps.Writer.Render(doc("v2"))
	if err != nil {
		t.Fatal(err)
	}
	if rendered1 != rendered2 {
		t.Fatal("the fixture must render identical SKILL.md for both manifests")
	}
	second, err := deps.Writer.WriteManifest(context.Background(), enum.SkillRootNusashell, doc("v2"), nil, first.Digest)
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if second.Digest == first.Digest {
		t.Fatal("a supporting-file-only change did not move the manifest digest")
	}
	key := "nusashell/release-notes"
	if w.support[key]["references/api.md"] != "v2" {
		t.Fatalf("supporting file = %q, want v2", w.support[key]["references/api.md"])
	}
}
