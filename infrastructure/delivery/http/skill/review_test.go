package skill

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// reviewRoomsFake answers room names the way the conversation store does:
// a known id gives its info, anything else is a deleted room.
type reviewRoomsFake struct {
	infos map[string]drepo.ConversationInfo
}

func (f reviewRoomsFake) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	info, ok := f.infos[id]
	if !ok {
		return drepo.ConversationInfo{}, errors.New("no such room")
	}
	return info, nil
}

// The page's cadence numbers are per source room: each progress entry names
// the room its count belongs to — label, then title, the id when the room is
// gone — and the scope row itself carries no unexplained total.
func TestSkillsPageShowsPerRoomReviewProgress(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	states := reposkill.NewReviewStates(db)
	if err := states.Save(ctx, drepo.SkillReviewState{Scope: "p1", Label: "Alpha"}); err != nil {
		t.Fatal(err)
	}
	for room, n := range map[string]int{"c_a": 12, "c_b": 7, "c_gone": 3} {
		if _, err := states.AddRoomIterations(ctx, "p1", room, n); err != nil {
			t.Fatal(err)
		}
	}

	home, nusashell, builtin := t.TempDir(), t.TempDir(), t.TempDir()
	catalog := reposkill.NewLocal(home, nusashell, builtin, nil)
	r := gin.New()
	Register(r.Group("/api"), Deps{
		Catalog:   catalog,
		Ownership: reposkill.NewOwnership(db),
		Proposals: reposkill.NewProposals(db),
		Decisions: reposkill.NewDecisions(db),
		Deletions: reposkill.NewDeletions(db, catalog),
		Resets:    reposkill.NewDeletionsAt(db, catalog, nusashell),
		Writer:    catalog,
		Resources: catalog,
		Budget:    func() int { return 32768 },
		Folders:   oneWorkspace{},
		Review:    states,
		Rooms: reviewRoomsFake{infos: map[string]drepo.ConversationInfo{
			"c_a": {ID: "c_a", Label: "emu", Title: "EMU room"},
			"c_b": {ID: "c_b", Title: "Deploy room"},
		}},
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/skills", nil))
	if w.Code != 200 {
		t.Fatalf("GET /api/skills = %d: %s", w.Code, w.Body.String())
	}
	var page struct {
		Review []map[string]any `json:"review"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Review) != 1 {
		t.Fatalf("review rows = %d, want the one scope", len(page.Review))
	}
	row := page.Review[0]
	if _, has := row["iterations"]; has {
		t.Fatalf("the scope row still carries an unexplained total: %v", row)
	}
	progress, _ := row["progress"].([]any)
	if len(progress) != 3 {
		t.Fatalf("progress = %v, want three rooms in id order", progress)
	}
	want := []struct {
		room string
		name string
		n    float64
	}{
		{"c_a", "@emu", 12},
		{"c_b", "Deploy room", 7},
		{"c_gone", "c_gone", 3},
	}
	for i, w := range want {
		entry, _ := progress[i].(map[string]any)
		if entry["roomId"] != w.room || entry["name"] != w.name || entry["iterations"] != w.n {
			t.Fatalf("progress[%d] = %v, want %s/%s/%v", i, entry, w.room, w.name, w.n)
		}
	}
}
