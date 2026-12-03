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

func patch(t *testing.T, r *gin.Engine, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

func editProposal(t *testing.T, id, name string) *aggregate.SkillProposal {
	t.Helper()
	p, err := aggregate.NewSkillProposal(id, aggregate.SkillProposalInput{
		Op: enum.SkillProposalCreate, Kind: enum.SkillKindMethod,
		Name: name, Description: "Use when writing " + name,
		Body:         "## Steps\n1. read the log\n2. group by area",
		Evidence:     "write release notes like the last one",
		EvidenceKind: enum.SkillEvidenceQuote,
	}, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The exact-file edit flow goes through the real migration, SQL CAS, writer,
// HTTP wire, and filesystem: PATCH refreshes the read, accept writes exactly
// the edited bytes, and decision history carries the digest provenance.
func TestEditBeforeAcceptUsesTheExactEditedFile(t *testing.T) {
	ctx := context.Background()
	nusashell := t.TempDir()
	r, db := skillsRouter(t, t.TempDir(), nusashell, t.TempDir())
	props := reposkill.NewProposals(db)
	writer := reposkill.NewLocal(t.TempDir(), nusashell, t.TempDir(), nil)

	one := editProposal(t, "sprop_edit_one", "fresh-idea")
	two := editProposal(t, "sprop_edit_two", "second-idea")
	for _, p := range []*aggregate.SkillProposal{one, two} {
		_, digest, err := writer.Render(repositoryDocument(p))
		if err != nil {
			t.Fatal(err)
		}
		if err := p.SetFileState(digest); err != nil {
			t.Fatal(err)
		}
		if err := props.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	before := readDoc(t, get(t, r, "/api/skill-proposals/sprop_edit_one"))
	oldDigest := before["digest"].(string)
	secondBefore := readDoc(t, get(t, r, "/api/skill-proposals/sprop_edit_two"))

	broken := patch(t, r, "/api/skill-proposals/sprop_edit_one", `{"digest":"`+oldDigest+`","file":"not frontmatter"}`)
	if broken.Code != 400 {
		t.Fatalf("a file without frontmatter answered %d: %s", broken.Code, broken.Body)
	}
	unchanged := readDoc(t, get(t, r, "/api/skill-proposals/sprop_edit_one"))
	if unchanged["digest"] != oldDigest || unchanged["file"] != before["file"] || unchanged["description"] != before["description"] {
		t.Fatalf("an invalid edit changed the proposal: before %v after %v", before, unchanged)
	}

	editedFile := "---\nname: fresh-idea\ndescription: Use when drafting a fresh idea carefully\n---\n\n## Steps\n1. write it down\n2. share it widely\n"
	payload, err := json.Marshal(map[string]string{"digest": oldDigest, "file": editedFile})
	if err != nil {
		t.Fatal(err)
	}
	edited := patch(t, r, "/api/skill-proposals/sprop_edit_one", string(payload))
	if edited.Code != 200 {
		t.Fatalf("PATCH answered %d: %s", edited.Code, edited.Body)
	}
	editedRead := readDoc(t, edited)
	newDigest := editedRead["digest"].(string)
	if newDigest == oldDigest || newDigest != valueobject.SkillDigest(editedFile) {
		t.Fatalf("edited digest = %q, want the exact file digest", newDigest)
	}
	if editedRead["file"] != editedFile || editedRead["description"] != "Use when drafting a fresh idea carefully" {
		t.Fatalf("PATCH did not refresh the exact file and description: %v", editedRead)
	}

	secondAfter := readDoc(t, get(t, r, "/api/skill-proposals/sprop_edit_two"))
	if secondAfter["digest"] != secondBefore["digest"] || secondAfter["file"] != secondBefore["file"] || secondAfter["description"] != secondBefore["description"] {
		t.Fatalf("editing one proposal changed the other: before %v after %v", secondBefore, secondAfter)
	}

	replayed := patch(t, r, "/api/skill-proposals/sprop_edit_one", string(payload))
	if replayed.Code != 409 {
		t.Fatalf("replaying the pre-edit PATCH answered %d: %s", replayed.Code, replayed.Body)
	}

	stale := post(t, r, "/api/skill-proposals/sprop_edit_one/decide", acceptBody(t, oldDigest, ""))
	if stale.Code != 409 {
		t.Fatalf("accept with the pre-edit digest answered %d: %s", stale.Code, stale.Body)
	}
	accepted := post(t, r, "/api/skill-proposals/sprop_edit_one/decide", acceptBody(t, newDigest, ""))
	if accepted.Code != 204 {
		t.Fatalf("accept with the edited digest answered %d: %s", accepted.Code, accepted.Body)
	}
	written, err := os.ReadFile(filepath.Join(nusashell, "fresh-idea", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != editedFile {
		t.Fatalf("accept did not write the exact edited bytes:\n%s", written)
	}

	afterDecision := patch(t, r, "/api/skill-proposals/sprop_edit_one", string(payload))
	if afterDecision.Code != 409 {
		t.Fatalf("PATCH after the decision answered %d: %s", afterDecision.Code, afterDecision.Body)
	}

	decisions := get(t, r, "/api/skill-decisions")
	if decisions.Code != 200 {
		t.Fatalf("decision history answered %d: %s", decisions.Code, decisions.Body)
	}
	var history struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(decisions.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	rows := history.Data
	var row map[string]any
	for _, candidate := range rows {
		if candidate["id"] == "sprop_edit_one" {
			row = candidate
		}
	}
	if row == nil {
		t.Fatalf("the accepted proposal left no decision row: %s", decisions.Body)
	}
	if row["edited"] != true || row["originalDigest"] != oldDigest || row["acceptedDigest"] != newDigest {
		t.Fatalf("decision metadata = %v, want edited original and accepted digests", row)
	}
}

func repositoryDocument(p *aggregate.SkillProposal) struct {
	Name        string
	Description string
	Body        string
} {
	return struct {
		Name        string
		Description string
		Body        string
	}{p.Name(), p.Description(), p.Body()}
}
