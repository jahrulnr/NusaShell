package reposkill

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// openSQL opens a real database against the real migrations: the contract the
// fake pins is behavioral, but only these tests prove the rows actually round
// trip — a fake has no columns, no constraints, and no transactions.
func openSQL(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

var sqlNow = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

func sqlProposal(t *testing.T, id, name string) *aggregate.SkillProposal {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: name, Description: "Use when writing " + name,
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
	}, sqlNow)
	if err != nil {
		t.Fatalf("proposal: %v", err)
	}
	return p
}

func sqlPatchProposal(t *testing.T, id, name, digest string) *aggregate.SkillProposal {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: name, Description: "Use when writing " + name,
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   name, TargetDigest: digest, TargetLevel: enum.SkillLevelAgent,
	}, sqlNow)
	if err != nil {
		t.Fatalf("patch proposal: %v", err)
	}
	return p
}

func sqlStatus(err error) int {
	if err == nil {
		return 0
	}
	return apperror.As(err).StatusCode()
}

// sqlBeginApply runs the write-ahead half of an apply against the real
// adapter: the stored row is marked applying with its pre-image before the
// proposal accepts, the same sequence apply.go runs.
func sqlBeginApply(t *testing.T, decisions *Decisions, p *aggregate.SkillProposal) {
	t.Helper()
	if err := decisions.BeginApply(context.Background(), p); err != nil {
		t.Fatalf("begin apply: %v", err)
	}
	if err := p.BeginApply(); err != nil {
		t.Fatalf("apply marker: %v", err)
	}
}

func TestSQLProposalsRoundTrip(t *testing.T) {
	db := openSQL(t)
	props := NewProposals(db)
	ctx := context.Background()
	p := sqlProposal(t, "sprop_rt", "release-notes")
	if err := props.Add(ctx, p); err != nil {
		t.Fatalf("add: %v", err)
	}
	got, err := props.Get(ctx, p.ID())
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Name() != p.Name() || got.Body() != p.Body() || got.Evidence() != p.Evidence() || got.Status() != enum.SkillProposalPending {
		t.Errorf("round trip drifted: %q %q", got.Name(), got.Status())
	}
	if !got.CreatedAt().Equal(sqlNow) {
		t.Errorf("created_at %v, want %v", got.CreatedAt(), sqlNow)
	}
	// a tool-kind proposal round-trips its tool — the column the plan's list
	// forgot, and hydration cannot live without
	tool, err := aggregate.NewSkillProposal("sprop_tool", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindTool, Tool: "fetch_page",
		Name: "fetch-pages", Description: "Use when fetching pages",
		Body:     "## Steps\n1. call fetch_page\n2. quote the answer",
		Evidence: "fetch_page", EvidenceKind: enum.SkillEvidenceCall,
	}, sqlNow)
	if err != nil {
		t.Fatalf("tool proposal: %v", err)
	}
	if err := props.Add(ctx, tool); err != nil {
		t.Fatalf("add tool: %v", err)
	}
	gotTool, err := props.Get(ctx, tool.ID())
	if err != nil {
		t.Fatalf("get tool: %v", err)
	}
	if gotTool.Tool() != "fetch_page" || gotTool.Kind() != enum.SkillKindTool {
		t.Errorf("the tool did not round-trip: %q %s", gotTool.Tool(), gotTool.Kind())
	}
	// a patch round-trips its target fields — under its own name, because one
	// pending per name is the invariant the database enforces
	patch := sqlPatchProposal(t, "sprop_pt", "patch-target", "d1")
	if err := props.Add(ctx, patch); err != nil {
		t.Fatalf("add patch: %v", err)
	}
	gotPatch, err := props.Get(ctx, patch.ID())
	if err != nil {
		t.Fatalf("get patch: %v", err)
	}
	if gotPatch.TargetName() != "patch-target" || gotPatch.TargetDigest() != "d1" || gotPatch.TargetLevel() != enum.SkillLevelAgent {
		t.Errorf("the target fields did not round-trip: %q %q %s", gotPatch.TargetName(), gotPatch.TargetDigest(), gotPatch.TargetLevel())
	}
	// duplicate id is a 409, a decided add a 400, a missing get a 404
	if err := props.Add(ctx, p); sqlStatus(err) != 409 {
		t.Errorf("duplicate add: %v; want 409", err)
	}
	decided := sqlProposal(t, "sprop_dc", "other-skill")
	if err := decided.Dismiss("too narrow", sqlNow, true); err != nil {
		t.Fatal(err)
	}
	if err := props.Add(ctx, decided); sqlStatus(err) != 400 {
		t.Errorf("adding a decided proposal: %v; want 400", err)
	}
	if _, err := props.Get(ctx, "sprop_missing"); sqlStatus(err) != 404 {
		t.Errorf("missing get: %v; want 404", err)
	}
}

