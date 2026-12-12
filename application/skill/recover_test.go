package skill

import (
	"context"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// acceptedChange stores a proposal the way an applied change hydrates: the
// manifest it wrote, the pre-image a patch keeps, and the digest the apply
// recorded.
func acceptedChange(t *testing.T, w *decideWorld, id string, in aggregate.SkillProposalInput, previousFile string, previousFiles map[string]string, acceptedDigest string, day int) *aggregate.SkillProposal {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, in, validateTurnAt)
	if err != nil {
		t.Fatalf("proposal %s: %v", id, err)
	}
	if in.Op == enum.SkillProposalPatch {
		if err := p.SetPreviousFile(previousFile); err != nil {
			t.Fatalf("preimage of %s: %v", id, err)
		}
		if err := p.SetPreviousFiles(previousFiles); err != nil {
			t.Fatalf("preimage files of %s: %v", id, err)
		}
	}
	if err := p.AcceptWithDigest("nusashell/"+changedSkill(p)+"/SKILL.md", enum.SkillLevelAgent, validateTurnAt.AddDate(0, 0, day), acceptedDigest); err != nil {
		t.Fatalf("accept %s: %v", id, err)
	}
	w.proposals[p.ID()] = p
	return p
}

func recoverDeps(w *decideWorld) RecoverDeps {
	return RecoverDeps{
		Proposals: decideProposals{w},
		Decisions: decideDecisions{w},
		Ownership: decideOwnership{w},
		Catalog:   decideCatalog{w},
		Writer:    decideWriter{w},
	}
}

// committedFileOf is the SKILL.md the recorded change committed: the writer's
// rendering of its admitted document.
func committedFileOf(t *testing.T, w *decideWorld, p *aggregate.SkillProposal) string {
	t.Helper()
	file, _, err := decideWriter{w}.Render(proposalDocument(p))
	if err != nil {
		t.Fatalf("render committed file: %v", err)
	}
	return file
}

// The startup case: a change is recorded as applied, but the crash landed
// after its supporting files were published and before SKILL.md moved — the
// file still holds the pre-image while references/ keeps the debris. The
// pass removes exactly the change-introduced file, republishes the recorded
// pre-image, and never touches SKILL.md or the owner's own file.
func TestRecoverManifestsRollsBackAnUncommittedWrite(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"
	previous := "release-notes\nUse when writing release notes\n## Steps\n1. old way\n2. older way"
	preimage := map[string]string{"references/old.md": "the pre-image"}

	acceptedChange(t, w, "sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. new way\n2. then check",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: "target", TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{{Path: "references/new.md", Content: "added by the change"}}),
	}, previous, preimage, decideManifestDigest("committed", map[string]string{"references/new.md": "added by the change"}), 1)

	// Crash debris: SKILL.md still the pre-image, the change's supporting
	// file published, the pre-image file still in place, plus an owner file
	// no change ever recorded.
	w.files[key] = previous
	w.support[key] = map[string]string{
		"references/old.md":  "the pre-image",
		"references/new.md":  "added by the change",
		"references/keep.md": "owner notes",
	}

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if w.files[key] != previous {
		t.Errorf("SKILL.md moved during rollback: %q", w.files[key])
	}
	got := w.support[key]
	if _, ok := got["references/new.md"]; ok {
		t.Error("the uncommitted change's file survived the rollback")
	}
	if got["references/old.md"] != "the pre-image" || got["references/keep.md"] != "owner notes" || len(got) != 2 {
		t.Fatalf("manifest after rollback = %v", got)
	}
}

