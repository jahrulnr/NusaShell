package skill

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// decideDeletions is the store decision double: it keeps the conditional-row
// rule and removes the file through the same writer double the real adapter
// coordinates with.
type decideDeletions struct{ w *decideWorld }

func (d decideDeletions) DeleteLearned(ctx context.Context, row *aggregate.SkillOwnership, retirement *aggregate.SkillProposalRetirement, expectDigest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key := string(row.Root()) + "/" + row.Name()
	cur, ok := d.w.rows[key]
	if !ok {
		return apperror.NewNotFoundError("row", nil)
	}
	if cur.Digest() != row.Digest() || cur.Level() != row.Level() {
		return apperror.New(409, "the ownership row moved since it was read", nil)
	}
	prepared, err := (decideWriter{d.w}).PrepareDelete(ctx, row.Root(), row.Name(), expectDigest)
	if err != nil {
		return err
	}
	if err := prepared.Finish(ctx); err != nil {
		return err
	}
	d.w.writeOrder("delete-commit")
	delete(d.w.rows, key)
	for id, p := range d.w.proposals {
		if p.Name() == row.Name() && p.Status() == enum.SkillProposalPending {
			if err := p.Supersede(strings.TrimPrefix(retirement.Reason(), aggregate.SupersededReasonPrefix), retirement.DecidedAt()); err != nil {
				return err
			}
			d.w.proposals[id] = p
		}
	}
	return nil
}

func deleteSetup() (*decideWorld, DeleteDeps) {
	w := &decideWorld{
		proposals: map[string]*aggregate.SkillProposal{},
		rows:      map[string]*aggregate.SkillOwnership{},
		files:     map[string]string{},
	}
	return w, DeleteDeps{
		Catalog: decideCatalog{w}, Ownership: decideOwnership{w},
		Deletions: decideDeletions{w},
	}
}

func deleteProposal(t *testing.T, w *decideWorld, id, name string) {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod, Name: name,
		Description: "Use when deleting " + name, Body: "## One\n1. read\n## Two\n2. write",
		Evidence: "owner asked twice", EvidenceKind: enum.SkillEvidenceQuote, Reason: "repeated work",
	}, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	w.proposals[id] = p
}

func TestDeleteLearnedRemovesTheFileRowAndPendingProposals(t *testing.T) {
	w, deps := deleteSetup()
	content := "release-notes\nUse when writing release notes\n## Steps"
	w.files["nusashell/release-notes"] = content
	digest := skillDigestString(content)
	// The row still carries the digest the loop was authorized over; the owner
	// edited the file afterwards, so it does not equal the page's file digest.
	moveRow(t, w, "release-notes", enum.SkillLevelAgent, "loop-written-digest")
	deleteProposal(t, w, "sprop_same", "release-notes")
	deleteProposal(t, w, "sprop_other", "other-skill")

	now := time.Unix(200, 0).UTC()
	if err := DeleteLearned(context.Background(), deps, DeleteInput{Name: "release-notes", Digest: digest, Now: now}); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := w.files["nusashell/release-notes"]; ok {
		t.Fatal("the learned file survived")
	}
	if _, ok := w.rows["nusashell/release-notes"]; ok {
		t.Fatal("the ownership row survived")
	}
	got := w.proposals["sprop_same"]
	if got.Status() != enum.SkillProposalDismissed || !strings.HasPrefix(got.DismissReason(), aggregate.SupersededReasonPrefix) || !got.DecidedAt().Equal(now) {
		t.Fatalf("retired proposal = status %s reason %q at %s", got.Status(), got.DismissReason(), got.DecidedAt())
	}
	if w.proposals["sprop_other"].Status() != enum.SkillProposalPending {
		t.Fatal("another skill's pending proposal was retired")
	}
	if len(w.calls) != 2 || w.calls[0] != "delete" || w.calls[1] != "delete-commit" {
		t.Fatalf("call order = %v, want the file removal before the store commit", w.calls)
	}
}