func TestSQLProposalsPendingAndSeen(t *testing.T) {
	db := openSQL(t)
	props := NewProposals(db)
	ctx := context.Background()
	pending := sqlProposal(t, "sprop_p1", "release-notes")
	if err := props.Add(ctx, pending); err != nil {
		t.Fatal(err)
	}
	dismissed := sqlProposal(t, "sprop_p2", "deploy-day")
	if err := props.Add(ctx, dismissed); err != nil {
		t.Fatal(err)
	}
	if err := dismissed.Dismiss("too narrow", sqlNow.Add(time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE skill_proposals SET status = 'dismissed', dismiss_reason = 'too narrow', decided_at = ?, decided_open = 1 WHERE id = ?`,
		ms(sqlNow.Add(time.Hour)), dismissed.ID()); err != nil {
		t.Fatal(err)
	}
	list, err := props.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID() != pending.ID() {
		t.Errorf("pending = %d rows, want the one pending proposal", len(list))
	}
	// the cooldown: pending counts, recently decided counts, old decisions do not
	if seen, _ := props.Seen(ctx, "release-notes", enum.SkillProposalCreate, sqlNow.Add(2*time.Hour)); !seen {
		t.Error("a pending proposal was not seen")
	}
	if seen, _ := props.Seen(ctx, "deploy-day", enum.SkillProposalCreate, sqlNow.Add(30*time.Minute)); !seen {
		t.Error("a recently dismissed proposal was not seen")
	}
	if seen, _ := props.Seen(ctx, "deploy-day", enum.SkillProposalCreate, sqlNow.Add(2*time.Hour)); seen {
		t.Error("a proposal dismissed before the cutoff was seen")
	}
	if seen, _ := props.Seen(ctx, "never-proposed", enum.SkillProposalCreate, sqlNow); seen {
		t.Error("a name never proposed was seen")
	}
}

// The prompt's refusals are the owner's dismissals that were still open when
// decided, inside the thirty-day window, newest first, at most the limit. A
// retirement, a stale close, a pending proposal, and an older decision are not
// refusals, so none of them reach the prompt.
func TestSQLDeclinedIsTheWindowOfOwnerRefusals(t *testing.T) {
	db := openSQL(t)
	props, decisions := NewProposals(db), NewDecisions(db)
	ctx := context.Background()
	add := func(id, name string) *aggregate.SkillProposal {
		t.Helper()
		p := sqlProposal(t, id, name)
		if err := props.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	refuse := func(id, name string, at time.Time, open bool, reason string) {
		t.Helper()
		p := add(id, name)
		if err := p.Dismiss(reason, at, open); err != nil {
			t.Fatal(err)
		}
		if err := decisions.Commit(ctx, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	const window = 30 * 24 * time.Hour
	refuse("sprop_new", "new-refusal", sqlNow, true, "too narrow")
	refuse("sprop_w1", "window-1", sqlNow.Add(-1*time.Hour), true, "a refusal")
	refuse("sprop_w2", "window-2", sqlNow.Add(-2*time.Hour), true, "a refusal")
	refuse("sprop_w3", "window-3", sqlNow.Add(-3*time.Hour), true, "a refusal")
	refuse("sprop_w4", "window-4", sqlNow.Add(-4*time.Hour), true, "a refusal")
	refuse("sprop_w5", "window-5", sqlNow.Add(-5*time.Hour), true, "a refusal")
	refuse("sprop_w6", "window-6", sqlNow.Add(-6*time.Hour), true, "the oldest in the window")
	refuse("sprop_old", "old-refusal", sqlNow.Add(-window-time.Hour), true, "too old")
	refuse("sprop_stale", "stale-close", sqlNow, false, "closed after it went stale")
	retired := add("sprop_retired", "retired-name")
	if err := retired.Supersede("the name is live in the nusashell root since it was proposed", sqlNow); err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, retired, nil); err != nil {
		t.Fatal(err)
	}
	// Supersede always records a closed decision, so the prefix clause is what
	// keeps a retirement out of the prompt on its own. Setting the flag by hand
	// shows the clause does the excluding, not the flag.
	if _, err := db.ExecContext(ctx, `UPDATE skill_proposals SET decided_open = 1 WHERE id = ?`, retired.ID()); err != nil {
		t.Fatal(err)
	}
	add("sprop_pending", "pending-name")
	ids := func(list []*aggregate.SkillProposal) string {
		out := make([]string, len(list))
		for i, p := range list {
			out[i] = p.ID()
		}
		return strings.Join(out, ",")
	}
	all, err := props.Declined(ctx, sqlNow.Add(-window), 100)
	if err != nil {
		t.Fatal(err)
	}
	const inWindow = "sprop_new,sprop_w1,sprop_w2,sprop_w3,sprop_w4,sprop_w5,sprop_w6"
	if got := ids(all); got != inWindow {
		t.Errorf("refusals in the window = %s, want %s", got, inWindow)
	}
	five, err := props.Declined(ctx, sqlNow.Add(-window), 5)
	if err != nil {
		t.Fatal(err)
	}
	const newestFive = "sprop_new,sprop_w1,sprop_w2,sprop_w3,sprop_w4"
	if got := ids(five); got != newestFive {
		t.Errorf("refusals at the limit of five = %s, want the newest five %s", got, newestFive)
	}
}

// A retirement the pass wrote is not the owner's decision, so the cooldown does
// not hold its name; the owner's own dismissal of the same op still does. A
// pending proposal holds its name whatever its op, as the one-pending index does.
func TestSQLSupersededHoldsNothing(t *testing.T) {
	db := openSQL(t)
	props, decisions := NewProposals(db), NewDecisions(db)
	ctx := context.Background()
	retired := sqlProposal(t, "sprop_r1", "release-notes")
	if err := props.Add(ctx, retired); err != nil {
		t.Fatal(err)
	}
	if err := retired.Supersede("the name was taken since it was proposed", sqlNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, retired, nil); err != nil {
		t.Fatal(err)
	}
	if seen, _ := props.Seen(ctx, "release-notes", enum.SkillProposalCreate, sqlNow); seen {
		t.Error("a retirement the pass wrote held its name")
	}

	owned := sqlProposal(t, "sprop_r2", "deploy-day")
	if err := props.Add(ctx, owned); err != nil {
		t.Fatal(err)
	}
	if err := owned.Dismiss("too narrow", sqlNow.Add(time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, owned, nil); err != nil {
		t.Fatal(err)
	}
	if seen, _ := props.Seen(ctx, "deploy-day", enum.SkillProposalCreate, sqlNow); !seen {
		t.Error("the owner's dismissal did not hold its name")
	}

	patch, err := aggregate.NewSkillProposal("sprop_r3", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "pre-commit-tests", Description: "Use when committing code, to verify the tests first",
		Body: "## Steps\n1. read the log\n2. group by area", Reason: "the owner states this rule explicitly",
		Evidence: "run the tests before you commit", EvidenceKind: enum.SkillEvidenceQuote,
		TargetName: "pre-commit-tests", TargetDigest: "d1", TargetLevel: enum.SkillLevelAgent,
	}, sqlNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := props.Add(ctx, patch); err != nil {
		t.Fatal(err)
	}
	if seen, _ := props.Seen(ctx, "pre-commit-tests", enum.SkillProposalCreate, sqlNow); !seen {
		t.Error("a pending patch of the name did not hold it against a create")
	}
}

func TestSQLHydrationRefusesACorruptRow(t *testing.T) {
	// the owner asked for this test against the real SQL path: hydration may
	// only produce states Accept could produce, so a stored patch accepted at
	// the owner's level is a corrupt row, and reading it must fail — not
	// silently resurrect a write authority the rules never granted
	db := openSQL(t)
	props := NewProposals(db)
	ctx := context.Background()
	patch := sqlPatchProposal(t, "sprop_corrupt", "release-notes", "d1")
	if err := props.Add(ctx, patch); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE skill_proposals
		SET status = 'accepted', accepted_path = '/x/SKILL.md', accepted_level = 'user', decided_at = ?
		WHERE id = ?`, ms(sqlNow), patch.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := props.Get(ctx, patch.ID()); err == nil {
		t.Error("a patch hydrated at the owner's level came back to life")
	}
	// and the pending listing never scans decided rows, so this corruption is
	// invisible to it; a pending row carrying a decision, however, must
	// surface loudly, not hand back a state Accept could never produce
	if _, err := db.ExecContext(ctx, `UPDATE skill_proposals SET status = 'pending', accepted_path = '', accepted_level = '', decided_at = 0 WHERE id = ?`, patch.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE skill_proposals SET accepted_level = 'user' WHERE id = ?`, patch.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := props.Pending(ctx); err == nil {
		t.Error("a pending row carrying a decision hydrated without complaint")
	}
}

func TestSQLOwnershipCompareAndSwap(t *testing.T) {
	db := openSQL(t)
	rows := NewOwnership(db)
	ctx := context.Background()
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "d1")
	if err != nil {
		t.Fatal(err)
	}
	// insert only where no row exists
	if err := rows.Save(ctx, row, ""); err != nil {
		t.Fatalf("first save: %v", err)
	}
	if err := rows.Save(ctx, row, ""); sqlStatus(err) != 409 {
		t.Errorf("a second unconditional insert: %v; want 409", err)
	}
	got, err := rows.Get(ctx, enum.SkillRootNusashell, "release-notes")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Level() != enum.SkillLevelAgent || got.Digest() != "d1" {
		t.Errorf("row = %s/%s, want agent/d1", got.Level(), got.Digest())
	}
	// the flip: conditional update against the read digest
	flipped, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelUser, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if err := rows.Save(ctx, flipped, "stale"); sqlStatus(err) != 409 {
		t.Errorf("a stale conditional write: %v; want 409", err)
	}
	if err := rows.Save(ctx, flipped, "d1"); err != nil {
		t.Errorf("the conditional write against the read digest: %v", err)
	}
	// a conditional write against no row is a 404
	if err := rows.Save(ctx, flipped, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := rows.Get(ctx, enum.SkillRootNusashell, "missing"); sqlStatus(err) != 404 {
		t.Errorf("missing row: %v; want 404", err)
	}
	ghost, _ := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "ghost", enum.SkillLevelUser, "d1")
	if err := rows.Save(ctx, ghost, "d1"); sqlStatus(err) != 404 {
		t.Errorf("conditional write against no row: %v; want 404", err)
	}
	// keyed by root and name: another root never answers for the learned one
	if _, err := rows.Get(ctx, enum.SkillRootWorkspace, "release-notes"); sqlStatus(err) != 404 {
		t.Errorf("the workspace root answered for a learned row: %v", err)
	}
}

func TestSQLOwnershipListHydratesEveryRow(t *testing.T) {
	db := openSQL(t)
	rows := NewOwnership(db)
	ctx := context.Background()
	seed := []struct{ name, level, digest string }{
		{"release-notes", "agent", "d1"},
		{"deploy-day", "user", "d2"},
	}
	for _, s := range seed {
		if _, err := db.ExecContext(ctx, `INSERT INTO skill_ownership (root, name, level, digest) VALUES ('nusashell', ?, ?, ?)`,
			s.name, s.level, s.digest); err != nil {
			t.Fatal(err)
		}
	}
	got, err := rows.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != len(seed) {
		t.Fatalf("list returned %d rows, want %d — the page's one read must carry every row", len(got), len(seed))
	}
	byName := map[string]*aggregate.SkillOwnership{}
	for _, row := range got {
		byName[row.Name()] = row
	}
	for _, s := range seed {
		row := byName[s.name]
		if row == nil {
			t.Fatalf("%s is missing from the list", s.name)
		}
		if row.Root() != enum.SkillRootNusashell || row.Level() != enum.SkillLevel(s.level) || row.Digest() != s.digest {
			t.Errorf("%s hydrated as %s/%s/%q, want nusashell/%s/%q", s.name, row.Root(), row.Level(), row.Digest(), s.level, s.digest)
		}
	}
	// A row keyed by another root is corruption, not a learned skill of that
	// name: hydration refuses it loudly instead of answering it.
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_ownership (root, name, level, digest) VALUES ('workspace', 'release-notes', 'agent', 'd9')`); err != nil {
		t.Fatal(err)
	}
	if _, err := rows.List(ctx); err == nil {
		t.Error("a foreign-root row hydrated without complaint")
	}
}

func TestSQLOwnershipListRefusesACorruptLevel(t *testing.T) {
	db := openSQL(t)
	rows := NewOwnership(db)
	if _, err := db.ExecContext(context.Background(),
		`INSERT INTO skill_ownership (root, name, level, digest) VALUES ('nusashell', 'release-notes', 'admin', 'd1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := rows.List(context.Background()); err == nil {
		t.Error("an unreadable level hydrated without complaint — the page must fail, not show a level that does not exist")
	}
}

func TestSQLCommitTransactional(t *testing.T) {
	db := openSQL(t)
	props, rows, decisions := NewProposals(db), NewOwnership(db), NewDecisions(db)
	ctx := context.Background()

	// accept-create: decision and row commit together
	p := sqlProposal(t, "sprop_c1", "release-notes")
	if err := props.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	sqlBeginApply(t, decisions, p)
	if err := p.Accept("/skills/release-notes/SKILL.md", enum.SkillLevelAgent, sqlNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "dw")
	if err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, p, row); err != nil {
		t.Fatalf("commit: %v", err)
	}
	got, _ := props.Get(ctx, p.ID())
	if got.Status() != enum.SkillProposalAccepted || got.AcceptedPath() != "/skills/release-notes/SKILL.md" {
		t.Errorf("the decision did not persist: %s", got.Status())
	}
	if _, err := rows.Get(ctx, enum.SkillRootNusashell, "release-notes"); err != nil {
		t.Errorf("the row did not commit: %v", err)
	}
	// a second commit of the same proposal is a 409
	if err := decisions.Commit(ctx, p, row); sqlStatus(err) != 409 {
		t.Errorf("re-commit: %v; want 409", err)
	}
	// a missing proposal is a 404
	ghost := sqlProposal(t, "sprop_ghost", "ghost-skill")
	if err := ghost.Dismiss("x", sqlNow, true); err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, ghost, nil); sqlStatus(err) != 404 {
		t.Errorf("committing a missing proposal: %v; want 404", err)
	}
}

func TestSQLCommitCreateConflictLeavesNoDecision(t *testing.T) {
	db := openSQL(t)
	props, decisions := NewProposals(db), NewDecisions(db)
	ctx := context.Background()
	// a row already exists — another accept committed it, or the owner moved it in
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_ownership (root, name, level, digest) VALUES ('nusashell', 'release-notes', 'agent', 'other')`); err != nil {
		t.Fatal(err)
	}
	p := sqlProposal(t, "sprop_c2", "release-notes")
	if err := props.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	sqlBeginApply(t, decisions, p)
	if err := p.Accept("/x/SKILL.md", enum.SkillLevelAgent, sqlNow); err != nil {
		t.Fatal(err)
	}
	row, _ := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "dw")
	err := decisions.Commit(ctx, p, row)
	if sqlStatus(err) != 409 {
		t.Fatalf("create over an existing row: %v; want 409", err)
	}
	// the atomic promise: the decision did not stay behind
	got, _ := props.Get(ctx, p.ID())
	if got.Status() != enum.SkillProposalApplying {
		t.Errorf("a refused commit left the decision behind: %s", got.Status())
	}
}

func TestSQLCommitPatchPreconditions(t *testing.T) {
	// each case runs against its own database: a refused commit leaves the
	// proposal pending, and one pending per name is the invariant — cases
	// sharing a database would collide on it instead of testing the commit
	setup := func(t *testing.T) (*sql.DB, *Proposals, *Decisions) {
		db := openSQL(t)
		if _, err := db.ExecContext(context.Background(), `INSERT INTO skill_ownership (root, name, level, digest) VALUES ('nusashell', 'release-notes', 'agent', 'd1')`); err != nil {
			t.Fatal(err)
		}
		return db, NewProposals(db), NewDecisions(db)
	}
	commit := func(t *testing.T, props *Proposals, decisions *Decisions, id, targetDigest string) error {
		p := sqlPatchProposal(t, id, "release-notes", targetDigest)
		if err := props.Add(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		if err := p.SetPreviousFile("the file the patch replaces"); err != nil {
			t.Fatal(err)
		}
		sqlBeginApply(t, decisions, p)
		if err := p.Accept("/x/SKILL.md", enum.SkillLevelAgent, sqlNow); err != nil {
			t.Fatal(err)
		}
		row, _ := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "dw")
		return decisions.Commit(context.Background(), p, row)
	}
	t.Run("the digest the decision was read against moved", func(t *testing.T) {
		_, props, decisions := setup(t)
		if err := commit(t, props, decisions, "sprop_p1", "stale"); sqlStatus(err) != 409 {
			t.Errorf("patch against a moved row: %v; want 409", err)
		}
		got, _ := props.Get(context.Background(), "sprop_p1")
		if got.Status() != enum.SkillProposalApplying {
			t.Errorf("a refused patch commit left the decision behind: %s", got.Status())
		}
	})
	t.Run("the row at the owner's level refuses even with the right digest", func(t *testing.T) {
		db, props, decisions := setup(t)
		if _, err := db.ExecContext(context.Background(), `UPDATE skill_ownership SET level = 'user' WHERE name = 'release-notes'`); err != nil {
			t.Fatal(err)
		}
		if err := commit(t, props, decisions, "sprop_p2", "d1"); sqlStatus(err) != 409 {
			t.Errorf("patch against the owner's row: %v; want 409", err)
		}
	})
	t.Run("the happy path moves the digest", func(t *testing.T) {
		db, props, decisions := setup(t)
		if err := commit(t, props, decisions, "sprop_p3", "d1"); err != nil {
			t.Errorf("the honest patch refused: %v", err)
		}
		var digest string
		if err := db.QueryRowContext(context.Background(), `SELECT digest FROM skill_ownership WHERE name = 'release-notes'`).Scan(&digest); err != nil {
			t.Fatal(err)
		}
		if digest != "dw" {
			t.Errorf("the row did not move to the written digest: %q", digest)
		}
	})
}

func TestSQLOnePendingPerName(t *testing.T) {
	db := openSQL(t)
	props := NewProposals(db)
	ctx := context.Background()
	if err := props.Add(ctx, sqlProposal(t, "sprop_u1", "release-notes")); err != nil {
		t.Fatal(err)
	}
	// a second pending row for the same name is the database's refusal, not
	// the caller's discipline
	err := props.Add(ctx, sqlProposal(t, "sprop_u2", "release-notes"))
	if sqlStatus(err) != 409 {
		t.Fatalf("a second pending proposal for one name: %v; want 409", err)
	}
	if err != nil && !strings.Contains(err.Error(), "pending") {
		t.Errorf("the refusal does not say why: %v", err)
	}
	// once decided, the name is free again
	if _, err := db.ExecContext(ctx, `UPDATE skill_proposals SET status = 'dismissed', dismiss_reason = 'x', decided_at = 1 WHERE id = 'sprop_u1'`); err != nil {
		t.Fatal(err)
	}
	if err := props.Add(ctx, sqlProposal(t, "sprop_u3", "release-notes")); err != nil {
		t.Errorf("a proposal after the first was decided refused: %v", err)
	}
}

func TestSQLCommitDismissalAndValidation(t *testing.T) {
	db := openSQL(t)
	props, decisions := NewProposals(db), NewDecisions(db)
	ctx := context.Background()
	p := sqlProposal(t, "sprop_d1", "release-notes")
	if err := props.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	// a pending proposal has no decision to commit
	row, _ := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "dw")
	if err := decisions.Commit(ctx, p, row); sqlStatus(err) != 400 {
		t.Errorf("committing a pending proposal: %v; want 400", err)
	}
	if err := p.Dismiss("too narrow", sqlNow, true); err != nil {
		t.Fatal(err)
	}
	// a dismissal carries no row
	if err := decisions.Commit(ctx, p, row); sqlStatus(err) != 400 {
		t.Errorf("a dismissal with a row: %v; want 400", err)
	}
	if err := decisions.Commit(ctx, p, nil); err != nil {
		t.Fatalf("the honest dismissal refused: %v", err)
	}
	got, _ := props.Get(ctx, p.ID())
	if got.Status() != enum.SkillProposalDismissed || got.DismissReason() != "too narrow" {
		t.Errorf("the dismissal did not persist: %s %q", got.Status(), got.DismissReason())
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_ownership`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("a dismissal left a row behind: %d", n)
	}
}

// A dismissal writes no file, so it writes no ownership either: a pending
// delete or merge the owner turns down leaves the target's and every
// source's rows exactly as they were.
func TestSQLDismissedDeleteAndMergeKeepOwnershipRows(t *testing.T) {
	db := openSQL(t)
	props, decisions := NewProposals(db), NewDecisions(db)
	ctx := context.Background()

	deleted := sqlDeleteProposal(t, "sprop_dismiss_delete", "gone-skill")
	merged := sqlMergeProposal(t, "sprop_dismiss_merge", "merge-survivor", sqlMergeSources("merge-survivor")...)

	// The rows each proposal was admitted against.
	for _, row := range []struct{ name, digest string }{
		{"gone-skill", "d-target-gone-skill"},
		{"merge-survivor", "d-target-merge-survivor"},
		{"merge-survivor-src-a", "d-merge-survivor-src-a"},
		{"merge-survivor-src-b", "d-merge-survivor-src-b"},
	} {
		sqlInsertOwnership(t, db, row.name, row.digest)
	}

	rows := func() []string {
		t.Helper()
		q, err := db.QueryContext(ctx, `SELECT name, level, digest FROM skill_ownership ORDER BY name`)
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()
		var out []string
		for q.Next() {
			var name, level, digest string
			if err := q.Scan(&name, &level, &digest); err != nil {
				t.Fatal(err)
			}
			out = append(out, name+"|"+level+"|"+digest)
		}
		return out
	}
	before := rows()

	for _, p := range []*aggregate.SkillProposal{deleted, merged} {
		if err := props.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
		if err := p.Dismiss("not needed", sqlNow.Add(time.Hour), true); err != nil {
			t.Fatal(err)
		}
		if err := decisions.Commit(ctx, p, nil); err != nil {
			t.Fatalf("commit dismissal %s: %v", p.ID(), err)
		}
	}

	if after := rows(); !reflect.DeepEqual(before, after) {
		t.Fatalf("a dismissal moved ownership rows:\nbefore %v\nafter  %v", before, after)
	}
}

func TestSQLChangesListsAppliedChangesNewestFirstAndWritesNothing(t *testing.T) {
	db := openSQL(t)
	props, decisions := NewProposals(db), NewDecisions(db)
	ctx := context.Background()
	old := sqlProposal(t, "sprop_old_decision", "old-decision")
	newer := sqlProposal(t, "sprop_new_decision", "new-decision")
	pending := sqlProposal(t, "sprop_still_pending", "still-pending")
	for _, p := range []*aggregate.SkillProposal{old, newer, pending} {
		if err := props.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Dismiss("old refusal", sqlNow.Add(time.Minute), true); err != nil {
		t.Fatal(err)
	}
	sqlBeginApply(t, decisions, newer)
	if err := newer.Accept("/x/SKILL.md", enum.SkillLevelAgent, sqlNow.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, old, nil); err != nil {
		t.Fatal(err)
	}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "new-decision", enum.SkillLevelAgent, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, newer, row); err != nil {
		t.Fatal(err)
	}
	before, err := props.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, err := props.Changes(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	// A dismissal was never applied, and a pending row is not applied yet.
	if len(got) != 1 || got[0].ID() != "sprop_new_decision" {
		t.Fatalf("changes = %v, want only the applied row", got)
	}
	after, err := props.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) || after[0].ID() != pending.ID() {
		t.Fatalf("the audit read changed pending rows: before %v after %v", before, after)
	}
	got, err = props.Changes(ctx, 1)
	if err != nil || len(got) != 1 || got[0].ID() != "sprop_new_decision" {
		t.Fatalf("limit one = %v, %v", got, err)
	}
}

func TestSQLDeleteLearnedCommitsFileRowAndRetirementsTogether(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	root := t.TempDir()
	catalog := NewLocal("", root, "", nil)
	written, err := catalog.Write(ctx, enum.SkillRootNusashell, drepo.SkillDocument{
		Name: "release-notes", Description: "Use when writing release notes", Body: "## Steps\n1. read\n2. write",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	ownership := NewOwnership(db)
	// The file has moved since the loop's digest was granted; delete still
	// witnesses the file the owner reads, while the row is only the CAS token.
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "loop-written-digest")
	if err != nil {
		t.Fatal(err)
	}
	if err := ownership.Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	props := NewProposals(db)
	p := sqlProposal(t, "sprop_delete_retire", "release-notes")
	if err := props.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	retirement, err := aggregate.NewSkillProposalRetirement("the skill was deleted", sqlNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	deletions := NewDeletions(db, catalog)
	if err := deletions.DeleteLearned(ctx, row, retirement, "stale"); sqlStatus(err) != 409 {
		t.Fatalf("stale delete = %v, want 409", err)
	}
	if _, err := os.Stat(filepath.Join(root, "release-notes", "SKILL.md")); err != nil {
		t.Fatal("a stale delete removed the file")
	}
	if _, err := ownership.Get(ctx, enum.SkillRootNusashell, "release-notes"); err != nil {
		t.Fatal("a stale delete removed the ownership row")
	}
	if got, _ := props.Get(ctx, p.ID()); got.Status() != enum.SkillProposalPending {
		t.Fatalf("a stale delete retired the proposal: %s", got.Status())
	}
	if err := deletions.DeleteLearned(ctx, row, retirement, written.Digest); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "release-notes")); !os.IsNotExist(err) {
		t.Fatalf("the empty skill directory survived: %v", err)
	}
	if _, err := ownership.Get(ctx, enum.SkillRootNusashell, "release-notes"); sqlStatus(err) != 404 {
		t.Fatalf("ownership after delete = %v, want 404", err)
	}
	got, err := props.Get(ctx, p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Status() != enum.SkillProposalDismissed || !strings.HasPrefix(got.DismissReason(), aggregate.SupersededReasonPrefix) {
		t.Fatalf("retired proposal = %s %q", got.Status(), got.DismissReason())
	}
}

// A proposal caught mid-apply when its skill is deleted retires with the
// rest: the applying row is dismissed inside the same transaction and its
// durable pre-image is cleared, so boot recovery can never resurrect a write
// whose skill the owner removed.
func TestSQLDeleteLearnedAlsoRetiresAnApplyingProposal(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	root := t.TempDir()
	catalog := NewLocal("", root, "", nil)
	written, err := catalog.Write(ctx, enum.SkillRootNusashell, drepo.SkillDocument{
		Name: "mid-apply", Description: "Use when testing mid-apply delete", Body: "## Steps\n1. read\n2. write",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	ownership := NewOwnership(db)
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "mid-apply", enum.SkillLevelAgent, written.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := ownership.Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	props, decisions := NewProposals(db), NewDecisions(db)
	p := sqlPatchProposal(t, "sprop_mid_apply", "mid-apply", written.Digest)
	if err := p.SetPreviousFile("the pre-image bytes"); err != nil {
		t.Fatal(err)
	}
	if err := p.SetPreviousFiles(map[string]string{"references/old.md": "old"}); err != nil {
		t.Fatal(err)
	}
	if err := props.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := decisions.BeginApply(ctx, p); err != nil {
		t.Fatalf("begin apply: %v", err)
	}
	retirement, err := aggregate.NewSkillProposalRetirement("the skill was deleted", sqlNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := NewDeletions(db, catalog).DeleteLearned(ctx, row, retirement, written.Digest); err != nil {
		t.Fatalf("delete: %v", err)
	}
	got, err := props.Get(ctx, p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Status() != enum.SkillProposalDismissed {
		t.Fatalf("the applying proposal = %s, want dismissed", got.Status())
	}
	if got.PreviousFile() != "" || len(got.PreviousFiles()) != 0 {
		t.Errorf("the retired applying row kept its pre-image: %q %v", got.PreviousFile(), got.PreviousFiles())
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_proposals WHERE status = 'applying'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d applying rows survived the delete", n)
	}
}

func TestSQLDeleteLearnedRowCompareAndSwapRefusesBeforeAnyWrite(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	root := t.TempDir()
	catalog := NewLocal("", root, "", nil)
	written, err := catalog.Write(ctx, enum.SkillRootNusashell, drepo.SkillDocument{
		Name: "row-moved", Description: "Use when testing row movement", Body: "## Steps\n1. read\n2. write",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	ownership := NewOwnership(db)
	readRow, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "row-moved", enum.SkillLevelAgent, written.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := ownership.Save(ctx, readRow, ""); err != nil {
		t.Fatal(err)
	}
	moved, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "row-moved", enum.SkillLevelUser, written.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := ownership.Save(ctx, moved, written.Digest); err != nil {
		t.Fatal(err)
	}
	retirement, err := aggregate.NewSkillProposalRetirement("the skill was deleted", sqlNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	err = NewDeletions(db, catalog).DeleteLearned(ctx, readRow, retirement, written.Digest)
	if sqlStatus(err) != 409 {
		t.Fatalf("row-moved delete = %v, want 409", err)
	}
	if _, err := os.Stat(filepath.Join(root, "row-moved", "SKILL.md")); err != nil {
		t.Fatal("a row-moved delete hid the file")
	}
	stored, err := ownership.Get(ctx, enum.SkillRootNusashell, "row-moved")
	if err != nil || stored.Level() != enum.SkillLevelUser {
		t.Fatalf("row after refusal = %v, %v", stored, err)
	}
}

func TestRecoverDeletesRestoresRolledBackRowsAndFinishesCommittedDeletes(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	root := t.TempDir()
	catalog := NewLocal("", root, "", nil)
	write := func(name string) drepo.SkillWritten {
		t.Helper()
		written, err := catalog.Write(ctx, enum.SkillRootNusashell, drepo.SkillDocument{
			Name: name, Description: "Use when testing " + name, Body: "## Steps\n1. read\n2. write",
		}, "")
		if err != nil {
			t.Fatal(err)
		}
		return written
	}
	// A row survives: the database half rolled back, so recovery puts the
	// quarantined file back live.
	kept := write("restore-me")
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "restore-me", enum.SkillLevelAgent, kept.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewOwnership(db).Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	restore, err := catalog.PrepareDelete(ctx, enum.SkillRootNusashell, "restore-me", kept.Digest)
	if err != nil {
		t.Fatal(err)
	}
	// No row survives: the delete committed, so recovery finishes the hidden
	// file and removes its empty directory.
	removed := write("finish-me")
	finish, err := catalog.PrepareDelete(ctx, enum.SkillRootNusashell, "finish-me", removed.Digest)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := catalog.PendingDeletes(ctx, enum.SkillRootNusashell)
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending deletes = %v, %v", pending, err)
	}
	if err := NewDeletions(db, catalog).RecoverDeletes(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "restore-me", "SKILL.md")); err != nil {
		t.Fatalf("the rolled-back file was not restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "finish-me")); !os.IsNotExist(err) {
		t.Fatalf("the committed delete was not finished: %v", err)
	}
	if pending, err := catalog.PendingDeletes(ctx, enum.SkillRootNusashell); err != nil || len(pending) != 0 {
		t.Fatalf("pending after recovery = %v, %v", pending, err)
	}
	_ = restore
	_ = finish
}

func TestSQLDeleteLearnedWritePhaseSurvivesCallerCancellation(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	root := t.TempDir()
	catalog := NewLocal("", root, "", nil)
	written, err := catalog.Write(ctx, enum.SkillRootNusashell, drepo.SkillDocument{
		Name: "cancel-delete", Description: "Use when testing cancellation", Body: "## Steps\n1. read\n2. write",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "cancel-delete", enum.SkillLevelAgent, written.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewOwnership(db).Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	retirement, err := aggregate.NewSkillProposalRetirement("the skill was deleted", sqlNow.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if err := NewDeletions(db, catalog).DeleteLearned(canceled, row, retirement, written.Digest); err != nil {
		t.Fatalf("the delete write phase did not survive cancellation: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "cancel-delete", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("file after canceled caller = %v", err)
	}
	if _, err := NewOwnership(db).Get(ctx, enum.SkillRootNusashell, "cancel-delete"); sqlStatus(err) != 404 {
		t.Fatalf("ownership after canceled caller = %v, want 404", err)
	}
}

// applySQL stores p, applies it at agent level with the given digest, and
// commits the row an apply leaves.
func applySQL(t *testing.T, db *sql.DB, p *aggregate.SkillProposal, digest string, at time.Time) {
	t.Helper()
	ctx := context.Background()
	if err := NewProposals(db).Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	sqlBeginApply(t, NewDecisions(db), p)
	if err := p.AcceptWithDigest("/learned/"+p.Name()+"/SKILL.md", enum.SkillLevelAgent, at, digest); err != nil {
		t.Fatal(err)
	}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, p.Name(), enum.SkillLevelAgent, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewDecisions(db).Commit(ctx, p, row); err != nil {
		t.Fatal(err)
	}
}

func TestSQLRevertOfACreateRemovesItsRowAndHoldsTheName(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	props, decisions := NewProposals(db), NewDecisions(db)
	p := sqlProposal(t, "sprop_rev_create", "release-notes")
	applySQL(t, db, p, "d-applied", sqlNow)

	if seen, _ := props.Seen(ctx, "release-notes", enum.SkillProposalCreate, sqlNow.Add(-time.Hour)); seen {
		t.Fatal("an applied change held its name; the loop must keep improving what it learned")
	}
	row, _ := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "d-applied")
	if err := p.Revert("wrong method", sqlNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := decisions.CommitRevert(ctx, p, row); sqlStatus(err) != 400 {
		t.Fatalf("a reverted create with a row: %v; want 400", err)
	}
	if err := decisions.CommitRevert(ctx, p, nil); err != nil {
		t.Fatalf("revert: %v", err)
	}
	got, err := props.Get(ctx, p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Status() != enum.SkillProposalReverted || got.DismissReason() != "wrong method" || !got.RevertedAt().Equal(sqlNow.Add(time.Hour)) {
		t.Fatalf("revert did not persist: %s %q %v", got.Status(), got.DismissReason(), got.RevertedAt())
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM skill_ownership WHERE name = 'release-notes'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a reverted create left its ownership row")
	}
	if err := decisions.CommitRevert(ctx, p, nil); sqlStatus(err) != 409 {
		t.Fatalf("a second revert: %v; want 409", err)
	}
	if seen, _ := props.Seen(ctx, "release-notes", enum.SkillProposalCreate, sqlNow.Add(30*time.Minute)); !seen {
		t.Fatal("a revert inside the window did not hold the name")
	}
	if seen, _ := props.Seen(ctx, "release-notes", enum.SkillProposalCreate, sqlNow.Add(2*time.Hour)); seen {
		t.Fatal("a revert before the cutoff held the name")
	}
	if seen, _ := props.Seen(ctx, "release-notes", enum.SkillProposalPatch, sqlNow); seen {
		t.Fatal("a reverted create held the name for a patch")
	}
}

func TestSQLRevertOfAPatchRestoresTheRowAndKeepsThePreviousFile(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	props, decisions := NewProposals(db), NewDecisions(db)
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_ownership (root, name, level, digest) VALUES ('nusashell', 'release-notes', 'agent', 'd-before')`); err != nil {
		t.Fatal(err)
	}
	p := sqlPatchProposal(t, "sprop_rev_patch", "release-notes", "d-before")
	if err := p.SetPreviousFile("the file before"); err != nil {
		t.Fatal(err)
	}
	if err := props.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	sqlBeginApply(t, decisions, p)
	if err := p.AcceptWithDigest("/learned/release-notes/SKILL.md", enum.SkillLevelAgent, sqlNow, "d-applied"); err != nil {
		t.Fatal(err)
	}
	applied, _ := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "d-applied")
	if err := decisions.Commit(ctx, p, applied); err != nil {
		t.Fatal(err)
	}
	stored, err := props.Get(ctx, p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if stored.PreviousFile() != "the file before" {
		t.Fatalf("previous file = %q", stored.PreviousFile())
	}
	if err := stored.Revert("", sqlNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := decisions.CommitRevert(ctx, stored, nil); sqlStatus(err) != 400 {
		t.Fatalf("a reverted patch without its row: %v; want 400", err)
	}
	restored, _ := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "d-restored")
	if err := decisions.CommitRevert(ctx, stored, restored); err != nil {
		t.Fatalf("revert: %v", err)
	}
	var digest string
	if err := db.QueryRowContext(ctx, `SELECT digest FROM skill_ownership WHERE name = 'release-notes'`).Scan(&digest); err != nil {
		t.Fatal(err)
	}
	if digest != "d-restored" {
		t.Fatalf("row digest = %q, want the restored file's", digest)
	}
}