// The committed case: SKILL.md holds the change's bytes but the process died
// before the recorded removals were swept — the dropped pre-image file is
// still on disk. The pass finishes exactly that sweep.
func TestRecoverManifestsFinishesAnUnfinishedSweep(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"

	// The change that produced the pre-image records old.md; the change
	// being healed dropped it and introduced new.md.
	acceptedChange(t, w, "sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files:        evidencedFiles([]valueobject.SkillFile{{Path: "references/old.md", Content: "the pre-image"}}),
	}, "", nil, decideManifestDigest("producer", map[string]string{"references/old.md": "the pre-image"}), 1)

	patch := acceptedChange(t, w, "sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. new way\n2. then check",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: "target", TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{{Path: "references/new.md", Content: "added by the change"}}),
	}, "release-notes\nUse when writing release notes\n## Steps\n1. read the log\n2. group by area", map[string]string{"references/old.md": "the pre-image"},
		decideManifestDigest("committed", map[string]string{"references/new.md": "added by the change"}), 2)

	// What the change committed: its rendered SKILL.md. The crash left the
	// recorded removal unswept — old.md is still on disk beside the new
	// file and an owner file.
	committedFile := committedFileOf(t, w, patch)
	w.files[key] = committedFile
	w.support[key] = map[string]string{
		"references/old.md":  "the pre-image",
		"references/new.md":  "added by the change",
		"references/keep.md": "owner notes",
	}

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if w.files[key] != committedFile {
		t.Error("SKILL.md moved during the sweep heal")
	}
	got := w.support[key]
	if _, ok := got["references/old.md"]; ok {
		t.Error("the recorded removal the crash skipped survived the heal")
	}
	if got["references/new.md"] != "added by the change" || got["references/keep.md"] != "owner notes" || len(got) != 2 {
		t.Fatalf("manifest after heal = %v", got)
	}
}

// SKILL.md that matches neither recorded state is not guessed at: nothing on
// disk moves, and the diagnostic names the skill and both expected digests.
func TestRecoverManifestsLeavesAnUnknownStateUntouched(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"

	p := acceptedChange(t, w, "sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. new way\n2. then check",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: "target", TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{{Path: "references/new.md", Content: "added by the change"}}),
	}, "the preimage bytes", map[string]string{"references/old.md": "old"}, "digest", 1)

	w.files[key] = "release-notes\nUse when writing release notes\n## Steps\n1. hand edited"
	w.support[key] = map[string]string{
		"references/old.md":  "old",
		"references/new.md":  "added by the change",
		"references/keep.md": "owner notes",
	}
	beforeFiles := map[string]string{}
	for p, c := range w.support[key] {
		beforeFiles[p] = c
	}

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %v, want one", diagnostics)
	}
	line := diagnostics[0]
	if !strings.Contains(line, "release-notes") {
		t.Errorf("diagnostic does not name the skill: %q", line)
	}
	for _, sum := range []string{
		valueobject.SkillDigest("the preimage bytes"),
		valueobject.SkillDigest(committedFileOf(t, w, p)),
	} {
		if !strings.Contains(line, sum) {
			t.Errorf("diagnostic %q lacks expected digest %s", line, sum)
		}
	}
	if w.files[key] != "release-notes\nUse when writing release notes\n## Steps\n1. hand edited" {
		t.Error("SKILL.md moved on an unknown state")
	}
	for p, c := range beforeFiles {
		if w.support[key][p] != c {
			t.Errorf("%s changed on an unknown state", p)
		}
	}
	if len(w.support[key]) != len(beforeFiles) {
		t.Errorf("manifest changed on an unknown state: %v", w.support[key])
	}
}

// A skill with no recorded applied change is not this pass's business.
func TestRecoverManifestsSkipsSkillsWithNoRecordedChange(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"
	w.files[key] = "release-notes\nUse when writing release notes\n## Steps"
	w.support[key] = map[string]string{"references/keep.md": "owner notes"}

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if w.support[key]["references/keep.md"] != "owner notes" {
		t.Error("an unrecorded skill was touched")
	}
}

// applyingChange stores a proposal the way a crash mid-apply leaves it: the
// write-ahead mark with its pre-image recorded, the decision never landed.
func applyingChange(t *testing.T, w *decideWorld, id string, in aggregate.SkillProposalInput, previousFile string, previousFiles map[string]string) *aggregate.SkillProposal {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, in, validateTurnAt)
	if err != nil {
		t.Fatalf("proposal %s: %v", id, err)
	}
	if in.Op == enum.SkillProposalPatch || in.Op == enum.SkillProposalMerge {
		if err := p.SetPreviousFile(previousFile); err != nil {
			t.Fatalf("preimage of %s: %v", id, err)
		}
		if err := p.SetPreviousFiles(previousFiles); err != nil {
			t.Fatalf("preimage files of %s: %v", id, err)
		}
	}
	// A merge or delete's write-ahead record carries each source's pre-image
	// the way apply's RecordSourcePreimage left it.
	for _, s := range in.Sources {
		if s.File == "" {
			continue
		}
		if err := p.RecordSourcePreimage(s.Name, s.File, s.Files); err != nil {
			t.Fatalf("source preimage of %s: %v", id, err)
		}
	}
	if err := p.BeginApply(); err != nil {
		t.Fatalf("begin apply %s: %v", id, err)
	}
	w.proposals[p.ID()] = p
	return p
}

