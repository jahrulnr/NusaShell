package skill

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

// The owner reads the whole file accept would write, then sends that digest
// back. A patch is that whole file, not a diff. A wrong digest is a 409 and
// the proposal stays pending. A renderer that fails names the cause and
// sends no file. A missing id is not_found. A pending proposal that is no
// longer open is 409 and the detail is its stale cause.
func TestTheOwnerReadsTheFileBeforeAccepting(t *testing.T) {
	ctx := context.Background()
	nusashell := t.TempDir()
	r, db := skillsRouter(t, t.TempDir(), nusashell, t.TempDir())
	writeSkillFile(t, nusashell, "release-notes", "Use when writing release notes", "## Steps\n1. read the log")
	deploy := writeSkillFile(t, nusashell, "deploy-day", "Use when deploying", "## Steps\n1. check the calendar")
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "deploy-day", enum.SkillLevelAgent, valueobject.SkillDigest(deploy))
	if err != nil {
		t.Fatal(err)
	}
	if err := reposkill.NewOwnership(db).Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	props := reposkill.NewProposals(db)
	add := func(p *aggregate.SkillProposal) {
		t.Helper()
		if err := props.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	const createBody = "## Steps\n1. write it down\n2. share it"
	fresh, err := aggregate.NewSkillProposal("sprop_open", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "fresh-idea", Description: "Use when starting a fresh idea", Tool: "Shell",
		Body: createBody, Evidence: "start from the idea",
		EvidenceKind: enum.SkillEvidenceQuote, EvidenceAt: time.Date(2026, 11, 26, 9, 30, 0, 0, time.UTC),
		Reason: "the owner asked for this twice",
	}, time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	add(fresh)
	const patchBody = "## Steps\n1. check the calendar\n2. tell the room"
	patch, err := aggregate.NewSkillProposal("sprop_patch", aggregate.SkillProposalInput{
		Op: enum.SkillProposalPatch, Kind: enum.SkillKindMethod,
		Name: "deploy-day", Description: "Use when deploying",
		Body: patchBody, Evidence: "start from the idea",
		EvidenceKind: enum.SkillEvidenceQuote, Reason: "the steps drifted",
		TargetName: "deploy-day", TargetDigest: valueobject.SkillDigest(deploy), TargetLevel: enum.SkillLevelAgent,
	}, time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	add(patch)
	taken, err := aggregate.NewSkillProposal("sprop_taken", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "release-notes", Description: "Use when writing release notes",
		Body: "## Steps\n1. read the log\n2. group by area", Evidence: "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote, Reason: "a second copy",
	}, time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	add(taken)

	create := readDoc(t, get(t, r, "/api/skill-proposals/sprop_open"))
	if create["op"] != "create" || create["target"] != "" || create["root"] != "nusashell" || create["level"] != "agent" || create["unreadable"] != false || create["open"] != true || create["staleCause"] != "" {
		t.Fatalf("create read = %v", create)
	}
	file := create["file"].(string)
	if file == "" || !strings.HasPrefix(file, "---\n") || !strings.Contains(file, createBody) || strings.Contains(file, "\n@@") {
		t.Fatalf("create file is not the whole skill:\n%s", file)
	}
	if create["digest"] != valueobject.SkillDigest(file) {
		t.Fatalf("create digest = %v, want the digest of the file", create["digest"])
	}
	if _, ok := create["unreadableCause"]; ok {
		t.Fatalf("a readable proposal named a cause: %v", create["unreadableCause"])
	}

	patched := readDoc(t, get(t, r, "/api/skill-proposals/sprop_patch"))
	patchFile := patched["file"].(string)
	if patched["op"] != "patch" || patched["target"] != "deploy-day" || patched["unreadable"] != false {
		t.Fatalf("patch read = %v", patched)
	}
	if patchFile == "" || !strings.HasPrefix(patchFile, "---\n") || !strings.Contains(patchFile, patchBody) || strings.Contains(patchFile, "\n@@") {
		t.Fatalf("patch file is not the whole skill:\n%s", patchFile)
	}
	if patched["digest"] != valueobject.SkillDigest(patchFile) {
		t.Fatalf("patch digest = %v, want the digest of the file", patched["digest"])
	}
	if patched["digest"] == valueobject.SkillDigest(deploy) {
		t.Fatal("the patch digest is the live file's, want the file accept would write")
	}

	stale := get(t, r, "/api/skill-proposals/sprop_taken")
	fields := problemFields(t, stale)
	var listed string
	for _, row := range proposalRows(t, get(t, r, "/api/skill-proposals")) {
		if row["id"] == "sprop_taken" {
			listed = row["staleCause"].(string)
		}
	}
	if listed == "" {
		t.Fatal("the taken proposal left the queue")
	}
	want, err := json.Marshal(listed)
	if err != nil {
		t.Fatal(err)
	}
	if stale.Code != 409 || rawCode(t, fields, "detail") != string(want) {
		t.Fatalf("stale read = %d %s, want 409 detail %s", stale.Code, stale.Body, want)
	}

	missing := get(t, r, "/api/skill-proposals/sprop_missing")
	fields = problemFields(t, missing)
	if missing.Code != 404 || rawCode(t, fields, "code") != `"not_found"` {
		t.Fatalf("a missing proposal = %d %s, want 404 not_found", missing.Code, missing.Body)
	}

	wrong := post(t, r, "/api/skill-proposals/sprop_open/decide", `{"action":"accept","digest":"not-the-file"}`)
	if wrong.Code != 409 || !strings.Contains(wrong.Body.String(), "digest") {
		t.Fatalf("a wrong digest answered %d: %s", wrong.Code, wrong.Body)
	}
	if _, err := os.Stat(filepath.Join(nusashell, "fresh-idea", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("a wrong digest wrote the skill: %v", err)
	}
	if got, err := props.Get(ctx, "sprop_open"); err != nil || got.Status() != enum.SkillProposalPending {
		t.Fatalf("a wrong digest decided the proposal: %v %v", got, err)
	}

	ok := post(t, r, "/api/skill-proposals/sprop_open/decide", acceptBody(t, create["digest"].(string), "user"))
	if ok.Code != 204 {
		t.Fatalf("accept with the read digest answered %d: %s", ok.Code, ok.Body)
	}
	written, err := os.ReadFile(filepath.Join(nusashell, "fresh-idea", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != file {
		t.Fatalf("the written skill is not the file the owner read:\n%s", written)
	}
	gone := get(t, r, "/api/skill-proposals/sprop_open")
	fields = problemFields(t, gone)
	if gone.Code != 404 || rawCode(t, fields, "code") != `"not_found"` {
		t.Fatalf("a decided proposal = %d %s, want 404 not_found", gone.Code, gone.Body)
	}

	accepted := post(t, r, "/api/skill-proposals/sprop_patch/decide", acceptBody(t, patched["digest"].(string), ""))
	if accepted.Code != 204 {
		t.Fatalf("accepting the patch answered %d: %s", accepted.Code, accepted.Body)
	}
	wrote, err := os.ReadFile(filepath.Join(nusashell, "deploy-day", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(wrote) != patchFile {
		t.Fatalf("the patched skill is not the whole file the owner read:\n%s", wrote)
	}

	dismissed := post(t, r, "/api/skill-proposals/sprop_taken/decide", `{"action":"dismiss","reason":"not this copy","digest":"nope"}`)
	if dismissed.Code != 204 {
		t.Fatalf("a dismissal carrying a digest answered %d: %s", dismissed.Code, dismissed.Body)
	}
}

// A renderer that fails answers 200 with the cause and no file. An empty
// file is never the body.
func TestAnUnreadableProposalNamesTheCauseAndOmitsTheFile(t *testing.T) {
	ctx := context.Background()
	home, nusashell, builtin := t.TempDir(), t.TempDir(), t.TempDir()
	db := skillsDB(t)
	catalog := reposkill.NewLocal(home, nusashell, builtin, nil)
	r := gin.New()
	Register(r.Group("/api"), Deps{
		Catalog:   catalog,
		Ownership: reposkill.NewOwnership(db),
		Proposals: reposkill.NewProposals(db),
		Decisions: reposkill.NewDecisions(db),
		Deletions: reposkill.NewDeletions(db, catalog),
		Writer:    failRender{SkillWriter: catalog},
		Budget:    32768,
		Folders:   oneWorkspace{},
	})
	p, err := aggregate.NewSkillProposal("sprop_blind", aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: "fresh-idea", Description: "Use when starting a fresh idea",
		Body: "## Steps\n1. write it down\n2. share it", Evidence: "start from the idea",
		EvidenceKind: enum.SkillEvidenceQuote, Reason: "the owner asked",
	}, time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if err := reposkill.NewProposals(db).Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	rec := get(t, r, "/api/skill-proposals/sprop_blind")
	doc := readDoc(t, rec)
	if doc["unreadable"] != true || doc["unreadableCause"] != "the renderer stopped" {
		t.Fatalf("unreadable read = %v", doc)
	}
	if _, ok := doc["file"]; ok {
		t.Fatalf("an unreadable proposal carried a file: %v", doc["file"])
	}
	if _, ok := doc["digest"]; ok {
		t.Fatalf("an unreadable proposal carried a digest: %v", doc["digest"])
	}
	if strings.Contains(rec.Body.String(), `"file"`) {
		t.Fatalf("the wire named file: %s", rec.Body)
	}
}

func readDoc(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("the read answered %d: %s", rec.Code, rec.Body)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("the read is not JSON: %v — %s", err, rec.Body)
	}
	return doc
}

type failRender struct{ drepo.SkillWriter }

func (failRender) Render(drepo.SkillDocument) (string, string, error) {
	return "", "", errors.New("the renderer stopped")
}

func skillsDB(t *testing.T) *sql.DB {
	t.Helper()
	_, db := skillsRouter(t, t.TempDir(), t.TempDir(), t.TempDir())
	return db
}