func TestSQLRevertRefusesARowThatMovedSinceTheApply(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	p := sqlProposal(t, "sprop_rev_moved", "release-notes")
	applySQL(t, db, p, "d-applied", sqlNow)
	if _, err := db.ExecContext(ctx, `UPDATE skill_ownership SET digest = 'd-owner-edit' WHERE name = 'release-notes'`); err != nil {
		t.Fatal(err)
	}
	if err := p.Revert("", sqlNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := NewDecisions(db).CommitRevert(ctx, p, nil); sqlStatus(err) != 409 {
		t.Fatalf("revert over a moved row: %v; want 409", err)
	}
	got, _ := NewProposals(db).Get(ctx, p.ID())
	if got.Status() != enum.SkillProposalAccepted {
		t.Fatalf("a refused revert wrote the change as %s", got.Status())
	}
}

func TestSQLDeclinedCarriesRevertsByWhenTheyWereReverted(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	props := NewProposals(db)
	reverted := sqlProposal(t, "sprop_declined_revert", "release-notes")
	applySQL(t, db, reverted, "d1", sqlNow)
	if err := reverted.Revert("", sqlNow.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := NewDecisions(db).CommitRevert(ctx, reverted, nil); err != nil {
		t.Fatal(err)
	}
	dismissed := sqlProposal(t, "sprop_declined_dismiss", "deploy-day")
	if err := props.Add(ctx, dismissed); err != nil {
		t.Fatal(err)
	}
	if err := dismissed.Dismiss("too narrow", sqlNow.Add(2*time.Hour), true); err != nil {
		t.Fatal(err)
	}
	if err := NewDecisions(db).Commit(ctx, dismissed, nil); err != nil {
		t.Fatal(err)
	}
	standing := sqlProposal(t, "sprop_declined_standing", "standing")
	applySQL(t, db, standing, "d2", sqlNow.Add(4*time.Hour))

	got, err := props.Declined(ctx, sqlNow, 5)
	if err != nil {
		t.Fatal(err)
	}
	// The revert's own time orders it, not when its change was applied.
	if len(got) != 2 || got[0].ID() != reverted.ID() || got[1].ID() != dismissed.ID() {
		ids := []string{}
		for _, p := range got {
			ids = append(ids, p.ID())
		}
		t.Fatalf("declined = %v, want the revert then the dismissal", ids)
	}
	if got, _ := props.Declined(ctx, sqlNow.Add(150*time.Minute), 5); len(got) != 1 || got[0].ID() != reverted.ID() {
		t.Fatalf("the window cut the revert by its apply time, not its revert time")
	}
}

func TestSQLMigrationClosesPendingProposalsAsRetirements(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	// Replay the migration's data step on a row written as pending.
	p := sqlProposal(t, "sprop_mig_pending", "release-notes")
	if err := NewProposals(db).Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	body, err := migration.Files.ReadFile("0036_skill_auto_apply.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, update, ok := strings.Cut(string(body), "UPDATE skill_proposals")
	if !ok {
		t.Fatal("the migration has no data step")
	}
	if _, err := db.ExecContext(ctx, "UPDATE skill_proposals"+update); err != nil {
		t.Fatal(err)
	}
	got, err := NewProposals(db).Get(ctx, p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Status() != enum.SkillProposalDismissed || got.DecidedOpen() || !strings.HasPrefix(got.DismissReason(), aggregate.SupersededReasonPrefix) {
		t.Fatalf("pending row became %s open=%v %q", got.Status(), got.DecidedOpen(), got.DismissReason())
	}
	if seen, _ := NewProposals(db).Seen(ctx, "release-notes", enum.SkillProposalCreate, sqlNow); seen {
		t.Fatal("a migrated pending row still holds its name")
	}
}

// The manifest columns round-trip: a proposal's supporting files survive the
// store, and a committed patch's pre-image — SKILL.md plus the files it
// replaced — comes back exactly, which is what a revert restores from.
func TestSQLProposalManifestRoundTrip(t *testing.T) {
	db := openSQL(t)
	props, decisions := NewProposals(db), NewDecisions(db)
	ctx := context.Background()
	files := []valueobject.SkillFile{
		{Path: "references/api.md", Content: "api notes"},
		{Path: "scripts/run.sh", Content: "echo run"},
	}
	p, err := aggregate.NewSkillProposal("sprop_manifest", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		Files:        files,
	}, sqlNow)
	if err != nil {
		t.Fatalf("proposal: %v", err)
	}
	if err := props.Add(ctx, p); err != nil {
		t.Fatalf("add: %v", err)
	}
	got, err := props.Get(ctx, p.ID())
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(got.Files()) != len(files) {
		t.Fatalf("files = %v, want %v", got.Files(), files)
	}
	for i, f := range files {
		if got.Files()[i] != f {
			t.Errorf("file %d = %+v, want %+v", i, got.Files()[i], f)
		}
	}
	// The commit path stores the manifest and its pre-image together.
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_ownership (root, name, level, digest) VALUES ('nusashell', 'manifest-skill', 'agent', 'd1')`); err != nil {
		t.Fatal(err)
	}
	patch, err := aggregate.NewSkillProposal("sprop_manifest_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "manifest-skill", Description: "Use when writing manifest-skill",
		Body:         "## Steps\n1. read the log\n2. group by area and week",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
		TargetName:   "manifest-skill", TargetDigest: "d1", TargetLevel: enum.SkillLevelAgent,
		Files: files,
	}, sqlNow)
	if err != nil {
		t.Fatalf("patch proposal: %v", err)
	}
	if err := patch.SetPreviousFile("---\nname: manifest-skill\n---\nold bytes\n"); err != nil {
		t.Fatal(err)
	}
	if err := patch.SetPreviousFiles(map[string]string{"references/old.md": "old pre-image"}); err != nil {
		t.Fatal(err)
	}
	if err := props.Add(ctx, patch); err != nil {
		t.Fatalf("add patch: %v", err)
	}
	sqlBeginApply(t, decisions, patch)
	if err := patch.AcceptWithDigest("nusashell/manifest-skill/SKILL.md", enum.SkillLevelAgent, sqlNow, "dw"); err != nil {
		t.Fatal(err)
	}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "manifest-skill", enum.SkillLevelAgent, "dw")
	if err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, patch, row); err != nil {
		t.Fatalf("commit: %v", err)
	}
	stored, err := props.Get(ctx, patch.ID())
	if err != nil {
		t.Fatalf("get patch: %v", err)
	}
	if len(stored.Files()) != len(files) {
		t.Fatalf("stored files = %v", stored.Files())
	}
	prev := stored.PreviousFiles()
	if len(prev) != 1 || prev["references/old.md"] != "old pre-image" {
		t.Fatalf("previous files = %v", prev)
	}
	if stored.PreviousFile() != "---\nname: manifest-skill\n---\nold bytes\n" {
		t.Fatalf("previous file = %q", stored.PreviousFile())
	}
}

// The historical row a released build wrote — an accepted patch whose body
// still opens with the frontmatter the writer rendered from the row's own
// name and description — fails hydration, naming the row, and reads
// cleanly after migration 0046's repair strips the duplicated block. The
// repair is data, not schema, so the test opens the current schema and
// applies the migration's own SQL to stand in for the upgrade.
func TestSQLChangesNamesABrokenRowAndReadsTheRepairedOne(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "n.db")
	name, desc := "release-notes", "Use when writing release notes"
	body := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n## Steps\n1. read the log\n2. group by area and week"
	previous := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n## Steps\n1. read the log\n2. group by area\n"

	db, err := store.Open(ctx, path, migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_proposals
		(id, op, kind, name, description, body, reason, evidence, evidence_kind,
		 target_name, target_digest, target_level, status, accepted_path, accepted_level,
		 previous_file, created_at, decided_at, decided_open)
		VALUES('sprop_embedded','patch','method',?, ?, ?, 'revert test',
		 'write release notes like the last one','quote',
		 ?, 'abc123', 'agent', 'accepted', 'nusashell/release-notes/SKILL.md', 'agent',
		 ?, 1700000000, 1700000001, 1)`,
		name, desc, body, name, previous); err != nil {
		t.Fatal(err)
	}
	// The audit read fails on the stored shape, and the error names the row
	// so the log can find it.
	if _, err := NewProposals(db).Changes(ctx, 10); err == nil || !strings.Contains(err.Error(), "sprop_embedded") {
		t.Fatalf("changes before migration: %v; want an error naming sprop_embedded", err)
	}

	repair, err := fs.ReadFile(migration.Files, "0046_skill_proposal_body_frontmatter.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, string(repair)); err != nil {
		t.Fatalf("repair migration: %v", err)
	}
	changes, err := NewProposals(db).Changes(ctx, 10)
	if err != nil {
		t.Fatalf("changes after repair: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %d, want the one repaired row", len(changes))
	}
	p := changes[0]
	if p.ID() != "sprop_embedded" || p.Name() != name || p.Description() != desc ||
		p.Status() != enum.SkillProposalAccepted || p.PreviousFile() != previous {
		t.Fatalf("repaired row drifted: %s %q %q %s", p.ID(), p.Name(), p.Description(), p.Status())
	}
	if !strings.HasPrefix(p.Body(), "## Steps") {
		t.Fatalf("body still carries the stored frontmatter: %q", p.Body()[:60])
	}
}

// Every committed write on the SQL-backed stores announces itself once —
// always an empty id, the screens re-read the whole suggestion, ownership,
// and decision state — while a refused write announces nothing.
func TestSQLChangeNotices(t *testing.T) {
	db := openSQL(t)
	props, rows, decisions := NewProposals(db), NewOwnership(db), NewDecisions(db)
	ctx := context.Background()
	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	onChange := func(id string, deleted bool) { got = append(got, notice{id, deleted}) }
	props.OnChange(onChange)
	rows.OnChange(onChange)
	decisions.OnChange(onChange)
	bulk := notice{"", false}

	// Proposals.Add announces once; a duplicate add is refused silently.
	p := sqlProposal(t, "sprop_n1", "release-notes")
	if err := props.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := props.Add(ctx, p); sqlStatus(err) != 409 {
		t.Fatalf("duplicate add = %v, want 409", err)
	}
	if len(got) != 1 || got[0] != bulk {
		t.Fatalf("proposal notices = %+v", got)
	}

	// Ownership.Save announces on insert and on a compare-and-swap update;
	// a stale or repeated write is refused silently.
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "own-a", enum.SkillLevelAgent, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if err := rows.Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	if err := rows.Save(ctx, row, ""); sqlStatus(err) != 409 {
		t.Fatalf("second insert = %v, want 409", err)
	}
	flipped, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "own-a", enum.SkillLevelUser, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if err := rows.Save(ctx, flipped, "stale"); sqlStatus(err) != 409 {
		t.Fatalf("stale ownership write = %v, want 409", err)
	}
	if err := rows.Save(ctx, flipped, "d1"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[1] != bulk || got[2] != bulk {
		t.Fatalf("ownership notices = %+v", got)
	}

	// Decisions announce on BeginApply and Commit; a refused begin and a
	// re-commit announce nothing.
	if err := decisions.BeginApply(ctx, sqlProposal(t, "sprop_ghost", "ghost-skill")); sqlStatus(err) != 409 {
		t.Fatalf("begin apply of a missing proposal = %v, want 409", err)
	}
	sqlBeginApply(t, decisions, p)
	if err := p.Accept("/skills/release-notes/SKILL.md", enum.SkillLevelAgent, sqlNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	commitRow, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "dw")
	if err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, p, commitRow); err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, p, commitRow); sqlStatus(err) != 409 {
		t.Fatalf("re-commit = %v, want 409", err)
	}
	if len(got) != 5 || got[3] != bulk || got[4] != bulk {
		t.Fatalf("decision notices = %+v", got)
	}
}

// sqlMergeProposal builds an admitted merge: the survivor is the target at
// agent level and every source is a learned skill the pass read. The sources
// carry only admission data — File and Files stay empty until apply records
// the pre-image.
func sqlMergeProposal(t *testing.T, id, name string, sources ...aggregate.SkillProposalSource) *aggregate.SkillProposal {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalMerge, Kind: enum.SkillKindMethod,
		Name: name, Description: "Use when merging the " + name + " notes",
		Body:     "## Steps\n1. read `merged.csv`\n2. group by area",
		Evidence: name, EvidenceKind: enum.SkillEvidenceRead,
		Reason:     "the sources are the same class",
		TargetName: name, TargetDigest: "d-target-" + name, TargetLevel: enum.SkillLevelAgent,
		Sources: sources,
	}, sqlNow)
	if err != nil {
		t.Fatalf("merge proposal %s: %v", id, err)
	}
	return p
}