// The crash-between-write-and-commit case for a patch: the row is applying,
// SKILL.md still holds the recorded pre-image, and the change's supporting
// file is debris on disk. The pass rolls the write back — the debris goes
// only while its bytes still match the record — republishes the pre-image,
// and returns the row to pending so a later apply can run again.
func TestRecoverManifestsRollsBackAnApplyingPatch(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"
	previous := "release-notes\nUse when writing release notes\n## Steps\n1. old way\n2. older way"
	preimage := map[string]string{"references/old.md": "the pre-image"}

	applyingChange(t, w, "sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. new way\n2. then check",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: "target", TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{
			{Path: "references/new.md", Content: "added by the change"},
			{Path: "references/old.md", Content: "the pre-image"},
		}),
	}, previous, preimage)

	// Crash debris: SKILL.md still the pre-image, the introduced file
	// published, the pre-image file still in place, plus an owner file.
	w.files[key] = previous
	w.support[key] = map[string]string{
		"references/old.md":  "the pre-image",
		"references/new.md":  "added by the change",
		"references/keep.md": "owner notes",
	}

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if w.files[key] != previous {
		t.Errorf("SKILL.md moved during the applying rollback: %q", w.files[key])
	}
	got := w.support[key]
	if _, ok := got["references/new.md"]; ok {
		t.Error("the applying change's file survived the rollback")
	}
	if got["references/old.md"] != "the pre-image" || got["references/keep.md"] != "owner notes" || len(got) != 2 {
		t.Fatalf("manifest after rollback = %v", got)
	}
	stored, err := decideProposals{w}.Get(ctx, "sprop_patch")
	if err != nil {
		t.Fatalf("stored row: %v", err)
	}
	if stored.Status() != enum.SkillProposalPending {
		t.Fatalf("row status = %s, want pending after the rollback", stored.Status())
	}
	if stored.PreviousFile() != "" || stored.PreviousFiles() != nil {
		t.Error("the released row kept its pre-image")
	}
}

// The same crash with the write fully landed: SKILL.md holds the change's
// committed bytes, so the pass finishes what the apply died before — the
// recorded sweep — then commits the decision and the ownership row. The
// proposal ends accepted exactly as if the apply had completed.
func TestRecoverManifestsFinishesAnApplyingPatch(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"
	previous := "release-notes\nUse when writing release notes\n## Steps\n1. old way\n2. older way"
	preimage := map[string]string{"references/old.md": "the pre-image"}
	targetDigest := decideManifestDigest(previous, preimage)

	// The standing record: an accepted change that wrote old.md.
	acceptedChange(t, w, "sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files:        evidencedFiles([]valueobject.SkillFile{{Path: "references/old.md", Content: "the pre-image"}}),
	}, "", nil, decideManifestDigest("producer", map[string]string{"references/old.md": "the pre-image"}), 1)

	patch := applyingChange(t, w, "sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. new way\n2. then check",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: targetDigest, TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{{Path: "references/new.md", Content: "added by the change"}}),
	}, previous, preimage)
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, targetDigest)
	if err != nil {
		t.Fatalf("row: %v", err)
	}
	w.rows[key] = row

	// The write landed — SKILL.md holds the committed bytes — but the
	// recorded removal of old.md was never swept.
	committedFile := committedFileOf(t, w, patch)
	w.files[key] = committedFile
	w.support[key] = map[string]string{
		"references/old.md":  "the pre-image",
		"references/new.md":  "added by the change",
		"references/keep.md": "owner notes",
	}

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if w.files[key] != committedFile {
		t.Error("SKILL.md moved during the finish heal")
	}
	got := w.support[key]
	if _, ok := got["references/old.md"]; ok {
		t.Error("the recorded removal the crash skipped survived the heal")
	}
	if got["references/new.md"] != "added by the change" || got["references/keep.md"] != "owner notes" || len(got) != 2 {
		t.Fatalf("manifest after heal = %v", got)
	}
	stored, err := decideProposals{w}.Get(ctx, "sprop_patch")
	if err != nil {
		t.Fatalf("stored row: %v", err)
	}
	if stored.Status() != enum.SkillProposalAccepted {
		t.Fatalf("row status = %s, want accepted after the finish heal", stored.Status())
	}
	if stored.AcceptedDigest() == "" {
		t.Error("the finished change recorded no accepted digest")
	}
	if w.rows[key].Digest() != stored.AcceptedDigest() {
		t.Errorf("ownership row digest = %s, want the written digest %s", w.rows[key].Digest(), stored.AcceptedDigest())
	}
}

