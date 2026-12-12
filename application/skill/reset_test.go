package skill

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// resetFake is the SkillResets double: a programmable summary and result,
// and a pending marker that can be made to stand — or to appear only after
// the gate's first check, the way a reset landing mid-pass would.
type resetFake struct {
	summary repository.SkillResetSummary
	result  repository.SkillResetResult
	// failAt is the CheckResetPending call count at which pendingErr starts
	// answering; zero never fails. checks counts every call.
	failAt     int
	pendingErr error
	checks     int
	resets     int
}

func (f *resetFake) ResetLearned(ctx context.Context) (repository.SkillResetResult, error) {
	f.resets++
	return f.result, nil
}

func (f *resetFake) ResetSummary(ctx context.Context) (repository.SkillResetSummary, error) {
	return f.summary, nil
}

func (f *resetFake) CheckResetPending(ctx context.Context) error {
	f.checks++
	if f.failAt > 0 && f.checks >= f.failAt {
		return f.pendingErr
	}
	return nil
}

// auditLog is the Logger double: it keeps every appended entry.
type auditLog struct {
	mu      sync.Mutex
	entries []auditEntry
}

type auditEntry struct {
	kind  string
	entry any
}

func (l *auditLog) Append(ctx context.Context, kind string, entry any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, auditEntry{kind: kind, entry: entry})
	return nil
}

func (l *auditLog) Close() error { return nil }

var errResetPending = apperror.New(409, "a learned-skill reset is being settled", nil)

func TestLibraryWritesRunChecksPendingInsideTheLock(t *testing.T) {
	// A standing marker refuses the phase before fn runs — the fail-closed
	// rule every ordinary writer shares.
	resets := &resetFake{failAt: 1, pendingErr: errResetPending}
	gate := NewLibraryWrites(resets)
	ran := false
	err := gate.Run(context.Background(), func(ctx context.Context) error {
		ran = true
		return nil
	})
	if apperror.As(err).StatusCode() != 409 || ran {
		t.Fatalf("Run over a standing marker = %v (ran %v), want the 409 and no write", err, ran)
	}
	// Locked is the reset's own section: the same marker does not refuse it,
	// because settling the marker is what every other writer waits on.
	ran = false
	if err := gate.Locked(context.Background(), func(ctx context.Context) error {
		ran = true
		return nil
	}); err != nil || !ran {
		t.Fatalf("Locked over a standing marker = %v (ran %v)", err, ran)
	}
	// A nil gate runs ungated — evals and tests that never wire one.
	var nilGate *LibraryWrites
	if err := nilGate.Run(context.Background(), func(ctx context.Context) error { return nil }); err != nil {
		t.Fatalf("nil gate Run: %v", err)
	}
}

func TestResetLearnedReportsCountsAndAuditsOnce(t *testing.T) {
	resets := &resetFake{result: repository.SkillResetResult{RemovedSkills: 3, RemovedProposals: 7}}
	log := &auditLog{}
	result, err := ResetLearned(context.Background(), ResetDeps{
		Resets:  resets,
		Library: NewLibraryWrites(resets),
		Log:     log,
	})
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if result.RemovedSkills != 3 || result.RemovedProposals != 7 || resets.resets != 1 {
		t.Fatalf("result %+v after %d wipes", result, resets.resets)
	}
	if len(log.entries) != 1 || log.entries[0].kind != "skills-reset" {
		t.Fatalf("audit = %+v, want one skills-reset entry", log.entries)
	}
	fields, ok := log.entries[0].entry.(map[string]int)
	if !ok || fields["removedSkills"] != 3 || fields["removedProposals"] != 7 {
		t.Fatalf("audit fields = %+v", log.entries[0].entry)
	}
}

