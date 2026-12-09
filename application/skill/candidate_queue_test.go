package skill

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// patchProposal is a pending patch of a learned skill, read against digest.
func patchProposal(t *testing.T, id, target, digest string) *aggregate.SkillProposal {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: target, Description: "Use when " + target,
		Body:         "## Steps\n1. Read the log with `journalctl -u app`.\n2. Group the lines by area.\n\n## Verify\n`sort | uniq -c` shows it worked.",
		Reason:       "the owner states this rule explicitly",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   target, TargetDigest: digest, TargetLevel: enum.SkillLevelAgent,
	}, validateTurnAt)
	if err != nil {
		t.Fatalf("proposal %s: %v", id, err)
	}
	return p
}

// openCreate adds a pending create for a name that is neither on disk nor in the
// ownership table: accept can write it.
func openCreate(t *testing.T, w *decideWorld, name string) {
	t.Helper()
	w.proposals["open-"+name] = listProposal(t, "open-"+name, name)
}

// brokenOwnership fails every read of the ownership table, as a store that cannot
// be read does: the list the gate and the page take, and the row the pass takes.
type brokenOwnership struct{ decideOwnership }

func (brokenOwnership) Get(context.Context, enum.SkillRoot, string) (*aggregate.SkillOwnership, error) {
	return nil, apperror.New(500, "the ownership table could not be read", nil)
}

func (brokenOwnership) List(context.Context) ([]*aggregate.SkillOwnership, error) {
	return nil, apperror.New(500, "the ownership table could not be read", nil)
}

// When the ownership table cannot be read the pass cannot tell which leftovers
// are the loop's own, so it fails before the model is asked anything.
func TestUnreadableOwnershipFailsTheLeftoverRetirement(t *testing.T) {
	w, gen := candidatePatchWorld(t, "rd1", "rd1")
	for i := range 3 {
		openCreate(t, w, fmt.Sprintf("fresh-%d", i))
	}
	deps := candidateDeps(w, gen)
	deps.Ownership = brokenOwnership{decideOwnership{w}}
	outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
	if outcome != CandidateUnavailable || gen.calls != 0 {
		t.Fatalf("outcome %s after %d model calls: an unreadable table must fail the pass", outcome, gen.calls)
	}
}

// A pending row is a change an earlier pass admitted and stopped before
// applying. The next pass retires it first — as a retirement, which holds no
// name — and still applies what it judged now.
func TestThePassRetiresLeftoversAndStillApplies(t *testing.T) {
	w, gen := candidatePatchWorld(t, "rd1", "rd1")
	for i := range 3 {
		openCreate(t, w, fmt.Sprintf("fresh-%d", i))
	}
	outcome := Candidate(context.Background(), candidateDeps(w, gen), candidateInput(candidateRoom(t, candidateOwnerLine)))
	if outcome != CandidateApplied || gen.calls != 1 {
		t.Fatalf("outcome %s after %d model calls, want applied after one: nothing waits for the owner", outcome, gen.calls)
	}
	for i := range 3 {
		p := w.proposals[fmt.Sprintf("open-fresh-%d", i)]
		if p.Status() != enum.SkillProposalDismissed || p.DecidedOpen() || p.DismissReason() != aggregate.SupersededReasonPrefix+leftoverCause {
			t.Errorf("leftover %s: %s open=%v %q, want a retirement", p.ID(), p.Status(), p.DecidedOpen(), p.DismissReason())
		}
	}
}

// An apply the world refuses leaves nothing pending: the stored row is retired
// with the refusal, and no file is written.
func TestARefusedApplyIsRetired(t *testing.T) {
	w, gen := &decideWorld{proposals: map[string]*aggregate.SkillProposal{}, rows: map[string]*aggregate.SkillOwnership{}, files: map[string]string{}}, &candidateGen{reply: candidateCreateReply()}
	deps := candidateDeps(w, gen)
	deps.Budget = 10
	outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
	if outcome == CandidateApplied {
		t.Fatal("a change over the catalog budget was applied")
	}
	if len(w.files) != 0 {
		t.Fatalf("a refused apply wrote %v", w.files)
	}
	for _, p := range w.proposals {
		if p.Status() == enum.SkillProposalPending {
			t.Fatalf("a refused apply left %s pending", p.ID())
		}
	}
}

