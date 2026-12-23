package skill

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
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

// reviewRoomLookup scripts the rooms port per room id: a stored info
// answers it, a named error is returned as-is, and anything else is the
// repository's own not-found — the deleted-room answer.
type reviewRoomLookup struct {
	infos map[string]drepo.ConversationInfo
	errs  map[string]error
}

func (f *reviewRoomLookup) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	if err, ok := f.errs[id]; ok {
		return drepo.ConversationInfo{}, err
	}
	if info, ok := f.infos[id]; ok {
		return info, nil
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, os.ErrNotExist)
}

// roomId is a link, not state: a review room that still exists keeps its
// id on the row, one the retention sweep deleted projects an empty roomId,
// a transient read failure keeps the id rather than claiming the room is
// gone, and a nil rooms port keeps it too. The projection writes nothing —
// the stored row keeps its RoomID, and a newer state's id shows as stored.
func TestSkillsPageDropsDeletedReviewRoomLink(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	states := reposkill.NewReviewStates(db)
	passAt := time.Date(2026, 12, 24, 9, 30, 0, 0, time.UTC)
	if err := states.Save(ctx, drepo.SkillReviewState{
		Scope: "p1", Label: "Alpha", RoomID: "c_review",
		LastPassAt: passAt, LastResult: "applied", LastChangeID: "chg_1",
		LastCalls: 3, LastInput: 100, LastOutput: 40,
	}); err != nil {
		t.Fatal(err)
	}

	lookup := &reviewRoomLookup{
		infos: map[string]drepo.ConversationInfo{
			"c_review": {ID: "c_review", Label: "rev", Title: "Review room"},
			"c_new":    {ID: "c_new", Label: "rev2"},
		},
		errs: map[string]error{},
	}
	newRouter := func(rooms interface {
		Info(context.Context, string) (drepo.ConversationInfo, error)
	}) *gin.Engine {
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
			Rooms:     rooms,
		})
		return r
	}
	roomID := func(r *gin.Engine) any {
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
		return page.Review[0]["roomId"]
	}

	r := newRouter(lookup)
	if got := roomID(r); got != "c_review" {
		t.Fatalf("live room's roomId = %v, want c_review", got)
	}
	// The other outcome and cadence fields ride the same row untouched.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/skills", nil))
	var page struct {
		Review []map[string]any `json:"review"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	row := page.Review[0]
	if row["lastResult"] != "applied" || row["lastChangeId"] != "chg_1" || row["lastCalls"] != float64(3) {
		t.Fatalf("outcome fields changed: %v", row)
	}
	if row["lastPassAt"] == nil {
		t.Fatalf("lastPassAt missing: %v", row)
	}

	delete(lookup.infos, "c_review") // now the port's not-found answer
	if got := roomID(r); got != "" {
		t.Fatalf("deleted room's roomId = %v, want empty", got)
	}
	lookup.errs["c_review"] = errors.New("disk went away")
	if got := roomID(r); got != "c_review" {
		t.Fatalf("transient error's roomId = %v, want c_review kept", got)
	}
	if got := roomID(newRouter(nil)); got != "c_review" {
		t.Fatalf("nil rooms port's roomId = %v, want c_review kept", got)
	}

	// The projection never writes: the stored row still names c_review,
	// and a newer state's id projects as stored.
	stored, ok, err := states.Get(ctx, "p1")
	if err != nil || !ok {
		t.Fatalf("state row = %+v ok=%v err=%v", stored, ok, err)
	}
	if stored.RoomID != "c_review" {
		t.Fatalf("stored RoomID = %q, want c_review — the projection must not write", stored.RoomID)
	}
	stored.RoomID = "c_new"
	if err := states.Save(ctx, stored); err != nil {
		t.Fatal(err)
	}
	delete(lookup.errs, "c_review")
	if got := roomID(r); got != "c_new" {
		t.Fatalf("newer state's roomId = %v, want c_new", got)
	}
}
