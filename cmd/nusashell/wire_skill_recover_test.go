package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// wireFileEvidence is the citation a references/ file carries through the
// real apply path — the write boundary refuses one without it.
func wireFileEvidence() *valueobject.SkillFileEvidence {
	return &valueobject.SkillFileEvidence{Kind: "quote", Quote: "write it like the last one"}
}

// The startup wiring test: real database, real catalog, real proposals —
// the same repositories wire.go hands RecoverManifests. A recorded applied
// change whose SKILL.md still holds the pre-image while references/ keeps
// crash debris is rolled back to the recorded state; a skill whose SKILL.md
// matches no recorded state is reported and left alone.
func TestStartupManifestRecoveryHealsRecordedChanges(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(tmp, "test.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	home := filepath.Join(tmp, "home")
	learned := filepath.Join(tmp, "nusashell")
	builtin := filepath.Join(tmp, "builtin")
	for _, dir := range []string{home, learned, builtin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	catalog := reposkill.NewLocal(home, learned, builtin, nil)
	proposals := reposkill.NewProposals(db)
	decisions := reposkill.NewDecisions(db)
	ownership := reposkill.NewOwnership(db)
	deps := appskill.ApplyDeps{
		Proposals: proposals, Decisions: decisions, Ownership: ownership,
		Catalog: catalog, Writer: catalog, Budget: 1 << 20,
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	apply := func(p *aggregate.SkillProposal, at time.Time) {
		t.Helper()
		if err := proposals.Add(ctx, p); err != nil {
			t.Fatalf("add %s: %v", p.ID(), err)
		}
		stored, err := proposals.Get(ctx, p.ID())
		if err != nil {
			t.Fatal(err)
		}
		if err := appskill.Apply(ctx, deps, stored, "", at); err != nil {
			t.Fatalf("apply %s: %v", p.ID(), err)
		}
	}
	proposal := func(id string, in aggregate.SkillProposalInput) *aggregate.SkillProposal {
		t.Helper()
		p, err := aggregate.NewSkillProposal(id, in, t0)
		if err != nil {
			t.Fatalf("proposal %s: %v", id, err)
		}
		doc := drepo.SkillDocument{Name: p.Name(), Description: p.Description(), Body: p.Body(), Files: p.Files()}
		digest, err := catalog.DigestManifest(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetFileState(digest); err != nil {
			t.Fatal(err)
		}
		return p
	}
	skillIn := func(op enum.SkillProposalOp, name, body string, files []valueobject.SkillFile, target string, targetDigest string) aggregate.SkillProposalInput {
		in := aggregate.SkillProposalInput{
			Op: op, Kind: enum.SkillKindMethod,
			Name: name, Description: "Use when writing " + name,
			Body: body, Evidence: "write it like the last one", EvidenceKind: enum.SkillEvidenceQuote,
			Files: files,
		}
		if op == enum.SkillProposalPatch {
			in.TargetName, in.TargetDigest, in.TargetLevel = name, targetDigest, enum.SkillLevelAgent
		}
		return in
	}

	// release-notes: created, then patched — both applied for real.
	apply(proposal("sprop_create", skillIn(enum.SkillProposalCreate, "release-notes",
		"## Steps\n1. read the log\n2. group by area\n\n## Verified\n- verified against the turn",
		[]valueobject.SkillFile{{Path: "references/old.md", Content: "the pre-image", Evidence: wireFileEvidence()}}, "", "")), t0)
	row, err := ownership.Get(ctx, enum.SkillRootNusashell, "release-notes")
	if err != nil {
		t.Fatal(err)
	}
	patchBody := "## Steps\n1. new way\n2. then check\n\n## Verified\n- verified against the turn"
	apply(proposal("sprop_patch", skillIn(enum.SkillProposalPatch, "release-notes", patchBody,
		[]valueobject.SkillFile{{Path: "references/new.md", Content: "added by the change", Evidence: wireFileEvidence()}}, "", row.Digest())), t0.Add(time.Hour))

	// mystery-skill: created and patched the same way, then its SKILL.md is
	// hand-edited — the state no record describes.
	apply(proposal("sprop_mcreate", skillIn(enum.SkillProposalCreate, "mystery-skill",
		"## Steps\n1. first\n2. second\n\n## Verified\n- verified against the turn",
		[]valueobject.SkillFile{{Path: "references/old.md", Content: "old", Evidence: wireFileEvidence()}}, "", "")), t0.Add(2*time.Hour))
	mrow, err := ownership.Get(ctx, enum.SkillRootNusashell, "mystery-skill")
	if err != nil {
		t.Fatal(err)
	}
	apply(proposal("sprop_mpatch", skillIn(enum.SkillProposalPatch, "mystery-skill",
		"## Steps\n1. changed\n2. again\n\n## Verified\n- verified against the turn",
		[]valueobject.SkillFile{{Path: "references/new.md", Content: "new", Evidence: wireFileEvidence()}}, "", mrow.Digest())), t0.Add(3*time.Hour))

	// The crash: the patch's supporting files were published and its
	// recorded removals never swept, but SKILL.md still holds the pre-image.
	dir := filepath.Join(learned, "release-notes")
	stored, err := proposals.Get(ctx, "sprop_patch")
	if err != nil {
		t.Fatal(err)
	}
	preimage := stored.PreviousFile()
	if preimage == "" {
		t.Fatal("the applied patch recorded no pre-image")
	}
	write := func(rel, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("SKILL.md", preimage)
	write("references/old.md", "the pre-image")
	write("references/new.md", "added by the change")
	write("references/keep.md", "owner notes")

	// The hand edit that makes mystery-skill unknown.
	mdir := filepath.Join(learned, "mystery-skill")
	if err := os.WriteFile(filepath.Join(mdir, "SKILL.md"), []byte("mystery-skill\nUse when writing mystery-skill\n## Steps\n1. hand edited\n2. by owner"), 0o644); err != nil {
		t.Fatal(err)
	}
	mdirSupport := map[string]string{}
	entries, err := os.ReadDir(filepath.Join(mdir, "references"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(mdir, "references", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		mdirSupport["references/"+e.Name()] = string(raw)
	}

	// Exactly the call wire.go makes at startup.
	diagnostics, err := appskill.RecoverManifests(ctx, appskill.RecoverDeps{
		Proposals: proposals,
		Catalog:   catalog,
		Writer:    catalog,
	})
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if len(diagnostics) != 1 || !strings.Contains(diagnostics[0], "mystery-skill") {
		t.Fatalf("diagnostics = %v, want one naming mystery-skill", diagnostics)
	}

	// release-notes rolled back to its recorded pre-image: the
	// change-introduced file is gone, the pre-image file and the owner file
	// stay, and SKILL.md never moved.
	got, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != preimage {
		t.Error("SKILL.md moved during the rollback heal")
	}
	for rel, want := range map[string]string{
		"references/old.md":  "the pre-image",
		"references/keep.md": "owner notes",
	} {
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if string(raw) != want {
			t.Errorf("%s = %q, want %q", rel, raw, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "references", "new.md")); !os.IsNotExist(err) {
		t.Error("the uncommitted change's file survived the rollback")
	}

	// mystery-skill: nothing touched — SKILL.md is the hand edit, every
	// supporting file is byte-identical.
	mraw, err := os.ReadFile(filepath.Join(mdir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mraw), "hand edited") {
		t.Error("the unknown skill's SKILL.md was touched")
	}
	for rel, want := range mdirSupport {
		raw, err := os.ReadFile(filepath.Join(mdir, rel))
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if string(raw) != want {
			t.Errorf("unknown-state %s changed: %q want %q", rel, raw, want)
		}
	}
}

// The startup case the bug broke: an accepted merge and an accepted delete
// stored by the product itself must hydrate — the recovery pass reads every
// applied change, and before the sources reached the constructor each one
// failed hydration and RecoverManifests returned the error wire.go logs as
// "skill manifest recovery failed". With the rows reading cleanly the pass
// answers nil error, which is the condition that keeps that line out of the
// log.
func TestStartupManifestRecoveryReadsStoredMergeAndDelete(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(tmp, "test.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	home := filepath.Join(tmp, "home")
	learned := filepath.Join(tmp, "nusashell")
	builtin := filepath.Join(tmp, "builtin")
	for _, dir := range []string{home, learned, builtin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	catalog := reposkill.NewLocal(home, learned, builtin, nil)
	proposals := reposkill.NewProposals(db)
	decisions := reposkill.NewDecisions(db)
	ownership := reposkill.NewOwnership(db)
	deps := appskill.ApplyDeps{
		Proposals: proposals, Decisions: decisions, Ownership: ownership,
		Catalog: catalog, Writer: catalog, Budget: 1 << 20,
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	apply := func(p *aggregate.SkillProposal, at time.Time) {
		t.Helper()
		if err := proposals.Add(ctx, p); err != nil {
			t.Fatalf("add %s: %v", p.ID(), err)
		}
		stored, err := proposals.Get(ctx, p.ID())
		if err != nil {
			t.Fatal(err)
		}
		if err := appskill.Apply(ctx, deps, stored, "", at); err != nil {
			t.Fatalf("apply %s: %v", p.ID(), err)
		}
	}
	proposal := func(id string, in aggregate.SkillProposalInput) *aggregate.SkillProposal {
		t.Helper()
		p, err := aggregate.NewSkillProposal(id, in, t0)
		if err != nil {
			t.Fatalf("proposal %s: %v", id, err)
		}
		doc := drepo.SkillDocument{Name: p.Name(), Description: p.Description(), Body: p.Body(), Files: p.Files()}
		digest, err := catalog.DigestManifest(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetFileState(digest); err != nil {
			t.Fatal(err)
		}
		return p
	}
	rowDigest := func(name string) string {
		t.Helper()
		row, err := ownership.Get(ctx, enum.SkillRootNusashell, name)
		if err != nil {
			t.Fatalf("ownership %s: %v", name, err)
		}
		return row.Digest()
	}
	createIn := func(name, body string) aggregate.SkillProposalInput {
		return aggregate.SkillProposalInput{
			Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
			Name: name, Description: "Use when writing " + name,
			Body: body, Evidence: "write it like the last one", EvidenceKind: enum.SkillEvidenceQuote,
		}
	}
	body := "## Steps\n1. read the log\n2. group by area\n\n## Verified\n- verified against the turn"

	// Three learned skills at agent level, applied for real.
	apply(proposal("sprop_rm_a", createIn("merge-a", body)), t0)
	apply(proposal("sprop_rm_b", createIn("merge-b", body)), t0.Add(time.Hour))
	apply(proposal("sprop_rm_d", createIn("delete-me", body)), t0.Add(2*time.Hour))

	// The product's own writes: a merge that keeps merge-a and removes
	// merge-b, then a delete of delete-me — each stored with its sources.
	merge := proposal("sprop_rm_merge", aggregate.SkillProposalInput{
		Op: enum.SkillProposalMerge, Kind: enum.SkillKindMethod,
		Name: "merge-a", Description: "Use when writing merge-a and merge-b notes",
		Body:     body,
		Evidence: "merge-a", EvidenceKind: enum.SkillEvidenceRead,
		Reason:     "the sources are the same class",
		TargetName: "merge-a", TargetDigest: rowDigest("merge-a"), TargetLevel: enum.SkillLevelAgent,
		Sources: []aggregate.SkillProposalSource{
			{Name: "merge-b", Digest: rowDigest("merge-b"), Path: "nusashell/merge-b"},
		},
	})
	apply(merge, t0.Add(3*time.Hour))
	deleteIn := proposal("sprop_rm_delete", aggregate.SkillProposalInput{
		Op: enum.SkillProposalDelete, Kind: enum.SkillKindMethod,
		Name: "delete-me", Description: "Use when writing delete-me",
		Evidence: "delete-me", EvidenceKind: enum.SkillEvidenceRead,
		Reason:     "the procedure is stale",
		TargetName: "delete-me", TargetDigest: rowDigest("delete-me"), TargetLevel: enum.SkillLevelAgent,
		Sources: []aggregate.SkillProposalSource{
			{Name: "delete-me", Digest: rowDigest("delete-me"), Path: "nusashell/delete-me"},
		},
	})
	// rowDigest("delete-me") was read while the skill still stood; the
	// merge did not touch it, so the digest is still the live one.
	apply(deleteIn, t0.Add(4*time.Hour))

	// Exactly the call wire.go makes at startup: nil error is what keeps
	// "skill manifest recovery failed" out of the log.
	diagnostics, err := appskill.RecoverManifests(ctx, appskill.RecoverDeps{
		Proposals: proposals,
		Decisions: decisions,
		Ownership: ownership,
		Catalog:   catalog,
		Writer:    catalog,
	})
	if err != nil {
		t.Fatalf("recover: %v — this is the error wire.go logs as \"skill manifest recovery failed\"", err)
	}
	for _, d := range diagnostics {
		t.Logf("recovery diagnostic: %s", d)
	}
	// merge-b's own accepted create still reads as recorded-but-not-live:
	// the merge removed it, and the recovery pass does not correlate the
	// two. It is a Warn diagnostic, not the failure this test guards.
	if len(diagnostics) != 1 || !strings.Contains(diagnostics[0], "merge-b") {
		t.Fatalf("diagnostics = %v, want only the merged-away source's standing note", diagnostics)
	}
}
