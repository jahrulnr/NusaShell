package skill

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

func deleteReq(t *testing.T, r *gin.Engine, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func addDeleteProposal(t *testing.T, r *reposkill.Proposals, id, name string) {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod, Name: name,
		Description: "Use when deleting " + name, Body: "## One\n1. read\n## Two\n2. write",
		Evidence: "owner asked twice", EvidenceKind: enum.SkillEvidenceQuote, Reason: "repeated work",
	}, time.Unix(100, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Add(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteSkillRemovesFileOwnershipAndPendingProposalEndToEnd(t *testing.T) {
	ctx := context.Background()
	nusashell := t.TempDir()
	r, db := skillsRouter(t, t.TempDir(), nusashell, t.TempDir())
	content := writeSkillFile(t, nusashell, "release-notes", "Use when writing release notes", "## Steps\n1. read the log")
	digest := valueobject.SkillDigest(content)
	// The owner edited the file after the loop's digest was recorded. That
	// historical row digest must not make the learned skill undeletable.
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "loop-written-digest")
	if err != nil {
		t.Fatal(err)
	}
	ownership := reposkill.NewOwnership(db)
	if err := ownership.Save(ctx, row, ""); err != nil {
		t.Fatal(err)
	}
	props := reposkill.NewProposals(db)
	addDeleteProposal(t, props, "sprop_delete", "release-notes")

	stale := deleteReq(t, r, "/api/skills/release-notes", `{"digest":"stale"}`)
	if stale.Code != 409 || !strings.Contains(stale.Body.String(), "moved since you read it") {
		t.Fatalf("stale delete = %d: %s", stale.Code, stale.Body)
	}
	if _, err := os.Stat(filepath.Join(nusashell, "release-notes", "SKILL.md")); err != nil {
		t.Fatal("a stale delete removed the file")
	}

	rec := deleteReq(t, r, "/api/skills/release-notes", `{"digest":"`+digest+`"}`)
	if rec.Code != 204 {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(nusashell, "release-notes")); !os.IsNotExist(err) {
		t.Fatalf("the empty skill directory survived: %v", err)
	}
	if _, err := ownership.Get(ctx, enum.SkillRootNusashell, "release-notes"); err == nil {
		t.Fatal("the ownership row survived")
	}
	got, err := props.Get(ctx, "sprop_delete")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status() != enum.SkillProposalDismissed || !strings.HasPrefix(got.DismissReason(), aggregate.SupersededReasonPrefix) {
		t.Fatalf("pending proposal = %s %q", got.Status(), got.DismissReason())
	}
	for _, pageRow := range rowsOf(t, get(t, r, "/api/skills")) {
		if pageRow["name"] == "release-notes" {
			t.Fatalf("the deleted skill is still on the page: %v", pageRow)
		}
	}
}

func TestDeleteSkillPreconditionsNameTheRefusal(t *testing.T) {
	nusashell, builtin := t.TempDir(), t.TempDir()
	r, _ := skillsRouter(t, t.TempDir(), nusashell, builtin)
	builtinContent := writeSkillFile(t, builtin, "coding-workflow", "Use when changing code", "## Steps\n1. read")
	learnedContent := writeSkillFile(t, nusashell, "release-notes", "Use when writing release notes", "## Steps\n1. read")

	for _, tc := range []struct {
		name, path, body string
		code             int
		want             string
	}{
		{"builtin", "/api/skills/coding-workflow", `{"digest":"` + valueobject.SkillDigest(builtinContent) + `"}`, 400, "builtin"},
		{"unknown", "/api/skills/no-such-skill", `{"digest":"d"}`, 404, "no longer live"},
		{"missing row wins over stale digest", "/api/skills/release-notes", `{"digest":"stale"}`, 404, "no learned ownership row"},
		{"no ownership row", "/api/skills/release-notes", `{"digest":"` + valueobject.SkillDigest(learnedContent) + `"}`, 404, "no learned ownership row"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := deleteReq(t, r, tc.path, tc.body)
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("delete = %d: %s, want %d naming %q", rec.Code, rec.Body, tc.code, tc.want)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(nusashell, "release-notes", "SKILL.md")); err != nil {
		t.Fatal("a precondition refusal removed the learned file")
	}
}

func TestSkillDecisionsListIsNewestFirstAndPurelyARead(t *testing.T) {
	ctx := context.Background()
	r, db := skillsRouter(t, t.TempDir(), t.TempDir(), t.TempDir())
	props := reposkill.NewProposals(db)
	decisions := reposkill.NewDecisions(db)
	mk := func(id, name string) *aggregate.SkillProposal {
		t.Helper()
		p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
			Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod, Name: name,
			Description: "Use when writing " + name, Body: "## One\n1. read\n## Two\n2. write",
			Evidence: "owner asked twice", EvidenceKind: enum.SkillEvidenceQuote, Reason: "repeated work",
		}, time.Unix(100, 0).UTC())
		if err != nil {
			t.Fatal(err)
		}
		if err := props.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := mk("sprop_decision_old", "old-skill")
	if err := old.Dismiss("too narrow", time.Unix(200, 0).UTC(), true); err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, old, nil); err != nil {
		t.Fatal(err)
	}
	newer := mk("sprop_decision_new", "new-skill")
	if err := newer.Accept("/x/SKILL.md", enum.SkillLevelUser, time.Unix(300, 0).UTC()); err != nil {
		t.Fatal(err)
	}
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "new-skill", enum.SkillLevelUser, "digest")
	if err != nil {
		t.Fatal(err)
	}
	if err := decisions.Commit(ctx, newer, row); err != nil {
		t.Fatal(err)
	}
	pending := mk("sprop_decision_pending", "pending-skill")

	rec := get(t, r, "/api/skill-decisions")
	if rec.Code != 200 {
		t.Fatalf("decisions = %d: %s", rec.Code, rec.Body)
	}
	var doc struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Data) != 2 || doc.Data[0]["id"] != "sprop_decision_new" || doc.Data[1]["id"] != "sprop_decision_old" {
		t.Fatalf("decision rows = %v", doc.Data)
	}
	if doc.Data[0]["decision"] != "accepted" || doc.Data[0]["level"] != "user" || doc.Data[0]["reason"] != "" || doc.Data[0]["target"] != "" {
		t.Fatalf("accepted row = %v", doc.Data[0])
	}
	if doc.Data[1]["decision"] != "dismissed" || doc.Data[1]["reason"] != "too narrow" || doc.Data[1]["level"] != "" {
		t.Fatalf("dismissed row = %v", doc.Data[1])
	}
	if doc.Data[0]["decidedAt"] == "" || doc.Data[0]["createdAt"] == "" {
		t.Fatalf("timestamps missing: %v", doc.Data[0])
	}
	if got, _ := props.Get(ctx, pending.ID()); got.Status() != enum.SkillProposalPending {
		t.Fatalf("the read touched a pending proposal: %s", got.Status())
	}
	for _, raw := range []string{"0", "201", "abc"} {
		rec := get(t, r, "/api/skill-decisions?limit="+raw)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "limit") {
			t.Fatalf("limit %s = %d: %s, want 400", raw, rec.Code, rec.Body)
		}
	}
	rec = get(t, r, "/api/skill-decisions?limit=1")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "sprop_decision_new") || strings.Contains(rec.Body.String(), "sprop_decision_old") {
		t.Fatalf("limit one = %d: %s", rec.Code, rec.Body)
	}
}