// sqlDeleteProposal builds an admitted delete: the target is the skill
// itself, and its one source record carries the same name and digest.
func sqlDeleteProposal(t *testing.T, id, name string) *aggregate.SkillProposal {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalDelete, Kind: enum.SkillKindMethod,
		Name: name, Description: "the removed skill's own description",
		Body:     "the removed skill's own body",
		Evidence: name, EvidenceKind: enum.SkillEvidenceRead,
		Reason:     "the procedure is stale",
		TargetName: name, TargetDigest: "d-target-" + name, TargetLevel: enum.SkillLevelAgent,
		Sources: []aggregate.SkillProposalSource{{Name: name, Digest: "d-target-" + name, Path: "nusashell/" + name}},
	}, sqlNow)
	if err != nil {
		t.Fatalf("delete proposal %s: %v", id, err)
	}
	return p
}

// sqlMergeSources builds the two-source record a merge admits, with paths
// like the catalog resolved them.
func sqlMergeSources(name string) []aggregate.SkillProposalSource {
	return []aggregate.SkillProposalSource{
		{Name: name + "-src-a", Digest: "d-" + name + "-src-a", Path: "nusashell/" + name + "-src-a"},
		{Name: name + "-src-b", Digest: "d-" + name + "-src-b", Path: "nusashell/" + name + "-src-b"},
	}
}