// pendingNamed lists the pending proposals of one name in the fake store.
func pendingNamed(w *decideWorld, name string) []*aggregate.SkillProposal {
	var out []*aggregate.SkillProposal
	for _, p := range w.proposals {
		if p.Status() == enum.SkillProposalPending && p.Name() == name {
			out = append(out, p)
		}
	}
	return out
}

// A pass without its decision store cannot retire what it finds stale, so it does
// not run at all: the model is not asked for a proposal the pass could not store.
func TestAPassWithoutItsDecisionStoreIsUnavailable(t *testing.T) {
	w, gen := candidatePatchWorld(t, "rd1", "rd1")
	deps := candidateDeps(w, gen)
	deps.Decisions = nil
	outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
	if outcome != CandidateUnavailable || gen.calls != 0 {
		t.Fatalf("outcome %s after %d model calls, want unavailable before the model", outcome, gen.calls)
	}
}

// logged points the pass's log at a buffer, so a test can read the reason the
// pass gave for its outcome.
func logged(deps *CandidateDeps) *bytes.Buffer {
	var buf bytes.Buffer
	deps.Log = slog.New(slog.NewTextHandler(&buf, nil))
	return &buf
}

// answeringEdit wraps the model call so the owner's edit lands while the model
// answers. The edit works on a new slice: the pass's snapshot keeps the bytes it
// read, as the real catalog does.
func answeringEdit(w *decideWorld, generate Generator, edit func([]repository.Skill)) Generator {
	return func(ctx context.Context, convID, system, user string) (string, error) {
		edited := append([]repository.Skill(nil), w.catalog...)
		edit(edited)
		w.catalog = edited
		return generate(ctx, convID, system, user)
	}
}

// accept refuses a create over a row that is still there, file or not. The pass
// refuses such a draft itself, and the log names the rule.
func TestACreateOverAnOrphanRowIsRejectedByTheValidator(t *testing.T) {
	w, gen := &decideWorld{proposals: map[string]*aggregate.SkillProposal{}, rows: map[string]*aggregate.SkillOwnership{}, files: map[string]string{}}, &candidateGen{reply: candidateCreateReply()}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "pre-commit-tests", enum.SkillLevelAgent, "rd1")
	if err != nil {
		t.Fatal(err)
	}
	w.rows["nusashell/pre-commit-tests"] = row
	deps := candidateDeps(w, gen)
	buf := logged(&deps)
	outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
	// The draft gets its one repair, and the same answer is refused again.
	if outcome != CandidateRejected || gen.calls != 2 {
		t.Fatalf("outcome %s after %d model calls, want rejected after the one repair", outcome, gen.calls)
	}
	if !strings.Contains(buf.String(), "orphan-row") {
		t.Errorf("the refusal did not name the orphan rule: %s", buf)
	}
	if len(w.proposals) != 0 {
		t.Errorf("a create over an orphan row was stored: %d", len(w.proposals))
	}
}

// The owner edits the target while the model answers. The draft was valid against
// the bytes the model saw, so nothing is refused for its own sake: nothing is
// stored, and the outcome names the move.
func TestATargetMovedWhileTheModelAnswersIsNotStored(t *testing.T) {
	w, gen := candidatePatchWorld(t, "rd1", "rd1")
	deps := candidateDeps(w, gen)
	buf := logged(&deps)
	deps.Generate = answeringEdit(w, gen.generate, func(skills []repository.Skill) { skills[0].Digest = "rd2" })
	outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
	if outcome != CandidateTargetChanged || gen.calls != 1 {
		t.Fatalf("outcome %s after %d model calls, want target-changed after one", outcome, gen.calls)
	}
	if !strings.Contains(buf.String(), "the target changed while the model answered") {
		t.Errorf("the outcome does not name the change: %s", buf)
	}
	if len(w.proposals) != 0 {
		t.Errorf("the store holds %d proposals after a moved target, want none", len(w.proposals))
	}
}

