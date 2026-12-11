package skill

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appskill "github.com/jahrulnr/nusashell/application/skill"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

func changeRows(t *testing.T, rec *httptest.ResponseRecorder) []map[string]any {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("the changes answered %d: %s", rec.Code, rec.Body)
	}
	var doc struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("the changes are not JSON: %v", err)
	}
	return doc.Data
}

// The loop applies a patch through the real stores, the page lists it with the
// file it wrote and the one it replaced, and the owner's revert puts the old
// bytes back, after which the change reads reverted and is not revertable.
func TestTheOwnerReadsAnAppliedChangeAndRevertsIt(t *testing.T) {
	ctx := context.Background()
	home, nusashell, builtin := t.TempDir(), t.TempDir(), t.TempDir()
	r, db := skillsRouter(t, home, nusashell, builtin)
	before := writeSkillFile(t, nusashell, "deploy-day", "Use when deploying", "## Steps\n1. check the calendar\n2. deploy")
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "deploy-day", enum.SkillLevelAgent, valueobject.SkillDigest(before))
	if err != nil {
		t.Fatal(err)
	}
	if err := reposkill.NewOwnership(db).Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	p, err := aggregate.NewSkillProposal("sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "deploy-day", Description: "Use when deploying",
		Body: "## Steps\n1. check the calendar\n2. tell the room\n3. deploy", Evidence: "tell the room first",
		EvidenceKind: enum.SkillEvidenceQuote, EvidenceAt: time.Date(2026, 11, 26, 9, 30, 0, 0, time.UTC),
		Reason:     "the owner corrected the order",
		TargetName: "deploy-day", TargetDigest: valueobject.SkillDigest(before), TargetLevel: enum.SkillLevelAgent,
	}, time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	catalog := reposkill.NewLocal(home, nusashell, builtin, nil)
	_, digest, err := catalog.Render(aggregateDoc(p))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetFileState(digest); err != nil {
		t.Fatal(err)
	}
	props := reposkill.NewProposals(db)
	if err := props.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	deps := appskill.ApplyDeps{
		Proposals: props, Decisions: reposkill.NewDecisions(db), Ownership: reposkill.NewOwnership(db),
		Catalog: catalog, Writer: catalog, Budget: 32768, Folders: oneWorkspace{},
	}
	if err := appskill.Apply(ctx, deps, p, "", time.Date(2026, 11, 26, 12, 1, 0, 0, time.UTC)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	applied, err := os.ReadFile(filepath.Join(nusashell, "deploy-day", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}

	rows := changeRows(t, get(t, r, "/api/skill-changes"))
	if len(rows) != 1 {
		t.Fatalf("changes = %v, want the one applied", rows)
	}
	c := rows[0]
	if c["id"] != "sprop_patch" || c["skill"] != "deploy-day" || c["op"] != "patch" || c["status"] != "applied" ||
		c["revertable"] != true || c["revertBlock"] != "" || c["revertedAt"] != nil || c["reason"] != "the owner corrected the order" {
		t.Fatalf("the change reads %v", c)
	}
	if ev, ok := c["evidence"].(map[string]any); !ok || ev["kind"] != "quote" || ev["quote"] != "tell the room first" || ev["date"] == nil {
		t.Fatalf("evidence = %v", c["evidence"])
	}

	rec := get(t, r, "/api/skill-changes/sprop_patch")
	if rec.Code != 200 {
		t.Fatalf("read answered %d: %s", rec.Code, rec.Body)
	}
	var read map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &read); err != nil {
		t.Fatal(err)
	}
	if read["file"] != string(applied) || read["previousFile"] != before || read["status"] != "applied" {
		t.Fatalf("the read does not carry both files: %v", read)
	}

	rec = post(t, r, "/api/skill-changes/sprop_patch/revert", `{"reason":"keep the old order"}`)
	if rec.Code != 204 {
		t.Fatalf("revert answered %d: %s", rec.Code, rec.Body)
	}
	now, err := os.ReadFile(filepath.Join(nusashell, "deploy-day", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(now) != before {
		t.Fatalf("the revert did not put the old file back:\n%s", now)
	}
	page := rowByName(t, rowsOf(t, get(t, r, "/api/skills")), "deploy-day")
	if page["level"] != "agent" || page["changed"] != false {
		t.Fatalf("after a revert the skill must stay the loop's, unchanged: %v", page)
	}
	c = changeRows(t, get(t, r, "/api/skill-changes"))[0]
	if c["status"] != "reverted" || c["revertable"] != false || c["revertReason"] != "keep the old order" || c["revertedAt"] == nil {
		t.Fatalf("after the revert the change reads %v", c)
	}
	if rec := post(t, r, "/api/skill-changes/sprop_patch/revert", `{}`); rec.Code != 409 {
		t.Fatalf("a second revert answered %d: %s", rec.Code, rec.Body)
	}
	if seen, err := props.Seen(ctx, "deploy-day", enum.SkillProposalPatch, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)); err != nil || !seen {
		t.Fatalf("the revert must hold the name for the loop: seen %v, %v", seen, err)
	}
}

// A skill the owner edited after the change is not reverted under them: the
// revert is a 409 that names why, and the file stays as the owner left it.
func TestARevertOverAnOwnerEditIsRefused(t *testing.T) {
	ctx := context.Background()
	home, nusashell, builtin := t.TempDir(), t.TempDir(), t.TempDir()
	r, db := skillsRouter(t, home, nusashell, builtin)
	catalog := reposkill.NewLocal(home, nusashell, builtin, nil)
	p, err := aggregate.NewSkillProposal("sprop_create", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "fresh-idea", Description: "Use when starting a fresh idea",
		Body: "## Steps\n1. write it down\n2. share it", Evidence: "start from the idea",
		EvidenceKind: enum.SkillEvidenceQuote, Reason: "the owner described the method",
	}, time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	_, digest, _ := catalog.Render(aggregateDoc(p))
	if err := p.SetFileState(digest); err != nil {
		t.Fatal(err)
	}
	props := reposkill.NewProposals(db)
	if err := props.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	deps := appskill.ApplyDeps{
		Proposals: props, Decisions: reposkill.NewDecisions(db), Ownership: reposkill.NewOwnership(db),
		Catalog: catalog, Writer: catalog, Budget: 32768, Folders: oneWorkspace{},
	}
	if err := appskill.Apply(ctx, deps, p, "", time.Date(2026, 11, 26, 12, 1, 0, 0, time.UTC)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	edited := writeSkillFile(t, nusashell, "fresh-idea", "Use when starting a fresh idea", "## Steps\n1. the owner's own steps")

	c := changeRows(t, get(t, r, "/api/skill-changes"))[0]
	if c["revertable"] != false || c["revertBlock"] != "the skill changed since this change was applied" {
		t.Fatalf("an edited skill's change reads %v", c)
	}
	rec := post(t, r, "/api/skill-changes/sprop_create/revert", `{}`)
	if rec.Code != 409 {
		t.Fatalf("revert over an edit answered %d: %s", rec.Code, rec.Body)
	}
	now, err := os.ReadFile(filepath.Join(nusashell, "fresh-idea", "SKILL.md"))
	if err != nil || string(now) != edited {
		t.Fatalf("the refused revert moved the owner's file: %q, %v", now, err)
	}
}

// A stored row hydration refuses answers a diagnosable 500 — the problem
// detail names the row and the rule — while a healthy store still lists its
// changes. The bad shape is written straight into the table: Add would
// refuse it, which is exactly the point of the repair path.
func TestAnUnreadableChangeRowIsDiagnosable(t *testing.T) {
	ctx := context.Background()
	r, db := skillsRouter(t, t.TempDir(), t.TempDir(), t.TempDir())
	name, desc := "release-notes", "Use when writing release notes"
	body := "## Steps\n1. read the log\n2. group by area and week"
	if _, err := db.ExecContext(ctx, `INSERT INTO skill_proposals
		(id, op, kind, name, description, body, evidence, evidence_kind,
		 status, accepted_path, accepted_level, created_at, decided_at, decided_open)
		VALUES('sprop_readable','create','method',?,?,?, 'write release notes like the last one','quote',
		 'accepted','nusashell/release-notes/SKILL.md','agent',1700000000,1700000001,1)`,
		name, desc, body); err != nil {
		t.Fatal(err)
	}
	rows := changeRows(t, get(t, r, "/api/skill-changes"))
	if len(rows) != 1 || rows[0]["id"] != "sprop_readable" {
		t.Fatalf("changes = %v, want the one applied row", rows)
	}

	bad := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n" + body
	if _, err := db.ExecContext(ctx, `UPDATE skill_proposals SET body = ? WHERE id = 'sprop_readable'`, bad); err != nil {
		t.Fatal(err)
	}
	rec := get(t, r, "/api/skill-changes")
	if rec.Code != 500 {
		t.Fatalf("the unreadable row answered %d: %s", rec.Code, rec.Body)
	}
	var problem struct {
		Status int    `json:"status"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("the problem is not JSON: %v — %s", err, rec.Body)
	}
	for _, want := range []string{"sprop_readable", "frontmatter"} {
		if !strings.Contains(problem.Detail, want) {
			t.Fatalf("detail %q does not name %q", problem.Detail, want)
		}
	}
}

func TestTheChangesLimitIsBounded(t *testing.T) {
	r, _ := skillsRouter(t, t.TempDir(), t.TempDir(), t.TempDir())
	for _, q := range []string{"0", "201", "x"} {
		if rec := get(t, r, "/api/skill-changes?limit="+q); rec.Code != 400 {
			t.Errorf("limit %s answered %d, want 400", q, rec.Code)
		}
	}
	if rows := changeRows(t, get(t, r, "/api/skill-changes")); len(rows) != 0 {
		t.Fatalf("a fresh store lists %v", rows)
	}
}

// aggregateDoc is the document a change renders, as the pass renders it.
func aggregateDoc(p *aggregate.SkillProposal) drepo.SkillDocument {
	return drepo.SkillDocument{Name: p.Name(), Description: p.Description(), Body: p.Body()}
}
