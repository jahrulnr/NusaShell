package reposkill

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// resetFixture is one learned root beside the other roots a reset must
// never touch: the owner's global skills, a builtin, and the database rows
// the wipe deletes — nusashell ownership plus proposals of every status.
type resetFixture struct {
	home, nusashell, builtin string
	db                       *sql.DB
}

func resetWorld(t *testing.T) (*resetFixture, *Deletions) {
	t.Helper()
	db := openSQL(t)
	home, nusashell, builtin := t.TempDir(), t.TempDir(), t.TempDir()
	catalog := NewLocal(home, nusashell, builtin, nil)
	return &resetFixture{home: home, nusashell: nusashell, builtin: builtin, db: db}, NewDeletionsAt(db, catalog, nusashell)
}

func (f *resetFixture) learned(t *testing.T, name string) {
	t.Helper()
	writeSkill(t, f.nusashell, name, "---\nname: "+name+"\ndescription: Learned "+name+"\n---\nbody")
}

func (f *resetFixture) ownerGlobal(t *testing.T, name string) {
	t.Helper()
	writeSkill(t, filepath.Join(f.home, ".agents", "skills"), name, "---\nname: "+name+"\ndescription: Owner "+name+"\n---\nbody")
}

func (f *resetFixture) builtinSkill(t *testing.T, name string) {
	t.Helper()
	writeSkill(t, f.builtin, name, "---\nname: "+name+"\ndescription: Built in "+name+"\n---\nbody")
}

func (f *resetFixture) ownership(t *testing.T, name string) {
	t.Helper()
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, enum.SkillLevelAgent, "d-"+name)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewOwnership(f.db).Save(context.Background(), row, ""); err != nil {
		t.Fatal(err)
	}
}

