package skill

import (
	"context"
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// forgetFails is the deletions double whose housekeeping read fails: the
// page must answer anyway and keep the orphan's diagnostic.
type forgetFails struct{ err error }

func (forgetFails) DeleteLearned(context.Context, *aggregate.SkillOwnership, *aggregate.SkillProposalRetirement, string) error {
	return nil
}
func (f forgetFails) ForgetMissing(context.Context, *aggregate.SkillProposalRetirement) ([]string, error) {
	return nil, f.err
}

// An ownership row whose file was deleted on disk is forgotten before the
// page joins: no diagnostic names it and the name is free again.
func TestListPageForgetsAnOrphanWhoseFileIsGone(t *testing.T) {
	w, catalog, _, _, deps := listSetup()
	catalog.skills = []repository.Skill{
		{Name: "release-notes", Description: "Use when writing release notes", Source: "nusashell", Path: "/n/release-notes/SKILL.md", Digest: "rd1"},
	}
	w.files["nusashell/release-notes"] = "release-notes\nUse when writing release notes\n## Steps"
	moveRow(t, w, "release-notes", enum.SkillLevelAgent, "rd1")
	moveRow(t, w, "ghost-skill", enum.SkillLevelAgent, "gone")
	deps.Deletions = decideDeletions{w}

	listing, err := ListPage(context.Background(), deps, "", SkillQuery{Limit: 100})
	if err != nil {
		t.Fatalf("list page: %v", err)
	}
	if len(listing.Diagnostics) != 0 {
		t.Fatalf("diagnostics = %q, want none — the forget dropped the orphan", listing.Diagnostics)
	}
	if _, ok := w.rows["nusashell/ghost-skill"]; ok {
		t.Fatal("the orphan row survived the page read")
	}
	if _, ok := w.rows["nusashell/release-notes"]; !ok {
		t.Fatal("the live skill's row was dropped")
	}
}

// Housekeeping is beside the page's own work: when the forget fails, the
// page still answers and the orphan's diagnostic still tells the truth
// about the row that stayed.
func TestListPageAnswersWhenTheForgetFails(t *testing.T) {
	w, catalog, _, _, deps := listSetup()
	catalog.skills = []repository.Skill{
		{Name: "release-notes", Description: "Use when writing release notes", Source: "nusashell", Path: "/n/release-notes/SKILL.md", Digest: "rd1"},
	}
	w.files["nusashell/release-notes"] = "release-notes\nUse when writing release notes\n## Steps"
	moveRow(t, w, "release-notes", enum.SkillLevelAgent, "rd1")
	moveRow(t, w, "ghost-skill", enum.SkillLevelAgent, "gone")
	deps.Deletions = forgetFails{err: errors.New("the store is away")}

	listing, err := ListPage(context.Background(), deps, "", SkillQuery{Limit: 100})
	if err != nil {
		t.Fatalf("list page: %v", err)
	}
	want := `the name "ghost-skill" is still owned by the loop, but its file no longer reads as a skill`
	if len(listing.Diagnostics) != 1 || listing.Diagnostics[0] != want {
		t.Fatalf("diagnostics = %q, want exactly %q", listing.Diagnostics, want)
	}
	if _, ok := w.rows["nusashell/ghost-skill"]; !ok {
		t.Fatal("a failed forget dropped the row anyway")
	}
}

// A manage create over a name whose file was deleted meets no orphan row:
// the forget runs before the catalog is read, so the name is free.
func TestManageCreateOverADeletedFileFindsNoOrphanRow(t *testing.T) {
	w, _ := decideSetup()
	conv := manageRoom(t)
	deps, ctx := manageDepsFor(t, w, conv)
	deps.Deletions = decideDeletions{w}
	moveRow(t, w, "release-notes", enum.SkillLevelAgent, "d-gone")

	res, err := Manage(ctx, deps, ManageInput{
		Action: ManageCreate, Kind: "method", Name: "release-notes",
		Description: "Use when writing release notes",
		Body:        manageBody,
		Evidence:    quoteEvidence(), Reason: "the owner asked for it",
		Now: manageNow(),
	})
	if err != nil {
		t.Fatalf("manage: %v", err)
	}
	if !res.Applied {
		t.Fatalf("result = %+v, want applied — the orphan row must not refuse the create", res)
	}
	if hasRule(res, string(RuleOrphanRow)) {
		t.Error("the orphan-row rule fired after the forget")
	}
}
