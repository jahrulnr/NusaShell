package reposkill

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func forgetRetirement(t *testing.T) *aggregate.SkillProposalRetirement {
	t.Helper()
	retirement, err := aggregate.NewSkillProposalRetirement("the skill's file was deleted", sqlNow)
	if err != nil {
		t.Fatal(err)
	}
	return retirement
}

func forget(t *testing.T, d *Deletions) []string {
	t.Helper()
	names, err := d.ForgetMissing(context.Background(), forgetRetirement(t))
	if err != nil {
		t.Fatalf("forget: %v", err)
	}
	return names
}

func ownershipGone(t *testing.T, f *resetFixture, name string) bool {
	t.Helper()
	_, err := NewOwnership(f.db).Get(context.Background(), enum.SkillRootNusashell, name)
	return sqlStatus(err) == 404
}

func proposalStatus(t *testing.T, f *resetFixture, id string) *aggregate.SkillProposal {
	t.Helper()
	p, err := NewProposals(f.db).Get(context.Background(), id)
	if err != nil {
		t.Fatalf("proposal %s: %v", id, err)
	}
	return p
}

// A row whose file still reads as a skill is not the forget's business.
func TestForgetMissingKeepsARowWhoseFileReads(t *testing.T) {
	f, d := resetWorld(t)
	f.learned(t, "alpha")
	f.ownership(t, "alpha")
	names := forget(t, d)
	if len(names) != 0 {
		t.Fatalf("dropped %v, want nothing — the file reads", names)
	}
	if ownershipGone(t, f, "alpha") {
		t.Fatal("the kept row was dropped")
	}
}

// The case the forget exists for: the folder was removed straight from disk,
// the row stayed, and the page could neither show the skill nor reuse the
// name. The row goes, the name comes back, and the name's open proposals
// retire with it — decided history stays.
func TestForgetMissingDropsARowWhoseDirectoryIsGone(t *testing.T) {
	f, d := resetWorld(t)
	// The accepted proposal commits the ownership row it leaves behind.
	f.proposal(t, "sprop_done", "ghost", "accepted")
	f.proposal(t, "sprop_pending", "ghost", "pending")
	f.proposal(t, "sprop_other", "other-skill", "pending")

	names := forget(t, d)
	if !slices.Equal(names, []string{"ghost"}) {
		t.Fatalf("dropped %v, want [ghost]", names)
	}
	if !ownershipGone(t, f, "ghost") {
		t.Fatal("the orphan row survived")
	}
	pending := proposalStatus(t, f, "sprop_pending")
	if pending.Status() != enum.SkillProposalDismissed || pending.DismissReason() != "superseded: the skill's file was deleted" {
		t.Fatalf("pending proposal = %s %q, want dismissed with the retirement reason", pending.Status(), pending.DismissReason())
	}
	accepted := proposalStatus(t, f, "sprop_done")
	if accepted.Status() != enum.SkillProposalAccepted || accepted.DismissReason() != "" {
		t.Fatalf("accepted proposal = %s %q, want unchanged", accepted.Status(), accepted.DismissReason())
	}
	if other := proposalStatus(t, f, "sprop_other"); other.Status() != enum.SkillProposalPending {
		t.Fatalf("another name's proposal = %s, want pending", other.Status())
	}
}

// A directory that still stands but lost its SKILL.md is just as gone: the
// name is free again.
func TestForgetMissingDropsADirectoryWithNoSkillFile(t *testing.T) {
	f, d := resetWorld(t)
	f.ownership(t, "husk")
	if err := os.MkdirAll(filepath.Join(f.nusashell, "husk", "references"), 0755); err != nil {
		t.Fatal(err)
	}
	names := forget(t, d)
	if !slices.Equal(names, []string{"husk"}) {
		t.Fatalf("dropped %v, want [husk]", names)
	}
	if !ownershipGone(t, f, "husk") {
		t.Fatal("the husk's row survived")
	}
}

// A SKILL.md that exists but does not parse is a broken file, not a deleted
// one: the row stays and the page's diagnostic keeps naming it.
func TestForgetMissingKeepsABrokenFile(t *testing.T) {
	f, d := resetWorld(t)
	f.ownership(t, "broken")
	writeSkill(t, f.nusashell, "broken", "---\nname: broken\n---\nbody")
	names := forget(t, d)
	if len(names) != 0 {
		t.Fatalf("dropped %v, want nothing — the file is present", names)
	}
	if ownershipGone(t, f, "broken") {
		t.Fatal("a present-but-broken file's row was dropped")
	}
}

// A name an interrupted delete still hides is not forgotten: the quarantine
// marker means recovery, not housekeeping, owns it.
func TestForgetMissingKeepsANameAnInterruptedDeleteHides(t *testing.T) {
	f, d := resetWorld(t)
	f.ownership(t, "hidden")
	dir := filepath.Join(f.nusashell, "hidden")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, deleteMark), []byte("hidden bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	names := forget(t, d)
	if len(names) != 0 {
		t.Fatalf("dropped %v, want nothing — the delete quarantine stands", names)
	}
	if ownershipGone(t, f, "hidden") {
		t.Fatal("a quarantined name's row was dropped")
	}
}

// A renamed directory is not a deleted skill: the folder moved but its
// frontmatter still declares the name, so the row stays.
func TestForgetMissingKeepsARenamedDirectory(t *testing.T) {
	f, d := resetWorld(t)
	f.ownership(t, "a")
	writeSkill(t, f.nusashell, "b", "---\nname: a\ndescription: still a\n---\nbody")
	names := forget(t, d)
	if len(names) != 0 {
		t.Fatalf("dropped %v, want nothing — the renamed folder still declares the name", names)
	}
	if ownershipGone(t, f, "a") {
		t.Fatal("a renamed skill's row was dropped")
	}
}

// No learned root at all means nothing to judge rows against: the forget
// drops nothing rather than emptying the table.
func TestForgetMissingWithNoLearnedRootDropsNothing(t *testing.T) {
	f, d := resetWorld(t)
	f.ownership(t, "ghost")
	if err := os.RemoveAll(f.nusashell); err != nil {
		t.Fatal(err)
	}
	names := forget(t, d)
	if len(names) != 0 {
		t.Fatalf("dropped %v, want nothing — the root itself is gone", names)
	}
	if ownershipGone(t, f, "ghost") {
		t.Fatal("a missing root emptied the ownership table")
	}
}

// An applying merge still needs every source's ownership row for its
// pre-image and its commit check, so the forget waits for it to settle
// rather than orphaning the write mid-apply.
func TestForgetMissingWaitsOutAnApplyingMerge(t *testing.T) {
	f, d := resetWorld(t)
	f.ownership(t, "ghost")
	f.proposal(t, "sprop_pending", "ghost", "pending")
	p := sqlProposal(t, "sprop_merge", "survivor")
	if err := NewProposals(f.db).Add(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(context.Background(),
		`UPDATE skill_proposals SET op = ?, status = ? WHERE id = ?`,
		string(enum.SkillProposalMerge), string(enum.SkillProposalApplying), p.ID()); err != nil {
		t.Fatal(err)
	}
	names := forget(t, d)
	if len(names) != 0 {
		t.Fatalf("dropped %v, want nothing while a merge applies", names)
	}
	if ownershipGone(t, f, "ghost") {
		t.Fatal("a row was dropped beside an applying merge")
	}
	if got := proposalStatus(t, f, "sprop_pending"); got.Status() != enum.SkillProposalPending {
		t.Fatalf("the pending proposal = %s, want untouched", got.Status())
	}
}