func (f *resetFixture) proposal(t *testing.T, id, name string, status string) {
	t.Helper()
	p := sqlProposal(t, id, name)
	props := NewProposals(f.db)
	if err := props.Add(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	switch status {
	case "pending":
	case "applying":
		decisions := NewDecisions(f.db)
		if err := decisions.BeginApply(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := p.BeginApply(); err != nil {
			t.Fatal(err)
		}
	case "dismissed":
		if err := p.Dismiss("too narrow", sqlNow.Add(time.Hour), true); err != nil {
			t.Fatal(err)
		}
		if err := NewDecisions(f.db).Commit(ctx, p, nil); err != nil {
			t.Fatal(err)
		}
	case "accepted":
		decisions := NewDecisions(f.db)
		sqlBeginApply(t, decisions, p)
		if err := p.Accept("/skills/"+name+"/SKILL.md", enum.SkillLevelAgent, sqlNow.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, enum.SkillLevelAgent, "d-"+name)
		if err != nil {
			t.Fatal(err)
		}
		if err := decisions.Commit(ctx, p, row); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown status %q", status)
	}
}

func proposalCount(t *testing.T, f *resetFixture) int {
	t.Helper()
	var n int
	if err := f.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM skill_proposals`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func ownershipCount(t *testing.T, f *resetFixture) int {
	t.Helper()
	var n int
	if err := f.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM skill_ownership`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func quarantineOf(root string) string {
	return filepath.Join(filepath.Dir(root), ".skills-reset-quarantine")
}

// The whole learned library goes in one wipe: every discoverable skill
// directory — shadowed by an owner global of the same name or not — the
// .archive a per-skill delete left, every nusashell ownership row, and
// every proposal row pending, applying, or decided. The owner's own roots
// and their bytes are never touched, so a name another root holds simply
// becomes visible again.
func TestResetLearnedWipesTheRootAndEveryRow(t *testing.T) {
	f, d := resetWorld(t)
	f.learned(t, "alpha")
	f.learned(t, "shared-name") // shadowed below by the owner's global file
	f.ownerGlobal(t, "shared-name")
	f.ownerGlobal(t, "owner-only")
	f.builtinSkill(t, "built-in")
	// Debris the wipe must take with the root: a per-skill delete's archive.
	if err := os.MkdirAll(filepath.Join(f.nusashell, ".archive", "old-one"), 0755); err != nil {
		t.Fatal(err)
	}
	f.ownership(t, "alpha")
	f.ownership(t, "shared-name")
	f.proposal(t, "sprop_p", "alpha", "pending")
	f.proposal(t, "sprop_a", "beta", "applying")
	f.proposal(t, "sprop_d", "gamma", "dismissed")
	f.proposal(t, "sprop_c", "delta", "accepted")

	sum, err := d.ResetSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.LearnedSkills != 2 || sum.Proposals != 4 || !sum.Available {
		t.Fatalf("summary = %+v, want 2 skills, 4 proposals, available", sum)
	}

	result, err := d.ResetLearned(context.Background())
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if result.RemovedSkills != 2 || result.RemovedProposals != 4 {
		t.Fatalf("result = %+v, want 2 skills and 4 proposals removed", result)
	}
	if _, err := os.Lstat(f.nusashell); !os.IsNotExist(err) {
		t.Fatal("the learned root survived the wipe")
	}
	if _, err := os.Lstat(quarantineOf(f.nusashell)); !os.IsNotExist(err) {
		t.Fatal("the quarantine was not removed permanently")
	}
	if n := proposalCount(t, f); n != 0 {
		t.Fatalf("%d proposal rows survived", n)
	}
	if n := ownershipCount(t, f); n != 0 {
		t.Fatalf("%d ownership rows survived", n)
	}
	// The other roots are untouched: the owner's globals — including the one
	// that shadowed a learned name — and the builtin still read.
	catalog := NewLocal(f.home, f.nusashell, f.builtin, nil)
	got, err := catalog.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, s := range got.Skills {
		names[s.Name] = s.Source
	}
	if names["shared-name"] != "global" || names["owner-only"] != "global" || names["built-in"] != "builtin" {
		t.Fatalf("the surviving catalog = %v", names)
	}
	if _, _, err := catalog.Read(context.Background(), "", "shared-name"); err != nil {
		t.Fatalf("the owner's shadowing skill is gone: %v", err)
	}
}

// An empty library resets cleanly and stays resettable: no root at all —
// the off and observe modes never create one — and no rows is a 200 with
// zero counts, not an error.
func TestResetLearnedIsIdempotentOnAnEmptyLibrary(t *testing.T) {
	_, d := resetWorld(t)
	// nusashell root deliberately never created.
	for i := range 2 {
		result, err := d.ResetLearned(context.Background())
		if err != nil {
			t.Fatalf("reset %d: %v", i, err)
		}
		if result.RemovedSkills != 0 || result.RemovedProposals != 0 {
			t.Fatalf("reset %d removed %+v from an empty library", i, result)
		}
	}
	sum, err := d.ResetSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Available || sum.LearnedSkills != 0 || sum.Proposals != 0 {
		t.Fatalf("summary after reset = %+v, want nothing available", sum)
	}
}

// History-only is reachable: rows can outlive every file — every learned
// file deleted by hand, or a mode that never wrote one — and the summary
// still offers the reset that empties them.
func TestResetLearnedAnswersAHistoryOnlyLibrary(t *testing.T) {
	f, d := resetWorld(t)
	// No learned root on disk; the database still holds the library's past.
	f.ownership(t, "ghost")
	f.proposal(t, "sprop_g", "delta", "accepted")
	f.proposal(t, "sprop_h", "other", "pending")

	sum, err := d.ResetSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !sum.Available || sum.LearnedSkills != 0 || sum.Proposals != 2 {
		t.Fatalf("summary = %+v, want available with 0 skills and 2 proposals", sum)
	}
	result, err := d.ResetLearned(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.RemovedSkills != 0 || result.RemovedProposals != 2 {
		t.Fatalf("result = %+v, want the 2 history rows and no skills", result)
	}
	if n := ownershipCount(t, f); n != 0 {
		t.Fatalf("%d ownership rows survived a history-only reset", n)
	}
}

// Debris counts toward availability even when no skill parses: an
// .archive or a malformed directory is still bytes the wipe removes.
func TestResetSummaryCountsRootDebris(t *testing.T) {
	f, d := resetWorld(t)
	if err := os.MkdirAll(filepath.Join(f.nusashell, ".archive", "old-one"), 0755); err != nil {
		t.Fatal(err)
	}
	sum, err := d.ResetSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !sum.Available || sum.LearnedSkills != 0 {
		t.Fatalf("summary = %+v, want available on .archive debris alone", sum)
	}
}

// A wipe interrupted after the rename leaves the marker: ordinary writes
// refuse on CheckResetPending, the summary still answers, and a retried
// reset finishes the settlement instead of starting over — the live root
// suggest mode may already have recreated is never touched.
func TestResetLearnedFinishesAStandingMarker(t *testing.T) {
	f, d := resetWorld(t)
	f.learned(t, "alpha")
	f.ownership(t, "alpha")
	f.proposal(t, "sprop_p", "alpha", "pending")
	// The crash point: the root is already the quarantine, rows still live.
	if err := os.Rename(f.nusashell, quarantineOf(f.nusashell)); err != nil {
		t.Fatal(err)
	}
	// Suggest mode's boot recreated an empty live root — recovery and a
	// retry must not touch it.
	if err := os.MkdirAll(f.nusashell, 0755); err != nil {
		t.Fatal(err)
	}
	markerSkill := writeSkill(t, f.nusashell, "new-live", "---\nname: new-live\ndescription: written after the crash\n---\nbody")

	if err := d.CheckResetPending(context.Background()); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("pending check = %v, want the 409 fail-closed", err)
	}
	result, err := d.ResetLearned(context.Background())
	if err != nil {
		t.Fatalf("reset over a standing marker: %v", err)
	}
	if result.RemovedSkills != 1 || result.RemovedProposals != 1 {
		t.Fatalf("result = %+v, want the quarantined skill and its proposal", result)
	}
	if _, err := os.Lstat(quarantineOf(f.nusashell)); !os.IsNotExist(err) {
		t.Fatal("the marker survived the retry")
	}
	// The live root and its new content are untouched.
	if _, err := os.Lstat(markerSkill); err != nil {
		t.Fatalf("the post-crash live skill was touched: %v", err)
	}
	if n := proposalCount(t, f); n != 0 {
		t.Fatalf("%d proposal rows survived", n)
	}
	if err := d.CheckResetPending(context.Background()); err != nil {
		t.Fatalf("pending check after settlement = %v", err)
	}
}

// A reset whose final parent sync cannot be confirmed leaves the in-process
// flag standing: ordinary writes fail closed on CheckResetPending and the
// summary keeps offering the reset, because a retried ResetLearned is what
// syncs the removal durable and clears the flag.
func TestResetUnsyncedFlagFailsWritesClosedUntilARetrySettles(t *testing.T) {
	f, d := resetWorld(t)
	f.learned(t, "alpha")
	d.unsynced.Store(true)

	if err := d.CheckResetPending(context.Background()); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("pending check with an unsynced reset = %v, want the 409 fail-closed", err)
	}
	sum, err := d.ResetSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !sum.Available {
		t.Fatal("the summary stopped offering the retry a settled reset needs")
	}
	if _, err := d.ResetLearned(context.Background()); err != nil {
		t.Fatalf("retry over the flag: %v", err)
	}
	if err := d.CheckResetPending(context.Background()); err != nil {
		t.Fatalf("pending check after the retry settled = %v", err)
	}
	sum, err = d.ResetSummary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if sum.Available {
		t.Fatalf("summary after the settled retry = %+v, want nothing left to reset", sum)
	}
}

// Boot recovery settles whichever side of the commit the crash landed on:
// rows still present means the deletes are owed; rows already gone means
// only the quarantined bytes are. A live root recreated since is never the
// recovery's business.
func TestRecoverResetSettlesBothSidesOfTheCommit(t *testing.T) {
	t.Run("before the commit", func(t *testing.T) {
		f, d := resetWorld(t)
		f.learned(t, "alpha")
		f.ownership(t, "alpha")
		f.proposal(t, "sprop_p", "alpha", "pending")
		if err := os.Rename(f.nusashell, quarantineOf(f.nusashell)); err != nil {
			t.Fatal(err)
		}
		if err := d.RecoverReset(context.Background()); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if n := proposalCount(t, f); n != 0 {
			t.Fatalf("%d proposal rows survived recovery", n)
		}
		if n := ownershipCount(t, f); n != 0 {
			t.Fatalf("%d ownership rows survived recovery", n)
		}
		if _, err := os.Lstat(quarantineOf(f.nusashell)); !os.IsNotExist(err) {
			t.Fatal("the quarantine survived recovery")
		}
	})

	t.Run("after the commit", func(t *testing.T) {
		f, d := resetWorld(t)
		f.learned(t, "alpha")
		// The deletes already committed; only the file removal was owed.
		if err := os.Rename(f.nusashell, quarantineOf(f.nusashell)); err != nil {
			t.Fatal(err)
		}
		if err := d.RecoverReset(context.Background()); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if _, err := os.Lstat(quarantineOf(f.nusashell)); !os.IsNotExist(err) {
			t.Fatal("the quarantine survived recovery")
		}
	})

	t.Run("with a recreated live root", func(t *testing.T) {
		f, d := resetWorld(t)
		f.learned(t, "alpha")
		if err := os.Rename(f.nusashell, quarantineOf(f.nusashell)); err != nil {
			t.Fatal(err)
		}
		live := writeSkill(t, f.nusashell, "post-boot", "---\nname: post-boot\ndescription: suggest recreated me\n---\nbody")
		if err := d.RecoverReset(context.Background()); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if _, err := os.Lstat(live); err != nil {
			t.Fatalf("recovery touched the recreated live root: %v", err)
		}
		if _, err := os.Lstat(quarantineOf(f.nusashell)); !os.IsNotExist(err) {
			t.Fatal("the marker survived recovery")
		}
	})

	t.Run("nothing to recover", func(t *testing.T) {
		_, d := resetWorld(t)
		if err := d.RecoverReset(context.Background()); err != nil {
			t.Fatalf("recover on a clean library: %v", err)
		}
	})
}

// The reset refuses what it cannot prove is the dedicated root: a symlink
// that would carry the wipe outside the storage tree, and a quarantine
// marker that is not a real directory.
func TestResetLearnedRefusesWhatItCannotTrust(t *testing.T) {
	t.Run("a symlinked learned root", func(t *testing.T) {
		f, _ := resetWorld(t)
		real := t.TempDir()
		writeSkill(t, real, "alpha", "---\nname: alpha\ndescription: outside\n---\nbody")
		linked := filepath.Join(t.TempDir(), "skills")
		if err := os.Symlink(real, linked); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		d := NewDeletionsAt(f.db, NewLocal(f.home, linked, f.builtin, nil), linked)
		if _, err := d.ResetLearned(context.Background()); apperror.As(err).StatusCode() != 500 {
			t.Fatalf("reset over a symlink = %v, want the 500 refusal", err)
		}
		if _, err := os.Lstat(filepath.Join(real, "alpha", "SKILL.md")); err != nil {
			t.Fatal("the reset touched bytes outside the storage tree")
		}
	})

	t.Run("a quarantine that is not a directory", func(t *testing.T) {
		f, d := resetWorld(t)
		f.learned(t, "alpha")
		if err := os.WriteFile(quarantineOf(f.nusashell), []byte("not a dir"), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := d.ResetLearned(context.Background()); apperror.As(err).StatusCode() != 500 {
			t.Fatalf("reset over a file marker = %v, want the 500 refusal", err)
		}
		if _, err := os.Lstat(filepath.Join(f.nusashell, "alpha", "SKILL.md")); err != nil {
			t.Fatal("the reset touched the live root behind a bad marker")
		}
	})
}

// The per-skill constructor keeps working without a root: the delete path
// never needed one, and the reset methods refuse rather than guess a path.
func TestDeletionsWithoutARootRefusesTheReset(t *testing.T) {
	db := openSQL(t)
	d := NewDeletions(db, NewLocal(t.TempDir(), t.TempDir(), t.TempDir(), nil))
	if err := d.CheckResetPending(context.Background()); err != nil {
		t.Fatalf("pending check without a root = %v", err)
	}
	if err := d.RecoverReset(context.Background()); err != nil {
		t.Fatalf("recover without a root = %v", err)
	}
	if _, err := d.ResetLearned(context.Background()); apperror.As(err).StatusCode() != 500 {
		t.Fatalf("reset without a root = %v, want the 500 refusal", err)
	}
	if _, err := d.ResetSummary(context.Background()); apperror.As(err).StatusCode() != 500 {
		t.Fatalf("summary without a root = %v, want the 500 refusal", err)
	}
}

var _ drepo.SkillResets = (*Deletions)(nil)

// A committed wipe announces itself once — an empty id, the screens
// re-read the whole learned library — while a forget that drops nothing
// and boot recovery announce nothing.
func TestDeletionsChangeNotices(t *testing.T) {
	f, d := resetWorld(t)
	ctx := context.Background()
	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	d.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })
	bulk := notice{"", false}

	// Nothing missing yet: the forget is a no-op and announces nothing.
	if names := forget(t, d); len(names) != 0 {
		t.Fatalf("forget dropped %v with nothing missing", names)
	}
	if len(got) != 0 {
		t.Fatalf("an empty forget announced: %+v", got)
	}
	// An ownership row whose directory is gone is dropped — one notice.
	f.proposal(t, "sprop_done", "ghost", "accepted")
	if names := forget(t, d); !slices.Equal(names, []string{"ghost"}) {
		t.Fatalf("forget dropped %v, want [ghost]", names)
	}
	if len(got) != 1 || got[0] != bulk {
		t.Fatalf("forget notice = %+v", got)
	}
	// The wipe announces once too.
	if _, err := d.ResetLearned(ctx); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1] != bulk {
		t.Fatalf("reset notice = %+v", got)
	}
	// Boot recovery replays the same wipe — marker standing — without
	// announcing it again.
	if err := os.MkdirAll(quarantineOf(f.nusashell), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := d.RecoverReset(ctx); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("recovery announced: %+v", got)
	}
}
