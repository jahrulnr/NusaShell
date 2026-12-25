package skill

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

// A learned skill deleted straight from disk leaves an ownership row the
// page used to report forever. The page read now forgets it first: the
// diagnostic stays empty and the row is gone from the database — and the
// second read answers the same, because there is nothing left to forget.
func TestListForgetsASkillDeletedOnDisk(t *testing.T) {
	home, nusashell := t.TempDir(), t.TempDir()
	r, db := skillsRouter(t, home, nusashell, t.TempDir())
	writeSkillFile(t, nusashell, "release-notes", "Use when writing release-notes", "## Steps")
	row, err := aggregate.NewSkillOwnership(enum.SkillRootNusashell, "release-notes", enum.SkillLevelAgent, "d1")
	if err != nil {
		t.Fatal(err)
	}
	if err := reposkill.NewOwnership(db).Save(context.Background(), row, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(nusashell, "release-notes")); err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 2; i++ {
		rec := get(t, r, "/api/skills")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %d answered %d: %s", i, rec.Code, rec.Body)
		}
		var doc struct {
			Data        []map[string]any `json:"data"`
			Diagnostics []string         `json:"diagnostics"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("the page is not JSON: %v — %s", err, rec.Body)
		}
		if len(doc.Diagnostics) != 0 {
			t.Errorf("GET %d diagnostics = %q, want none — the forget dropped the orphan", i, doc.Diagnostics)
		}
		for _, row := range doc.Data {
			if row["name"] == "release-notes" {
				t.Errorf("GET %d still lists the deleted skill", i)
			}
		}
	}
	var n int
	if err := db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM skill_ownership WHERE root = ? AND name = ?`,
		string(enum.SkillRootNusashell), "release-notes").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("the ownership row survived: %d rows", n)
	}
}