func TestResetLearnedWithoutAStoreRefuses(t *testing.T) {
	if _, err := ResetLearned(context.Background(), ResetDeps{}); err == nil {
		t.Fatal("a reset with no store answered nil")
	}
	// A failed wipe audits nothing — the count line is for what was removed.
	resets := &resetFake{failAt: 1, pendingErr: errResetPending}
	log := &auditLog{}
	gate := NewLibraryWrites(resets)
	if _, err := ResetLearned(context.Background(), ResetDeps{Resets: failingResets{&resetFake{}}, Library: gate, Log: log}); err == nil {
		t.Fatal("a failing wipe answered nil")
	}
	if len(log.entries) != 0 {
		t.Fatalf("a failed wipe audited %d entries", len(log.entries))
	}
}

// failingResets fails the wipe itself — distinct from a pending marker,
// which Locked deliberately ignores.
type failingResets struct{ *resetFake }

func (f failingResets) ResetLearned(ctx context.Context) (repository.SkillResetResult, error) {
	return repository.SkillResetResult{}, errResetPending
}

func TestMoveLevelRefusesWhileAResetIsUnsettled(t *testing.T) {
	w, _ := moveSetup()
	w.catalog = []repository.Skill{moveEntry("release-notes", "nusashell", "disk-1")}
	moveRow(t, w, "release-notes", enum.SkillLevelAgent, "disk-1")
	resets := &resetFake{failAt: 1, pendingErr: errResetPending}
	deps := MoveDeps{Catalog: decideCatalog{w}, Ownership: decideOwnership{w}, Library: NewLibraryWrites(resets)}
	err := MoveLevel(context.Background(), deps, moveIn("release-notes", "user", "disk-1"))
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("move over a standing marker = %v, want the 409", err)
	}
	if row := storedRow(t, w, "release-notes"); row.Level() != enum.SkillLevelAgent {
		t.Fatal("the refused move changed the row")
	}
	// The gate checked once — inside the lock, before the write phase.
	if resets.checks != 1 {
		t.Fatalf("pending checks = %d, want the one before the write", resets.checks)
	}
}

func TestDeleteLearnedRefusesWhileAResetIsUnsettled(t *testing.T) {
	w, deps := deleteSetup()
	content := "release-notes\nUse when writing release notes\n## Steps"
	w.files["nusashell/release-notes"] = content
	digest := decideManifestDigest(content, nil)
	moveRow(t, w, "release-notes", enum.SkillLevelAgent, digest)
	resets := &resetFake{failAt: 1, pendingErr: errResetPending}
	deps.Library = NewLibraryWrites(resets)
	err := DeleteLearned(context.Background(), deps, DeleteInput{Name: "release-notes", Digest: digest})
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("delete over a standing marker = %v, want the 409", err)
	}
	if _, ok := w.files["nusashell/release-notes"]; !ok {
		t.Fatal("the refused delete removed the file")
	}
	if _, ok := w.rows["nusashell/release-notes"]; !ok {
		t.Fatal("the refused delete removed the row")
	}
}

func TestRevertRefusesWhileAResetIsUnsettled(t *testing.T) {
	w, deps := decideSetup()
	decidePatchWorld(t, w)
	if err := applyStored(context.Background(), deps, "sprop_test"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	resets := &resetFake{failAt: 1, pendingErr: errResetPending}
	deps.Library = NewLibraryWrites(resets)
	err := Revert(context.Background(), deps, revertInput("sprop_test"))
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("revert over a standing marker = %v, want the 409", err)
	}
	if w.proposals["sprop_test"].Status() != enum.SkillProposalAccepted {
		t.Fatal("the refused revert moved the proposal")
	}
}

// Manage's write phase — store, apply, retire — is one gated section: a
// standing marker refuses it after validation, before any row or file
// moves.
func TestManageRefusesItsWritePhaseWhileAResetIsUnsettled(t *testing.T) {
	w, _ := decideSetup()
	conv := manageRoom(t)
	deps, ctx := manageDepsFor(t, w, conv)
	resets := &resetFake{failAt: 1, pendingErr: errResetPending}
	deps.Library = NewLibraryWrites(resets)
	_, err := Manage(ctx, deps, ManageInput{
		Action: ManageCreate, Kind: "method", Name: "deploy-checklist",
		Description: "Use when preparing a deploy",
		Body:        manageBody,
		Evidence:    quoteEvidence(), Reason: "the owner asked for it",
		Workspace: "", Now: manageNow(),
	})
	if apperror.As(err).StatusCode() != 409 {
		t.Fatalf("manage over a standing marker = %v, want the 409", err)
	}
	if len(w.proposals) != 0 || len(w.files) != 0 {
		t.Fatalf("the refused manage wrote state: %d proposals %d files", len(w.proposals), len(w.files))
	}
}

