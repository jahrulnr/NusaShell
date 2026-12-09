package skill

import (
	"context"
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestReadChangeReturnsTheFileAndThePreviousOne(t *testing.T) {
	w, deps := decideSetup()
	decidePatchWorld(t, w)
	before := w.files["nusashell/release-notes"]
	if err := applyStored(context.Background(), deps, "sprop_test"); err != nil {
		t.Fatal(err)
	}
	got, err := ReadChange(context.Background(), listDeps(deps), "sprop_test", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.File != w.files["nusashell/release-notes"] || got.PreviousFile != before || got.Status != ChangeApplied || !got.Revertable || got.Skill != "release-notes" {
		t.Fatalf("read = %+v", got)
	}
}

func TestReadChangeUnreadableNamesTheCauseAndReturnsNoFile(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	if err := applyStored(context.Background(), deps, p.ID()); err != nil {
		t.Fatal(err)
	}
	w.renderErr = errors.New("the renderer stopped")
	got, err := ReadChange(context.Background(), listDeps(deps), p.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Unreadable || got.UnreadableCause != "the renderer stopped" || got.File != "" {
		t.Fatalf("unreadable read = %+v", got)
	}
}

func TestReadChangeOfAnUnappliedProposalIsNotFound(t *testing.T) {
	w, deps := decideSetup()
	if _, err := ReadChange(context.Background(), listDeps(deps), "sprop_missing", ""); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("a missing change = %v, want 404", err)
	}
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	if _, err := ReadChange(context.Background(), listDeps(deps), p.ID(), ""); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("a pending proposal = %v, want 404", err)
	}
}

func listDeps(deps ApplyDeps) ListDeps {
	return ListDeps{
		Catalog: deps.Catalog, Ownership: deps.Ownership, Proposals: deps.Proposals,
		Folders: deps.Folders, Writer: deps.Writer,
	}
}