// A create that crashed after its files were published but before SKILL.md
// landed leaves no file at the commit point at all: the pass removes every
// file the change introduced — each only while disk still holds the recorded
// bytes — and returns the row to pending.
func TestRecoverManifestsRollsBackAnApplyingCreate(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"

	applyingChange(t, w, "sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files: evidencedFiles([]valueobject.SkillFile{
			{Path: "references/api.md", Content: "api v1"},
			{Path: "references/extra.md", Content: "extra"},
		}),
	}, "", nil)

	// Crash debris: the supporting files are on disk, SKILL.md never landed,
	// and one of them was already touched — its bytes no longer match the
	// record, so it is the owner's now and must survive.
	w.support[key] = map[string]string{
		"references/api.md":   "api v1",
		"references/extra.md": "owner rewrote this",
	}

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if _, ok := w.files[key]; ok {
		t.Error("SKILL.md appeared during the create rollback")
	}
	got := w.support[key]
	if _, ok := got["references/api.md"]; ok {
		t.Error("the create's recorded file survived the rollback")
	}
	if got["references/extra.md"] != "owner rewrote this" {
		t.Errorf("a file whose bytes moved was swept: %v", got)
	}
	stored, err := decideProposals{w}.Get(ctx, "sprop_create")
	if err != nil {
		t.Fatalf("stored row: %v", err)
	}
	if stored.Status() != enum.SkillProposalPending {
		t.Fatalf("row status = %s, want pending after the rollback", stored.Status())
	}
}

// The create whose write fully landed — SKILL.md holds the committed bytes —
// finishes exactly like the patch: the recorded files are republished, the
// decision commits, and the ownership row appears.
func TestRecoverManifestsFinishesAnApplyingCreate(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"

	create := applyingChange(t, w, "sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files:        evidencedFiles([]valueobject.SkillFile{{Path: "references/api.md", Content: "api v1"}}),
	}, "", nil)

	committedFile := committedFileOf(t, w, create)
	w.files[key] = committedFile
	w.support[key] = map[string]string{"references/api.md": "api v1"}

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if w.files[key] != committedFile {
		t.Error("SKILL.md moved during the create finish")
	}
	if w.support[key]["references/api.md"] != "api v1" {
		t.Errorf("manifest after finish = %v", w.support[key])
	}
	stored, err := decideProposals{w}.Get(ctx, "sprop_create")
	if err != nil {
		t.Fatalf("stored row: %v", err)
	}
	if stored.Status() != enum.SkillProposalAccepted {
		t.Fatalf("row status = %s, want accepted after the finish heal", stored.Status())
	}
	if w.rows[key] == nil || w.rows[key].Digest() != stored.AcceptedDigest() {
		t.Errorf("ownership row = %v, want the written digest", w.rows[key])
	}
}

// An applying row whose SKILL.md matches neither recorded state is reported
// and left exactly as found: the row stays applying, the files stay put.
func TestRecoverManifestsReportsAnApplyingRowItCannotSettle(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	key := "nusashell/release-notes"
	previous := "release-notes\nUse when writing release notes\n## Steps\n1. old way"
	preimage := map[string]string{"references/old.md": "the pre-image"}

	applyingChange(t, w, "sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. new way\n2. then check",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "release-notes", TargetDigest: "target", TargetLevel: enum.SkillLevelAgent,
		Files: evidencedFiles([]valueobject.SkillFile{{Path: "references/new.md", Content: "added by the change"}}),
	}, previous, preimage)

	w.files[key] = "release-notes\nUse when writing release notes\n## Steps\n1. hand edited"
	w.support[key] = map[string]string{
		"references/old.md":  "the pre-image",
		"references/new.md":  "added by the change",
		"references/keep.md": "owner notes",
	}

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics = %v, want one", diagnostics)
	}
	if !strings.Contains(diagnostics[0], "release-notes") {
		t.Errorf("diagnostic does not name the skill: %q", diagnostics[0])
	}
	if w.files[key] != "release-notes\nUse when writing release notes\n## Steps\n1. hand edited" {
		t.Error("SKILL.md moved on an unsettleable applying row")
	}
	if len(w.support[key]) != 3 {
		t.Errorf("manifest changed on an unsettleable applying row: %v", w.support[key])
	}
	stored, err := decideProposals{w}.Get(ctx, "sprop_patch")
	if err != nil {
		t.Fatalf("stored row: %v", err)
	}
	if stored.Status() != enum.SkillProposalApplying {
		t.Fatalf("row status = %s, want applying left in place", stored.Status())
	}
}