// The candidate pass gates its two write phases and nothing else: the
// early leftover retirement and the late store-and-apply. A marker standing
// before the pass refuses the first; one appearing while the model answered
// refuses the second — after Generate ran, before the row and its file are
// written.
func TestCandidateGatesItsWritePhases(t *testing.T) {
	newWorld := func() (*decideWorld, *candidateGen) {
		return &decideWorld{proposals: map[string]*aggregate.SkillProposal{}, rows: map[string]*aggregate.SkillOwnership{}, files: map[string]string{}},
			&candidateGen{reply: candidateCreateReply()}
	}

	t.Run("a marker before the pass", func(t *testing.T) {
		w, gen := newWorld()
		deps := candidateDeps(w, gen)
		resets := &resetFake{failAt: 1, pendingErr: errResetPending}
		deps.Library = NewLibraryWrites(resets)
		outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
		if outcome != CandidateUnavailable {
			t.Fatalf("outcome %s, want unavailable", outcome)
		}
		if gen.calls != 0 {
			t.Fatal("the model ran behind a standing marker")
		}
		if len(w.proposals) != 0 {
			t.Fatal("a proposal was stored behind a standing marker")
		}
	})

	t.Run("a marker appearing during the model call", func(t *testing.T) {
		w, gen := newWorld()
		deps := candidateDeps(w, gen)
		// The early phase's check passes (call 1); the late phase's fails
		// (call 2) — the reset landed while the model answered.
		resets := &resetFake{failAt: 2, pendingErr: errResetPending}
		deps.Library = NewLibraryWrites(resets)
		outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
		if outcome != CandidateUnavailable {
			t.Fatalf("outcome %s, want unavailable", outcome)
		}
		if gen.calls == 0 {
			t.Fatal("the model never ran — the late gate must come after Generate")
		}
		if len(w.proposals) != 0 || len(w.files) != 0 || len(w.rows) != 0 {
			t.Fatalf("the late gate let state through: %d proposals %d files %d rows", len(w.proposals), len(w.files), len(w.rows))
		}
	})

	t.Run("a clear gate still writes the ownership row", func(t *testing.T) {
		w, gen := newWorld()
		deps := candidateDeps(w, gen)
		resets := &resetFake{}
		deps.Library = NewLibraryWrites(resets)
		outcome := Candidate(context.Background(), deps, candidateInput(candidateRoom(t, candidateOwnerLine)))
		if outcome != CandidateApplied {
			t.Fatalf("outcome %s, want applied", outcome)
		}
		if row := w.rows["nusashell/pre-commit-tests"]; row == nil || row.Level() != enum.SkillLevelAgent {
			t.Fatalf("the applied create wrote no agent ownership row: %+v", w.rows)
		}
	})
}

// The gate serializes: a phase queued behind an in-flight one runs only
// after it finishes, and each phase sees the pending state the previous
// left — never the one it found before waiting.
func TestLibraryWritesSerializesPhases(t *testing.T) {
	resets := &resetFake{}
	gate := NewLibraryWrites(resets)
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- gate.Run(context.Background(), func(ctx context.Context) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	second := make(chan error, 1)
	go func() {
		second <- gate.Run(context.Background(), func(ctx context.Context) error { return nil })
	}()
	// The second phase cannot have run while the first holds the lock.
	select {
	case err := <-second:
		t.Fatalf("a second phase ran inside the first's lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if resets.checks != 2 {
		t.Fatalf("pending checks = %d, want one per phase", resets.checks)
	}
}
