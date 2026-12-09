package skill

import (
	"context"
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
