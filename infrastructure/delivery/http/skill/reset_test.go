package skill

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

// resetSummaryOf reads the page's reset block — the counts the confirm
// dialog shows and the availability that enables it.
func resetSummaryOf(t *testing.T, rec *httptest.ResponseRecorder) struct {
	LearnedSkills int  `json:"learnedSkills"`
	Proposals     int  `json:"proposals"`
	Available     bool `json:"available"`
} {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("the page answered %d: %s", rec.Code, rec.Body)
	}
	var doc struct {
		Reset struct {
			LearnedSkills int  `json:"learnedSkills"`
			Proposals     int  `json:"proposals"`
			Available     bool `json:"available"`
		} `json:"reset"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("the page is not JSON: %v — %s", err, rec.Body)
	}
	return doc.Reset
}

func resetResultOf(t *testing.T, rec *httptest.ResponseRecorder) struct {
	RemovedSkills    int `json:"removedSkills"`
	RemovedProposals int `json:"removedProposals"`
} {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("the reset answered %d: %s", rec.Code, rec.Body)
	}
	var doc struct {
		RemovedSkills    int `json:"removedSkills"`
		RemovedProposals int `json:"removedProposals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("the reset is not JSON: %v — %s", err, rec.Body)
	}
	return doc
}

func sqlCount(t *testing.T, db *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(context.Background(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The collection DELETE is the learned library's whole reset through the
// real wiring: every discoverable nusashell skill directory — including one
// an owner global shadows — the .archive debris, every nusashell ownership
// row, and every proposal row pending or decided. The owner's own roots
// survive untouched, and the page's reset block reports what remains.
func TestDeleteSkillsCollectionResetsTheLearnedLibrary(t *testing.T) {
	home := t.TempDir()
	nusashell := t.TempDir()
	builtin := t.TempDir()
	r, db := skillsRouter(t, home, nusashell, builtin)
	ctx := context.Background()

	writeSkillFile(t, nusashell, "alpha", "Use when testing alpha", "## Steps\n1. go")
	writeSkillFile(t, nusashell, "shared-name", "Use when testing shared", "## Steps\n1. go")
	writeSkillFile(t, filepath.Join(home, ".agents", "skills"), "shared-name", "Use when the owner tests shared", "## Steps\n1. owner")
	writeSkillFile(t, filepath.Join(home, ".agents", "skills"), "owner-only", "Use when the owner tests alone", "## Steps\n1. owner")
	writeSkillFile(t, builtin, "built-in", "Use when testing builtin", "## Steps\n1. go")
	if err := os.MkdirAll(filepath.Join(nusashell, ".archive", "old-one"), 0755); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"alpha", "shared-name"} {
		row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, name, enum.SkillLevelAgent, "d-"+name)
		if err != nil {
			t.Fatal(err)
		}
		if err := reposkill.NewOwnership(db).Save(ctx, row, ""); err != nil {
			t.Fatal(err)
		}
	}
	proposalIn := func(name, desc string) aggregate.SkillProposalInput {
		return aggregate.SkillProposalInput{
			Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod, Name: name,
			Description: desc, Body: "## One\n1. read\n## Two\n2. write",
			Evidence: "owner asked twice", EvidenceKind: enum.SkillEvidenceQuote,
		}
	}
	pending, err := aggregate.NewSkillProposal("sprop_p", proposalIn("alpha", "Use when proposing alpha"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := reposkill.NewProposals(db).Add(ctx, pending); err != nil {
		t.Fatal(err)
	}
	decided, err := aggregate.NewSkillProposal("sprop_d", proposalIn("beta", "Use when proposing beta"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := reposkill.NewProposals(db).Add(ctx, decided); err != nil {
		t.Fatal(err)
	}
	if err := decided.Dismiss("too narrow", time.Now(), true); err != nil {
		t.Fatal(err)
	}
	if err := reposkill.NewDecisions(db).Commit(ctx, decided, nil); err != nil {
		t.Fatal(err)
	}

	sum := resetSummaryOf(t, get(t, r, "/api/skills"))
	if sum.LearnedSkills != 2 || sum.Proposals != 2 || !sum.Available {
		t.Fatalf("reset summary = %+v, want 2 skills, 2 proposals, available", sum)
	}

	result := resetResultOf(t, deleteReq(t, r, "/api/skills", ""))
	if result.RemovedSkills != 2 || result.RemovedProposals != 2 {
		t.Fatalf("reset result = %+v, want 2 skills and 2 proposals", result)
	}
	if _, err := os.Lstat(nusashell); !os.IsNotExist(err) {
		t.Fatal("the learned root survived the reset")
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(nusashell), ".skills-reset-quarantine")); !os.IsNotExist(err) {
		t.Fatal("the quarantine marker survived the reset")
	}
	if n := sqlCount(t, db, `SELECT COUNT(*) FROM skill_proposals`); n != 0 {
		t.Fatalf("%d proposal rows survived", n)
	}
	if n := sqlCount(t, db, `SELECT COUNT(*) FROM skill_ownership`); n != 0 {
		t.Fatalf("%d ownership rows survived", n)
	}

	// The page now reports nothing left to reset, and the surviving roots —
	// the owner's globals, the one that shadowed a learned name included,
	// and the builtin — still list.
	sum = resetSummaryOf(t, get(t, r, "/api/skills"))
	if sum.Available || sum.LearnedSkills != 0 || sum.Proposals != 0 {
		t.Fatalf("summary after reset = %+v, want nothing available", sum)
	}
	rows := rowsOf(t, get(t, r, "/api/skills"))
	names := map[string]string{}
	for _, row := range rows {
		names[row["name"].(string)] = row["source"].(string)
	}
	if names["shared-name"] != "global" || names["owner-only"] != "global" || names["built-in"] != "builtin" {
		t.Fatalf("the surviving catalog = %v", names)
	}
	if _, ok := names["alpha"]; ok {
		t.Fatal("a learned skill survived the reset")
	}

	// The reset is idempotent: an empty library answers zero counts.
	result = resetResultOf(t, deleteReq(t, r, "/api/skills", ""))
	if result.RemovedSkills != 0 || result.RemovedProposals != 0 {
		t.Fatalf("second reset = %+v, want zero counts", result)
	}
}

// The page's reset block on an untouched install: nothing learned, nothing
// proposed, and the action stays unavailable — the dialog never offers a
// wipe of nothing.
func TestSkillsPageResetBlockOnAnEmptyLibrary(t *testing.T) {
	r, _ := skillsRouter(t, t.TempDir(), t.TempDir(), t.TempDir())
	sum := resetSummaryOf(t, get(t, r, "/api/skills"))
	if sum.Available || sum.LearnedSkills != 0 || sum.Proposals != 0 {
		t.Fatalf("summary = %+v, want nothing available", sum)
	}
	result := resetResultOf(t, deleteReq(t, r, "/api/skills", ""))
	if result.RemovedSkills != 0 || result.RemovedProposals != 0 {
		t.Fatalf("reset on an empty library = %+v", result)
	}
}

// The write gate reaches the wire: with a reset's quarantine marker
// standing, an ordinary write refuses 409 until the reset — the one caller
// allowed under the marker — settles it.
func TestSkillWritesRefuseWhileAResetIsUnsettled(t *testing.T) {
	home := t.TempDir()
	nusashell := t.TempDir()
	r, db := skillsRouter(t, home, nusashell, t.TempDir())
	ctx := context.Background()
	writeSkillFile(t, nusashell, "alpha", "Use when testing alpha", "## Steps\n1. go")
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "alpha", enum.SkillLevelAgent, "d-alpha")
	if err != nil {
		t.Fatal(err)
	}
	if err := reposkill.NewOwnership(db).Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	// The crash point: the live root already stands as the quarantine, so the
	// catalog no longer lists alpha — the gate refuses before any read anyway.
	quarantine := filepath.Join(filepath.Dir(nusashell), ".skills-reset-quarantine")
	if err := os.Rename(nusashell, quarantine); err != nil {
		t.Fatal(err)
	}

	rec := post(t, r, "/api/skills/alpha/level", `{"level":"user","digest":"d-alpha"}`)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "reset") {
		t.Fatalf("a level move over a standing marker answered %d: %s", rec.Code, rec.Body)
	}
	// The summary still answers — the owner can always retry the reset.
	if sum := resetSummaryOf(t, get(t, r, "/api/skills")); !sum.Available {
		t.Fatalf("summary over a standing marker = %+v, want available", sum)
	}
	// The reset itself is the settlement: it finishes the marker.
	result := resetResultOf(t, deleteReq(t, r, "/api/skills", ""))
	if result.RemovedSkills != 1 || result.RemovedProposals != 0 {
		t.Fatalf("reset over a standing marker = %+v, want the quarantined skill", result)
	}
	// Writes flow again once the marker is settled: the reset took the
	// ownership row with it, so the learned skill earns a fresh one the way
	// an accepted change would.
	writeSkillFile(t, nusashell, "alpha", "Use when testing alpha", "## Steps\n1. go again")
	row, err = aggregate.NewSkillOwnership(enum.SkillRootNusashell, "alpha", enum.SkillLevelAgent, "d-alpha-2")
	if err != nil {
		t.Fatal(err)
	}
	if err := reposkill.NewOwnership(db).Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	digest := rowByName(t, rowsOf(t, get(t, r, "/api/skills")), "alpha")["digest"].(string)
	rec = post(t, r, "/api/skills/alpha/level", `{"level":"user","digest":"`+digest+`"}`)
	if rec.Code != 204 {
		t.Fatalf("a level move after settlement answered %d: %s", rec.Code, rec.Body)
	}
}