// sqlRecordPreimages writes the write-ahead records apply stores before the
// filesystem write: the survivor's or patch's previous manifest, and every
// merge source's or delete target's exact bytes and supporting files.
func sqlRecordPreimages(t *testing.T, p *aggregate.SkillProposal) {
	t.Helper()
	if p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge {
		if err := p.SetPreviousFile("---\nname: " + p.Name() + "\n---\nthe bytes " + p.Name() + " had\n"); err != nil {
			t.Fatal(err)
		}
		if err := p.SetPreviousFiles(map[string]string{"references/old.md": "the supporting bytes " + p.Name() + " had"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range p.Sources() {
		if err := p.RecordSourcePreimage(s.Name,
			"---\nname: "+s.Name+"\n---\nthe bytes "+s.Name+" had\n",
			map[string]string{"references/" + s.Name + ".md": "the supporting bytes " + s.Name + " had"}); err != nil {
			t.Fatal(err)
		}
	}
}

// sqlInsertOwnership writes the ownership row a decision's commit reads as
// its precondition.
func sqlInsertOwnership(t *testing.T, db *sql.DB, name, digest string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		`INSERT INTO skill_ownership (root, name, level, digest) VALUES ('nusashell', ?, 'agent', ?)`, name, digest); err != nil {
		t.Fatal(err)
	}
}

// sqlCommitAccepted commits an accepted proposal whose preconditions — the
// ownership rows the change was read against — the caller already wrote.
// It returns the row the commit carries, nil for a delete.
func sqlCommitAccepted(t *testing.T, db *sql.DB, p *aggregate.SkillProposal, at time.Time, digest string) {
	t.Helper()
	ctx := context.Background()
	if err := p.AcceptWithDigest("/learned/"+p.Name()+"/SKILL.md", enum.SkillLevelAgent, at, digest); err != nil {
		t.Fatal(err)
	}
	var row *aggregate.SkillOwnership
	if p.Op() != enum.SkillProposalDelete {
		name := p.Name()
		if p.Op() == enum.SkillProposalPatch || p.Op() == enum.SkillProposalMerge {
			name = p.TargetName()
		}
		var err error
		row, err = aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, enum.SkillLevelAgent, digest)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := NewDecisions(db).Commit(ctx, p, row); err != nil {
		t.Fatalf("commit %s: %v", p.ID(), err)
	}
}

// sqlCommitPreconditions writes the ownership rows an accepted merge,
// patch, or delete's commit transaction reads: the survivor or target at
// the digest the change was admitted against, and for a merge every removed
// source at its own.
func sqlCommitPreconditions(t *testing.T, db *sql.DB, p *aggregate.SkillProposal) {
	t.Helper()
	if p.Op() == enum.SkillProposalCreate {
		return
	}
	sqlInsertOwnership(t, db, p.TargetName(), p.TargetDigest())
	if p.Op() == enum.SkillProposalMerge {
		for _, s := range p.Sources() {
			sqlInsertOwnership(t, db, s.Name, s.Digest)
		}
	}
}

// sqlRevert records the owner's revert of an accepted change and commits the
// ownership rows it leaves: the restored skill for a rewrite or delete, none
// for a create.
func sqlRevert(t *testing.T, db *sql.DB, p *aggregate.SkillProposal, at time.Time) {
	t.Helper()
	if err := p.Revert("the owner wants it back", at); err != nil {
		t.Fatal(err)
	}
	var row *aggregate.SkillOwnership
	if p.Op() != enum.SkillProposalCreate {
		var err error
		row, err = aggregate.NewSkillOwnership(enum.SkillRootNusashell, p.TargetName(), enum.SkillLevelAgent, "d-restored-"+p.Name())
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := NewDecisions(db).CommitRevert(context.Background(), p, row); err != nil {
		t.Fatalf("commit revert %s: %v", p.ID(), err)
	}
}

// sqlDriveStatus stores p and walks it to the wanted status through the same
// repository calls the apply path makes, and answers the proposal state the
// last write left — what a fresh read must equal.
func sqlDriveStatus(t *testing.T, db *sql.DB, p *aggregate.SkillProposal, status enum.SkillProposalStatus) *aggregate.SkillProposal {
	t.Helper()
	ctx := context.Background()
	props := NewProposals(db)
	if err := props.Add(ctx, p); err != nil {
		t.Fatalf("add %s: %v", p.ID(), err)
	}
	at := sqlNow.Add(time.Hour)
	switch status {
	case enum.SkillProposalPending:
		return p
	case enum.SkillProposalDismissed:
		if err := p.Dismiss("not needed", at, true); err != nil {
			t.Fatal(err)
		}
		if err := NewDecisions(db).Commit(ctx, p, nil); err != nil {
			t.Fatalf("commit dismissal %s: %v", p.ID(), err)
		}
		return p
	case enum.SkillProposalApplying:
		sqlRecordPreimages(t, p)
		sqlBeginApply(t, NewDecisions(db), p)
		return p
	case enum.SkillProposalAccepted, enum.SkillProposalReverted:
		// Drive the stored copy: pre-images and markers mutate the row the
		// way apply.go mutates its read, and the commit writes the decision.
		stored, err := props.Get(ctx, p.ID())
		if err != nil {
			t.Fatal(err)
		}
		sqlRecordPreimages(t, stored)
		sqlBeginApply(t, NewDecisions(db), stored)
		sqlCommitPreconditions(t, db, stored)
		sqlCommitAccepted(t, db, stored, at, "d-applied-"+stored.Name())
		if status == enum.SkillProposalReverted {
			sqlRevert(t, db, stored, sqlNow.Add(2*time.Hour))
		}
		return stored
	default:
		t.Fatalf("no driver for status %s", status)
		return nil
	}
}

// sqlAssertRoundTrip checks the fields a stored merge or delete must read
// back exactly: the source records with their pre-images, the manifest
// pre-image, and every decision field.
func sqlAssertRoundTrip(t *testing.T, want, got *aggregate.SkillProposal) {
	t.Helper()
	if got.Op() != want.Op() || got.Name() != want.Name() || got.Status() != want.Status() {
		t.Fatalf("round trip drifted: %s %s %s, want %s %s %s",
			got.Op(), got.Name(), got.Status(), want.Op(), want.Name(), want.Status())
	}
	if !reflect.DeepEqual(want.Sources(), got.Sources()) {
		t.Fatalf("sources = %+v, want %+v", got.Sources(), want.Sources())
	}
	if got.PreviousFile() != want.PreviousFile() {
		t.Fatalf("previous file = %q, want %q", got.PreviousFile(), want.PreviousFile())
	}
	if !reflect.DeepEqual(want.PreviousFiles(), got.PreviousFiles()) {
		t.Fatalf("previous files = %v, want %v", got.PreviousFiles(), want.PreviousFiles())
	}
	if got.AcceptedPath() != want.AcceptedPath() || got.AcceptedLevel() != want.AcceptedLevel() ||
		got.AcceptedDigest() != want.AcceptedDigest() || got.DismissReason() != want.DismissReason() ||
		got.DecidedOpen() != want.DecidedOpen() {
		t.Fatalf("decision fields drifted: %q %s %q %q open=%v",
			got.AcceptedPath(), got.AcceptedLevel(), got.AcceptedDigest(), got.DismissReason(), got.DecidedOpen())
	}
	if !got.DecidedAt().Equal(want.DecidedAt()) || !got.RevertedAt().Equal(want.RevertedAt()) || !got.CreatedAt().Equal(want.CreatedAt()) {
		t.Fatalf("timestamps drifted: decided %v/%v reverted %v/%v created %v/%v",
			got.DecidedAt(), want.DecidedAt(), got.RevertedAt(), want.RevertedAt(), got.CreatedAt(), want.CreatedAt())
	}
}

// A stored merge or delete must hydrate in every status it can hold: the
// constructor judges the source records, so they have to reach it — the bug
// this covers read them back only after construction and refused every
// stored merge and delete.
func TestSQLMergeAndDeleteSourcesRoundTripInEveryStatus(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	props := NewProposals(db)
	statuses := []enum.SkillProposalStatus{
		enum.SkillProposalPending, enum.SkillProposalApplying, enum.SkillProposalAccepted,
		enum.SkillProposalDismissed, enum.SkillProposalReverted,
	}
	for _, status := range statuses {
		t.Run("merge-"+string(status), func(t *testing.T) {
			name := "merge-" + string(status)
			p := sqlMergeProposal(t, "sprop_"+name, name, sqlMergeSources(name)...)
			want := sqlDriveStatus(t, db, p, status)
			got, err := props.Get(ctx, p.ID())
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			sqlAssertRoundTrip(t, want, got)
		})
		t.Run("delete-"+string(status), func(t *testing.T) {
			name := "delete-" + string(status)
			p := sqlDeleteProposal(t, "sprop_"+name, name)
			want := sqlDriveStatus(t, db, p, status)
			got, err := props.Get(ctx, p.ID())
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			sqlAssertRoundTrip(t, want, got)
		})
	}
}

// The audit reads answer a library holding every op at once: Changes lists
// each applied change — standing or reverted — Declined lists the reverted
// and the refused, and Get hydrates each by id with its sources intact.
func TestSQLChangesDeclinedAndGetAnswerMixedOps(t *testing.T) {
	db := openSQL(t)
	ctx := context.Background()
	props := NewProposals(db)

	create := sqlProposal(t, "sprop_ch_create", "ch-create")
	patch := sqlPatchProposal(t, "sprop_ch_patch", "ch-patch", "d-ch-patch-target")
	merge := sqlMergeProposal(t, "sprop_ch_merge", "ch-merge", sqlMergeSources("ch-merge")...)
	deleted := sqlDeleteProposal(t, "sprop_ch_delete", "ch-delete")
	refused := sqlProposal(t, "sprop_ch_refused", "ch-refused")

	// Every applied op lands through the same drive; the delete is then
	// reverted so it stands in both audit lists.
	driven := map[string]*aggregate.SkillProposal{}
	for _, p := range []*aggregate.SkillProposal{create, patch, merge, deleted} {
		driven[p.ID()] = sqlDriveStatus(t, db, p, enum.SkillProposalAccepted)
	}
	sqlRevert(t, db, driven["sprop_ch_delete"], sqlNow.Add(2*time.Hour))
	if err := props.Add(ctx, refused); err != nil {
		t.Fatal(err)
	}
	if err := refused.Dismiss("too narrow", sqlNow.Add(30*time.Minute), true); err != nil {
		t.Fatal(err)
	}
	if err := NewDecisions(db).Commit(ctx, refused, nil); err != nil {
		t.Fatal(err)
	}

	changes, err := props.Changes(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	// All four decided-at times are equal, so id descending is the order.
	wantOrder := []string{"sprop_ch_patch", "sprop_ch_merge", "sprop_ch_delete", "sprop_ch_create"}
	if len(changes) != len(wantOrder) {
		t.Fatalf("changes = %d rows, want %d", len(changes), len(wantOrder))
	}
	for i, id := range wantOrder {
		if changes[i].ID() != id {
			t.Fatalf("changes[%d] = %s, want %s", i, changes[i].ID(), id)
		}
	}
	ops := map[string]enum.SkillProposalOp{}
	for _, p := range changes {
		ops[p.ID()] = p.Op()
	}
	if ops["sprop_ch_merge"] != enum.SkillProposalMerge || ops["sprop_ch_delete"] != enum.SkillProposalDelete ||
		ops["sprop_ch_create"] != enum.SkillProposalCreate || ops["sprop_ch_patch"] != enum.SkillProposalPatch {
		t.Fatalf("ops did not round-trip: %v", ops)
	}
	// The merge's sources and the delete's one source record hydrate too.
	for _, p := range changes {
		switch p.Op() {
		case enum.SkillProposalMerge:
			if len(p.Sources()) != 2 || p.Sources()[0].Name != "ch-merge-src-a" || p.Sources()[1].Name != "ch-merge-src-b" {
				t.Fatalf("merge sources = %+v", p.Sources())
			}
		case enum.SkillProposalDelete:
			if len(p.Sources()) != 1 || p.Sources()[0].Name != "ch-delete" || p.Sources()[0].Digest != p.TargetDigest() {
				t.Fatalf("delete sources = %+v", p.Sources())
			}
		}
	}

	declined, err := props.Declined(ctx, sqlNow, 10)
	if err != nil {
		t.Fatal(err)
	}
	// The revert orders by when it was reverted; the refusal by its decision.
	if len(declined) != 2 || declined[0].ID() != "sprop_ch_delete" || declined[1].ID() != "sprop_ch_refused" {
		ids := []string{}
		for _, p := range declined {
			ids = append(ids, p.ID())
		}
		t.Fatalf("declined = %v, want the revert then the refusal", ids)
	}

	for _, id := range []string{"sprop_ch_create", "sprop_ch_patch", "sprop_ch_merge", "sprop_ch_delete", "sprop_ch_refused"} {
		got, err := props.Get(ctx, id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if got.ID() != id {
			t.Fatalf("get %s answered %s", id, got.ID())
		}
	}
}