// An interrupted merge whose survivor's write landed but whose sources were
// never archived: SKILL.md holds the committed bytes, the sources are still
// live, and the rows still describe them. The pass archives each source at
// its admitted digest, finishes the survivor's sweep, and commits the
// decision — the merge ends exactly as if the apply had completed.
func TestRecoverManifestsFinishesAnApplyingMerge(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	survivorDigest := decideLearnedSkill(w, "release-notes", "Use when writing release notes",
		"## Steps\n1. read the log\n2. group by area", map[string]string{"references/old.md": "survivor notes"})
	sourceDigest := decideLearnedSkill(w, "release-digest", "Use when writing the weekly release digest",
		"## Coverage\nDigests cover merged changes.\n\n## Layout\nOne line per change.\n\n## Verify\nEvery change listed once.\n\n## Verified\n- the owner approved the layout.",
		map[string]string{"references/digest.md": "digest notes"})
	survPreimage := w.files["nusashell/release-notes"]
	survSupport := map[string]string{}
	for k, v := range w.support["nusashell/release-notes"] {
		survSupport[k] = v
	}
	srcPreimage := w.files["nusashell/release-digest"]
	srcSupport := map[string]string{}
	for k, v := range w.support["nusashell/release-digest"] {
		srcSupport[k] = v
	}

	merge := applyingChange(t, w, "sprop_merge", aggregate.SkillProposalInput{
		Op: enum.SkillProposalMerge, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes and the weekly digest",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "release-notes",
		EvidenceKind: enum.SkillEvidenceRead,
		Reason:       "the sources are the same class as a live skill",
		TargetName:   "release-notes", TargetDigest: survivorDigest, TargetLevel: enum.SkillLevelAgent,
		Sources: []aggregate.SkillProposalSource{
			{Name: "release-digest", Digest: sourceDigest, Path: "nusashell/release-digest/SKILL.md", File: srcPreimage, Files: srcSupport},
		},
	}, survPreimage, survSupport)

	// The survivor's write landed; the source archive never ran.
	w.files["nusashell/release-notes"] = committedFileOf(t, w, merge)

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if _, ok := w.files["nusashell/release-digest"]; ok {
		t.Error("the merge's source survived the finish heal")
	}
	if w.rows["nusashell/release-digest"] != nil {
		t.Error("the merge's source row survived the finish heal")
	}
	stored, err := decideProposals{w}.Get(ctx, "sprop_merge")
	if err != nil {
		t.Fatalf("stored row: %v", err)
	}
	if stored.Status() != enum.SkillProposalAccepted {
		t.Fatalf("row status = %s, want accepted after the finish heal", stored.Status())
	}
	if w.rows["nusashell/release-notes"] == nil || w.rows["nusashell/release-notes"].Digest() != stored.AcceptedDigest() {
		t.Errorf("the survivor's row does not carry the written digest: %+v", w.rows["nusashell/release-notes"])
	}
}

