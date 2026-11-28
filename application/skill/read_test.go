package skill

import (
	"context"
	"errors"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

func TestReadUnreadableNamesTheCauseAndReturnsNoFile(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	w.renderErr = errors.New("the renderer stopped")
	got, err := Read(context.Background(), listDeps(deps), p.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Unreadable || got.UnreadableCause != "the renderer stopped" || got.File != "" || got.Digest != "" {
		t.Fatalf("unreadable read = %+v", got)
	}
}

func TestReadBlankFileIsUnreadable(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	w.renderBlank = true
	got, err := Read(context.Background(), listDeps(deps), p.ID(), "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Unreadable || got.File != "" || got.Digest != "" || got.UnreadableCause == "" {
		t.Fatalf("a blank file was returned as the body: %+v", got)
	}
}

func TestReadMissingProposalIsNotFound(t *testing.T) {
	_, deps := decideSetup()
	_, err := Read(context.Background(), listDeps(deps), "sprop_missing", "")
	if apperror.As(err).StatusCode() != 404 {
		t.Fatalf("a missing proposal = %v, want 404", err)
	}
}

func TestDecideWrongDigestStaysPending(t *testing.T) {
	w, deps := decideSetup()
	p := decideProposal(t, enum.SkillProposalCreate)
	w.proposals[p.ID()] = p
	in := acceptInput(p)
	in.Digest = "not-the-file"
	err := Decide(context.Background(), deps, in)
	if apperror.As(err).StatusCode() != 409 || w.proposals[p.ID()].Status() != enum.SkillProposalPending {
		t.Fatalf("wrong digest = %v, status %s", err, w.proposals[p.ID()].Status())
	}
	if len(w.files) != 0 || len(w.calls) != 0 {
		t.Fatalf("a wrong digest wrote or committed: files %v calls %v", w.files, w.calls)
	}
}

func listDeps(deps DecideDeps) ListDeps {
	return ListDeps{
		Catalog: deps.Catalog, Ownership: deps.Ownership, Proposals: deps.Proposals,
		Folders: deps.Folders, Writer: deps.Writer,
	}
}