// The control for the move above: with nothing moved between the read and the
// store, the same pass stores its proposal.
func TestAnUnmovedTargetIsAppliedAfterTheReread(t *testing.T) {
	w, gen := candidatePatchWorld(t, "rd1", "rd1")
	deps := candidateDeps(w, gen)
	buf := logged(&deps)
	outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
	if outcome != CandidateApplied {
		t.Fatalf("outcome %s, want applied: nothing moved (%s)", outcome, buf)
	}
	if n := len(pendingNamed(w, "pre-commit-tests")); n != 0 {
		t.Errorf("pending proposals of the name = %d, want none: the change is applied", n)
	}
}

// A create whose name is taken or claimed while the model answers is not stored
// either: the name is no longer free, and the outcome names the move.
func TestACreateNameMovedWhileTheModelAnswersIsNotStored(t *testing.T) {
	for _, tc := range []struct {
		name  string
		why   string
		claim func(t *testing.T, w *decideWorld)
	}{
		{
			name: "taken on disk",
			why:  "the name is live in the nusashell root while the model answered",
			claim: func(t *testing.T, w *decideWorld) {
				w.catalog = append(w.catalog, repository.Skill{
					Name: "pre-commit-tests", Description: "Use when committing code", Source: "nusashell",
					Path: "/n/pre-commit-tests/SKILL.md", Digest: "d1",
				})
			},
		},
		{
			name: "taken in another workspace",
			why:  "the name is live in the workspace root while the model answered",
			claim: func(t *testing.T, w *decideWorld) {
				w.elsewhere = map[string]string{"pre-commit-tests": "workspace"}
			},
		},
		{
			name: "claimed by a row",
			why:  "the name was claimed while the model answered",
			claim: func(t *testing.T, w *decideWorld) {
				row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "pre-commit-tests", enum.SkillLevelAgent, "rd1")
				if err != nil {
					t.Fatal(err)
				}
				w.rows["nusashell/pre-commit-tests"] = row
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, gen := &decideWorld{proposals: map[string]*aggregate.SkillProposal{}, rows: map[string]*aggregate.SkillOwnership{}, files: map[string]string{}}, &candidateGen{reply: candidateCreateReply()}
			deps := candidateDeps(w, gen)
			buf := logged(&deps)
			generate := deps.Generate
			deps.Generate = func(ctx context.Context, convID, system, user string) (string, error) {
				tc.claim(t, w)
				return generate(ctx, convID, system, user)
			}
			outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
			if outcome != CandidateTargetChanged {
				t.Fatalf("outcome %s, want target-changed: the name moved after the draft was read (%s)", outcome, buf)
			}
			if !strings.Contains(buf.String(), tc.why) {
				t.Errorf("the outcome does not name the move: %s", buf)
			}
			if len(w.proposals) != 0 {
				t.Errorf("the store holds %d proposals after a moved name, want none", len(w.proposals))
			}
		})
	}
}

// A create's name must be free in every root. A pending create whose name a
// builtin, global, or workspace skill has taken is not open: the queue does not
// hold for it, and the page labels it stale.
func TestACreateWhoseNameIsLiveInAnotherRootIsNotOpen(t *testing.T) {
	p := listProposal(t, "fresh-idea", "release-notes")
	if !newLearnedState(nil, nil, nil).open(p) {
		t.Fatal("a create whose name is free in every root must be open")
	}
	taken := []repository.Skill{{
		Name: "release-notes", Description: "Use when writing release notes", Source: "builtin",
		Path: "/b/release-notes/SKILL.md", Digest: "bd1",
	}}
	if newLearnedState(taken, nil, nil).open(p) {
		t.Error("a create over a builtin's name is open: the queue would hold for it and the page would not label it stale")
	}
	if newLearnedState(nil, nil, map[string]string{"release-notes": "workspace"}).open(p) {
		t.Error("a create whose name is live only in another workspace is open: accept would refuse it")
	}
}