func TestDeleteLearnedPreconditionsRunBeforeAnyWrite(t *testing.T) {
	w, deps := deleteSetup()
	content := "release-notes\nUse when writing release notes\n## Steps"
	w.files["nusashell/release-notes"] = content
	digest := skillDigestString(content)
	moveRow(t, w, "release-notes", enum.SkillLevelAgent, digest)
	deleteProposal(t, w, "sprop_same", "release-notes")

	err := DeleteLearned(context.Background(), deps, DeleteInput{Name: "release-notes", Digest: "stale"})
	if apperror.As(err).StatusCode() != 409 || !strings.Contains(err.Error(), "moved since you read it") || strings.Contains(err.Error(), "dismiss") {
		t.Fatalf("stale digest = %v, want the delete-specific 409", err)
	}
	if len(w.files) != 1 || len(w.rows) != 1 || w.proposals["sprop_same"].Status() != enum.SkillProposalPending {
		t.Fatalf("a stale digest wrote something: files %v rows %v proposal %s", w.files, w.rows, w.proposals["sprop_same"].Status())
	}

	w.catalog = []repository.Skill{moveEntry("builtin-one", "builtin", "builtin-digest")}
	err = DeleteLearned(context.Background(), deps, DeleteInput{Name: "builtin-one", Digest: "builtin-digest"})
	if apperror.As(err).StatusCode() != 400 || !strings.Contains(err.Error(), "builtin") {
		t.Fatalf("builtin delete = %v, want a 400 that names builtin", err)
	}

	delete(w.rows, "nusashell/release-notes")
	for _, witness := range []string{digest, "stale"} {
		err = DeleteLearned(context.Background(), deps, DeleteInput{Name: "release-notes", Digest: witness})
		if apperror.As(err).StatusCode() != 404 || !strings.Contains(err.Error(), "no learned ownership row") {
			t.Fatalf("missing row with digest %q = %v, want the terminal 404 before any 409", witness, err)
		}
	}
	if len(w.files) != 1 {
		t.Fatal("the missing-row refusal removed the file")
	}
}

func TestListDecisionsProjectsRowsNewestFirstAndValidatesLimit(t *testing.T) {
	w := &decideWorld{proposals: map[string]*aggregate.SkillProposal{}, rows: map[string]*aggregate.SkillOwnership{}, files: map[string]string{}}
	mk := func(id string, created, decided time.Time, accept bool) {
		p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
			Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod, Name: "release-notes",
			Description: "Use when writing release notes", Body: "## One\n1. read\n## Two\n2. write", Evidence: "owner asked twice",
			EvidenceKind: enum.SkillEvidenceQuote, Reason: "drift", TargetName: "release-notes", TargetDigest: "d", TargetLevel: enum.SkillLevelAgent,
		}, created)
		if err != nil {
			t.Fatal(err)
		}
		if accept {
			if err := p.Accept("/x/SKILL.md", enum.SkillLevelAgent, decided); err != nil {
				t.Fatal(err)
			}
		} else if err := p.Dismiss("not useful", decided, true); err != nil {
			t.Fatal(err)
		}
		w.proposals[id] = p
	}
	mk("sprop_old", time.Unix(10, 0).UTC(), time.Unix(50, 0).UTC(), true)
	mk("sprop_new", time.Unix(20, 0).UTC(), time.Unix(60, 0).UTC(), false)
	rows, err := ListDecisions(context.Background(), decideProposals{w}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != "sprop_new" || rows[1].ID != "sprop_old" {
		t.Fatalf("rows = %+v, want newest decision first", rows)
	}
	if rows[0].Decision != "dismissed" || rows[0].Reason != "not useful" || rows[0].Level != "" || rows[0].Target != "release-notes" {
		t.Fatalf("dismissed projection = %+v", rows[0])
	}
	if rows[1].Decision != "accepted" || rows[1].Level != "agent" || rows[1].Reason != "" {
		t.Fatalf("accepted projection = %+v", rows[1])
	}
	for _, limit := range []int{0, 201} {
		if _, err := ListDecisions(context.Background(), decideProposals{w}, limit); apperror.As(err).StatusCode() != 400 {
			t.Fatalf("limit %d = %v, want 400", limit, err)
		}
	}
}