// The same crash before the survivor's write committed: SKILL.md still holds
// the recorded pre-image, so the pass rolls back — the sources were never
// touched — and the row returns to pending with its pre-images cleared.
func TestRecoverManifestsRollsBackAnApplyingMerge(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	survivorDigest := decideLearnedSkill(w, "release-notes", "Use when writing release notes",
		"## Steps\n1. read the log\n2. group by area", map[string]string{"references/old.md": "survivor notes"})
	sourceDigest := decideLearnedSkill(w, "release-digest", "Use when writing the weekly release digest",
		"## Coverage\nDigests cover merged changes.\n\n## Layout\nOne line per change.\n\n## Verify\nEvery change listed once.\n\n## Verified\n- the owner approved the layout.",
		map[string]string{"references/digest.md": "digest notes"})
	survPreimage := w.files["nusashell/release-notes"]
	survSupport := map[string]string{}
	for k, v := range w.support["nusashell/release-notes"] {
		survSupport[k] = v
	}
	srcPreimage := w.files["nusashell/release-digest"]
	srcSupport := map[string]string{}
	for k, v := range w.support["nusashell/release-digest"] {
		srcSupport[k] = v
	}

	applyingChange(t, w, "sprop_merge", aggregate.SkillProposalInput{
		Op: enum.SkillProposalMerge, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes and the weekly digest",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "release-notes",
		EvidenceKind: enum.SkillEvidenceRead,
		Reason:       "the sources are the same class as a live skill",
		TargetName:   "release-notes", TargetDigest: survivorDigest, TargetLevel: enum.SkillLevelAgent,
		Sources: []aggregate.SkillProposalSource{
			{Name: "release-digest", Digest: sourceDigest, Path: "nusashell/release-digest/SKILL.md", File: srcPreimage, Files: srcSupport},
		},
	}, survPreimage, survSupport)

	// The write never landed: SKILL.md still holds the pre-image.
	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if w.files["nusashell/release-digest"] != srcPreimage {
		t.Error("the rollback touched a merge source that was never written")
	}
	if w.rows["nusashell/release-digest"] == nil {
		t.Error("the rollback dropped a merge source's ownership row")
	}
	stored, err := decideProposals{w}.Get(ctx, "sprop_merge")
	if err != nil {
		t.Fatalf("stored row: %v", err)
	}
	if stored.Status() != enum.SkillProposalPending {
		t.Fatalf("row status = %s, want pending after the rollback", stored.Status())
	}
	if stored.PreviousFile() != "" {
		t.Error("the released row kept its survivor pre-image")
	}
	if len(stored.Sources()) != 1 || stored.Sources()[0].File != "" {
		t.Errorf("the released row kept a source pre-image: %+v", stored.Sources())
	}
}

// An interrupted delete whose quarantine never ran — the skill still reads
// exactly as the delete found it — returns to pending with nothing else
// owed; the next apply can run again.
func TestRecoverManifestsRollsBackAnApplyingDelete(t *testing.T) {
	w, _ := decideSetup()
	ctx := context.Background()
	staleDigest := decideLearnedSkill(w, "stale-log", "Use when keeping a running release log",
		"## Steps\n1. append a line.\n2. never verify it.\n\n## Verify\ntrust it.\n\n## Verified\n- written once.",
		map[string]string{"references/old.md": "stale notes"})
	preimage := w.files["nusashell/stale-log"]
	preimageFiles := map[string]string{}
	for k, v := range w.support["nusashell/stale-log"] {
		preimageFiles[k] = v
	}

	applyingChange(t, w, "sprop_delete", aggregate.SkillProposalInput{
		Op: enum.SkillProposalDelete, Kind: enum.SkillKindMethod,
		Name: "stale-log", Description: "Use when keeping a running release log",
		Evidence:     "stale-log",
		EvidenceKind: enum.SkillEvidenceRead,
		Reason:       "stale procedure — the steps were falsified",
		TargetName:   "stale-log", TargetDigest: staleDigest, TargetLevel: enum.SkillLevelAgent,
		Sources: []aggregate.SkillProposalSource{
			{Name: "stale-log", Digest: staleDigest, Path: "nusashell/stale-log/SKILL.md", File: preimage, Files: preimageFiles},
		},
	}, "", nil)

	diagnostics, err := RecoverManifests(ctx, recoverDeps(w))
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 0 {
		t.Fatalf("diagnostics = %v, want none", diagnostics)
	}
	if w.files["nusashell/stale-log"] != preimage {
		t.Error("the rollback moved the delete's target")
	}
	stored, err := decideProposals{w}.Get(ctx, "sprop_delete")
	if err != nil {
		t.Fatalf("stored row: %v", err)
	}
	if stored.Status() != enum.SkillProposalPending {
		t.Fatalf("row status = %s, want pending after the rollback", stored.Status())
	}
	if len(stored.Sources()) != 1 || stored.Sources()[0].File != "" {
		t.Errorf("the released row kept the delete's pre-image: %+v", stored.Sources())
	}
}