// The reason a retired proposal is dismissed with names the state the owner would
// find: the root that holds the name, a target that no longer reads as a skill,
// a digest that moved, or a row that no longer describes the file.
func TestTheSupersedeCauseNamesTheState(t *testing.T) {
	rowAt := func(name, digest string, level enum.SkillLevel) *aggregate.SkillOwnership {
		t.Helper()
		o, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, level, digest)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	row := func(name, digest string) *aggregate.SkillOwnership {
		return rowAt(name, digest, enum.SkillLevelAgent)
	}
	learned := func(name, digest string) repository.Skill {
		return repository.Skill{Name: name, Description: "Use when " + name, Source: "nusashell", Path: "/n/" + name + "/SKILL.md", Digest: digest}
	}
	for _, tc := range []struct {
		name   string
		skills []repository.Skill
		rows   []*aggregate.SkillOwnership
		p      *aggregate.SkillProposal
		want   string
	}{
		{
			name:   "a create whose name a builtin holds",
			skills: []repository.Skill{{Name: "release-notes", Description: "Use when writing release notes", Source: "builtin", Path: "/b/release-notes/SKILL.md", Digest: "bd1"}},
			p:      listProposal(t, "c-live", "release-notes"),
			want:   "the name is live in the builtin root since it was proposed",
		},
		{
			name: "a create whose name only its row still claims",
			rows: []*aggregate.SkillOwnership{row("release-notes", "rd1")},
			p:    listProposal(t, "c-row", "release-notes"),
			want: "the name is still owned by the loop, but its file no longer reads as a skill since it was proposed",
		},
		{
			name: "a patch whose target file is gone",
			rows: []*aggregate.SkillOwnership{row("pre-commit-tests", "rd1")},
			p:    patchProposal(t, "p-gone", "pre-commit-tests", "rd1"),
			want: "the target no longer reads as a skill since it was proposed",
		},
		{
			name:   "a patch whose target digest moved",
			skills: []repository.Skill{learned("pre-commit-tests", "rd2")},
			rows:   []*aggregate.SkillOwnership{row("pre-commit-tests", "rd1")},
			p:      patchProposal(t, "p-moved", "pre-commit-tests", "rd1"),
			want:   "the skill's file changed since this proposal read it",
		},
		{
			name:   "a patch whose row no longer describes the file",
			skills: []repository.Skill{learned("pre-commit-tests", "rd1")},
			rows:   []*aggregate.SkillOwnership{row("pre-commit-tests", "rd0")},
			p:      patchProposal(t, "p-row", "pre-commit-tests", "rd1"),
			want:   "the target's ownership row no longer describes it since it was proposed",
		},
		{
			// The owner moved the target to Only you. The row still holds the file's
			// digest, so the row is right and the owner's move is the cause; the
			// cause must not blame the file.
			name:   "a patch whose target the owner moved to Only you, file unchanged",
			skills: []repository.Skill{learned("pre-commit-tests", "rd1")},
			rows:   []*aggregate.SkillOwnership{rowAt("pre-commit-tests", "rd1", enum.SkillLevelUser)},
			p:      patchProposal(t, "p-only-you", "pre-commit-tests", "rd1"),
			want:   "the owner moved it to Only you since it was proposed",
		},
		{
			// Both facts hold: the owner moved it to Only you, and the row describes
			// an older file. The row's description is the one that names the state.
			name:   "a patch moved to Only you whose row also describes an older file",
			skills: []repository.Skill{learned("pre-commit-tests", "rd1")},
			rows:   []*aggregate.SkillOwnership{rowAt("pre-commit-tests", "rd0", enum.SkillLevelUser)},
			p:      patchProposal(t, "p-both", "pre-commit-tests", "rd1"),
			want:   "the target's ownership row no longer describes it since it was proposed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newLearnedState(tc.skills, tc.rows, nil)
			if st.open(tc.p) {
				t.Fatal("the proposal is open; the case needs one that is not")
			}
			if got := st.supersedeCause(tc.p); got != tc.want {
				t.Errorf("cause %q, want %q", got, tc.want)
			}
		})
	}
}
