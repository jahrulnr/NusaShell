package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"

	"github.com/gin-gonic/gin"

	appmemory "github.com/jahrulnr/nusashell/application/memory"
	appprofile "github.com/jahrulnr/nusashell/application/profile"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repolearned "github.com/jahrulnr/nusashell/infrastructure/repository/learned"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
	repomemorymaintenance "github.com/jahrulnr/nusashell/infrastructure/repository/memorymaintenance"
	repomemoryshort "github.com/jahrulnr/nusashell/infrastructure/repository/memoryshort"
	repomessagefeedback "github.com/jahrulnr/nusashell/infrastructure/repository/messagefeedback"
	repoprofile "github.com/jahrulnr/nusashell/infrastructure/repository/profile"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func router(t *testing.T) *gin.Engine {
	r, _ := routerWithDB(t)
	return r
}

func routerWithDB(t *testing.T) (*gin.Engine, *sql.DB) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	gin.SetMode(gin.TestMode)
	r := gin.New()
	memRepo := repomemory.New(db)
	Register(r.Group("/api"), Deps{Service: appmemory.New(appmemory.Deps{
		Memories: memRepo, Resets: memRepo, Projects: repoproject.New(db), Proposals: repomemory.NewProposals(db),
		Redact: func(s string) string { return s },
	})})
	return r, db
}

func do(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestOwnerLifecycle(t *testing.T) {
	r := router(t)
	w := do(r, http.MethodPost, "/api/memories", `{"scope":"global","type":"user","name":"editor","description":"Owner uses Helix","body":"Since 2026."}`)
	if w.Code != 201 {
		t.Fatalf("create %d %s", w.Code, w.Body)
	}
	var v appmemory.View
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	if v.Source != "owner" {
		t.Fatalf("source %q", v.Source)
	}
	if w := do(r, http.MethodPost, "/api/memories", `{"scope":"global","type":"user","name":"editor","description":"x","body":"y"}`); w.Code != 409 {
		t.Fatalf("duplicate %d", w.Code)
	}
	if w := do(r, http.MethodPut, "/api/memories/"+v.ID, `{"type":"user","description":"Owner uses Zed","body":"Switched."}`); w.Code != 200 || !strings.Contains(w.Body.String(), "Zed") {
		t.Fatalf("update %d %s", w.Code, w.Body)
	}
	if w := do(r, http.MethodPost, "/api/memories/"+v.ID+"/actions", `{"action":"archive"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"archived"`) {
		t.Fatalf("archive %d %s", w.Code, w.Body)
	}
	if w := do(r, http.MethodGet, "/api/memories", ""); !strings.Contains(w.Body.String(), `"total":0`) {
		t.Fatalf("default list shows forgotten: %s", w.Body)
	}
	if w := do(r, http.MethodGet, "/api/memories?status=archived&q=zed", ""); !strings.Contains(w.Body.String(), `"total":1`) {
		t.Fatalf("archived search: %s", w.Body)
	}
	if w := do(r, http.MethodPost, "/api/memories/"+v.ID+"/actions", `{"action":"explode"}`); w.Code != 400 {
		t.Fatalf("bad action %d", w.Code)
	}
	if w := do(r, http.MethodDelete, "/api/memories/"+v.ID, ""); w.Code != 204 {
		t.Fatalf("delete %d", w.Code)
	}
	if w := do(r, http.MethodDelete, "/api/memories/"+v.ID, ""); w.Code != 404 {
		t.Fatalf("delete again %d", w.Code)
	}
}

// The list pages in the database: data is one page, total counts every
// match, hasMore says whether more follow, and an offset past the end
// answers an empty page — no read ceiling.
func TestListPagesJSON(t *testing.T) {
	r, db := routerWithDB(t)
	repo := repomemory.New(db)
	ctx := context.Background()
	for i := range 120 {
		desc := "desc"
		if i >= 110 {
			desc = "special desc"
		}
		m, err := aggregate.NewMemory("", valueobject.GlobalMemoryScope(), valueobject.SharedMemoryMachine(), enum.MemoryTypeUser,
			fmt.Sprintf("json-%03d", i), desc, "body", enum.MemorySourceOwner, "c_1", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := repo.Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	type page struct {
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
		Page struct {
			Offset  int  `json:"offset"`
			Limit   int  `json:"limit"`
			Total   int  `json:"total"`
			HasMore bool `json:"hasMore"`
		} `json:"page"`
	}
	get := func(query string) page {
		w := do(r, http.MethodGet, "/api/memories?"+query, "")
		if w.Code != 200 {
			t.Fatalf("GET %s = %d %s", query, w.Code, w.Body)
		}
		var p page
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := get("limit=50&offset=0")
	if len(p.Data) != 50 || p.Page.Total != 120 || !p.Page.HasMore || p.Page.Offset != 0 || p.Page.Limit != 50 {
		t.Fatalf("first page %+v", p.Page)
	}
	p = get("limit=50&offset=50")
	if len(p.Data) != 50 || p.Page.Total != 120 || !p.Page.HasMore {
		t.Fatalf("second page %+v", p.Page)
	}
	p = get("limit=50&offset=100")
	if len(p.Data) != 20 || p.Page.Total != 120 || p.Page.HasMore {
		t.Fatalf("last page: %d rows %+v", len(p.Data), p.Page)
	}
	p = get("limit=50&offset=500")
	if len(p.Data) != 0 || p.Page.Total != 120 || p.Page.HasMore {
		t.Fatalf("past the end: %d rows %+v", len(p.Data), p.Page)
	}
	p = get("q=special")
	if p.Page.Total != 10 || len(p.Data) != 10 {
		t.Fatalf("q total %d rows %d, want 10", p.Page.Total, len(p.Data))
	}
}

// Suggestions page in the database like memories do: data is one page,
// total counts every suggestion with the status, hasMore says whether
// more follow, and an offset past the end answers an empty page.
func TestSuggestionsPageJSON(t *testing.T) {
	r, db := routerWithDB(t)
	props := repomemory.NewProposals(db)
	ctx := context.Background()
	add := func(conv, name string) {
		p, err := aggregate.NewMemoryProposal("", aggregate.MemoryProposalInput{
			ConversationID: conv, MessageID: "m_1", Op: enum.MemoryProposalAdd, Scope: valueobject.GlobalMemoryScope(), Machine: valueobject.SharedMemoryMachine(),
			Type: enum.MemoryTypeUser, Name: name, Description: "d", Body: "b", Evidence: "e",
		}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := props.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 1150 {
		add("c_new", fmt.Sprintf("fresh-%04d", i))
	}
	for i := range 50 {
		add("c_old", fmt.Sprintf("stale-%04d", i))
	}
	if n, err := props.DismissFrom(ctx, "c_old", time.Now()); err != nil || n != 50 {
		t.Fatalf("dismiss %d, %v", n, err)
	}
	type page struct {
		Data []json.RawMessage `json:"data"`
		Page struct {
			Offset  int  `json:"offset"`
			Limit   int  `json:"limit"`
			Total   int  `json:"total"`
			HasMore bool `json:"hasMore"`
		} `json:"page"`
		Pending int `json:"pending"`
	}
	get := func(query string) page {
		w := do(r, http.MethodGet, "/api/memory-suggestions?"+query, "")
		if w.Code != 200 {
			t.Fatalf("GET %s = %d %s", query, w.Code, w.Body)
		}
		var p page
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// S1: a page past the old ceiling still returns rows.
	p := get("limit=100&offset=1000")
	if len(p.Data) != 100 || p.Page.Total != 1150 || !p.Page.HasMore || p.Pending != 1150 {
		t.Fatalf("offset 1000: %d rows %+v pending %d", len(p.Data), p.Page, p.Pending)
	}
	p = get("limit=100&offset=1100")
	if len(p.Data) != 50 || p.Page.Total != 1150 || p.Page.HasMore {
		t.Fatalf("last page: %d rows %+v", len(p.Data), p.Page)
	}
	// S2: an offset past the end answers an empty page.
	p = get("limit=100&offset=5000")
	if len(p.Data) != 0 || p.Page.Total != 1150 || p.Page.HasMore {
		t.Fatalf("past the end: %d rows %+v", len(p.Data), p.Page)
	}
	// S3: page params outside the contract's range are a 400.
	for _, q := range []string{"limit=0", "limit=201", "offset=-1"} {
		if w := do(r, http.MethodGet, "/api/memory-suggestions?"+q, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("GET ?%s = %d, want 400", q, w.Code)
		}
	}
	// S4: the status filter counts its own set; pending still reports
	// what waits.
	p = get("status=decided&limit=100&offset=0")
	if len(p.Data) != 50 || p.Page.Total != 50 || p.Page.HasMore || p.Pending != 1150 {
		t.Fatalf("decided: %d rows %+v pending %d", len(p.Data), p.Page, p.Pending)
	}
	p = get("status=pending&limit=100&offset=0")
	if p.Page.Total != 1150 || p.Pending != 1150 {
		t.Fatalf("pending: %+v pending %d", p.Page, p.Pending)
	}
}

// Page params outside the contract's range are a 400, as before.
func TestListRejectsBadPageParams(t *testing.T) {
	r := router(t)
	for _, q := range []string{"limit=0", "limit=201", "limit=abc", "offset=-1", "offset=abc"} {
		if w := do(r, http.MethodGet, "/api/memories?"+q, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("GET ?%s = %d, want 400", q, w.Code)
		}
	}
}

func TestSuggestionReview(t *testing.T) {
	r, db := routerWithDB(t)
	props := repomemory.NewProposals(db)
	add := func(name string) string {
		p, err := aggregate.NewMemoryProposal("", aggregate.MemoryProposalInput{
			ConversationID: "c_1", MessageID: "m_1", Op: enum.MemoryProposalAdd, Scope: valueobject.GlobalMemoryScope(), Machine: valueobject.SharedMemoryMachine(),
			Type: enum.MemoryTypeUser, Name: name, Description: "Owner deploys on Fridays", Body: "Fridays.", Evidence: "I deploy on Fridays",
		}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := props.Add(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		return p.ID()
	}
	first, second := add("deploy-day"), add("other-fact")
	if w := do(r, http.MethodGet, "/api/memory-suggestions", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"pending":2`) {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	w := do(r, http.MethodPost, "/api/memory-suggestions/"+first+"/actions", `{"action":"accept","edit":{"body":"Fridays only."}}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"accepted"`) {
		t.Fatalf("accept %d %s", w.Code, w.Body)
	}
	if w := do(r, http.MethodGet, "/api/memories", ""); !strings.Contains(w.Body.String(), "Fridays only.") || !strings.Contains(w.Body.String(), `"consolidation"`) {
		t.Fatalf("accepted memory: %s", w.Body)
	}
	if w := do(r, http.MethodPost, "/api/memory-suggestions/"+first+"/actions", `{"action":"dismiss"}`); w.Code != 409 {
		t.Fatalf("decided twice %d", w.Code)
	}
	if w := do(r, http.MethodPost, "/api/memory-suggestions/"+second+"/actions", `{"action":"dismiss"}`); w.Code != 200 {
		t.Fatalf("dismiss %d %s", w.Code, w.Body)
	}
	if w := do(r, http.MethodGet, "/api/memory-suggestions?status=decided", ""); !strings.Contains(w.Body.String(), `"total":2`) || !strings.Contains(w.Body.String(), `"pending":0`) {
		t.Fatalf("decided %s", w.Body)
	}
	if w := do(r, http.MethodGet, "/api/memory-suggestions?status=maybe", ""); w.Code != 400 {
		t.Fatalf("bad status %d", w.Code)
	}
}

func TestResetEndpoints(t *testing.T) {
	r, db := routerWithDB(t)
	ctx := context.Background()
	p, err := aggregate.NewProject("p_1", "Alpha", []string{"/tmp/p_1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repoproject.New(db).Create(ctx, p); err != nil {
		t.Fatal(err)
	}
	if w := do(r, http.MethodPost, "/api/memories", `{"scope":"global","type":"user","name":"editor","description":"d","body":"b"}`); w.Code != 201 {
		t.Fatalf("global create %d %s", w.Code, w.Body)
	}
	if w := do(r, http.MethodPost, "/api/memories", `{"scope":"project:p_1","type":"project","name":"stack","description":"d","body":"b"}`); w.Code != 201 {
		t.Fatalf("project create %d %s", w.Code, w.Body)
	}
	projScope, err := valueobject.ProjectMemoryScope("p_1")
	if err != nil {
		t.Fatal(err)
	}
	prop, err := aggregate.NewMemoryProposal("", aggregate.MemoryProposalInput{
		ConversationID: "c_1", MessageID: "m_1", Op: enum.MemoryProposalAdd, Scope: projScope, Machine: valueobject.LocalMemoryMachine(),
		Type: enum.MemoryTypeUser, Name: "prop-one", Description: "d", Body: "b", Evidence: "e",
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repomemory.NewProposals(db).Add(ctx, prop); err != nil {
		t.Fatal(err)
	}

	w := do(r, http.MethodGet, "/api/memories/reset-summary", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"memories":2`) ||
		!strings.Contains(w.Body.String(), `"suggestions":1`) ||
		!strings.Contains(w.Body.String(), `"id":"p_1"`) || !strings.Contains(w.Body.String(), `"name":"Alpha"`) {
		t.Fatalf("summary %d %s", w.Code, w.Body)
	}

	for path, want := range map[string]int{
		"/api/memories":                                       http.StatusBadRequest,
		"/api/memories?scope=bogus":                           http.StatusBadRequest,
		"/api/memories?scope=all&project=p_1":                 http.StatusBadRequest,
		"/api/memories?scope=all&project=":                    http.StatusBadRequest,
		"/api/memories?scope=all&scope=all":                   http.StatusBadRequest,
		"/api/memories?scope=project&project=p_1&project=p_1": http.StatusBadRequest,
		"/api/memories?scope=project":                         http.StatusBadRequest,
		"/api/memories?scope=project&project=bad/x":           http.StatusBadRequest,
		"/api/memories?scope=project&project=p_404":           http.StatusNotFound,
	} {
		if w := do(r, http.MethodDelete, path, ""); w.Code != want {
			t.Fatalf("DELETE %s = %d, want %d (%s)", path, w.Code, want, w.Body)
		}
	}

	// A malformed escape survives URL parsing but fails the strict query
	// parse — it is a 400, never a silently dropped parameter.
	req := httptest.NewRequest(http.MethodDelete, "/api/memories", nil)
	req.URL.RawQuery = "scope=%zz"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("malformed escape = %d, want 400 (%s)", w.Code, w.Body)
	}

	w = do(r, http.MethodDelete, "/api/memories?scope=project&project=p_1", "")
	if w.Code != 200 {
		t.Fatalf("project reset %d %s", w.Code, w.Body)
	}
	var res appmemory.ResetResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Scope != "project:p_1" || res.MemoriesRemoved != 1 || res.SuggestionsCleared != 1 {
		t.Fatalf("project reset = %+v", res)
	}
	if w := do(r, http.MethodGet, "/api/memories", ""); !strings.Contains(w.Body.String(), `"total":1`) {
		t.Fatalf("list after project reset: %s", w.Body)
	}

	w = do(r, http.MethodDelete, "/api/memories?scope=all", "")
	if w.Code != 200 {
		t.Fatalf("reset all %d %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Scope != "all" || res.MemoriesRemoved != 1 || res.SuggestionsCleared != 0 {
		t.Fatalf("reset all = %+v", res)
	}
	w = do(r, http.MethodGet, "/api/memories/reset-summary", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"memories":0`) || !strings.Contains(w.Body.String(), `"projects":[]`) {
		t.Fatalf("summary after reset %d %s", w.Code, w.Body)
	}
}

// maintRooms answers place() for any thread and serves canned histories.
type maintRooms struct {
	msgs map[string][]entity.Message
}

func (r maintRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	return drepo.ConversationInfo{ID: id, Environment: enum.EnvironmentLocal}, nil
}

func (r maintRooms) LoadAt(_ context.Context, id string, _, _ int) ([]entity.Message, error) {
	return r.msgs[id], nil
}

func (r maintRooms) UpdatedSince(context.Context, time.Time) ([]string, error) {
	return nil, nil
}

// maintenanceApp wires the pass's dependencies on a scratch database.
func maintenanceApp(t *testing.T, generate appmemory.Generator) (*gin.Engine, *appmemory.App, *repomessagefeedback.Repository) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	owner, err := entity.NewMessage(enum.RoleUser, "owner words")
	if err != nil {
		t.Fatal(err)
	}
	owner.SetID("m_1")
	reply, err := entity.NewMessage(enum.RoleAssistant, "reply text")
	if err != nil {
		t.Fatal(err)
	}
	reply.SetID("m_2")
	fb := repomessagefeedback.New(db)
	app := appmemory.New(appmemory.Deps{
		Memories: repomemory.New(db), Proposals: repomemory.NewProposals(db),
		Rooms:         maintRooms{msgs: map[string][]entity.Message{"c_1": {owner, reply}}},
		Maintenance:   repomemorymaintenance.New(db),
		Feedbacks:     fb,
		MaintainAt:    func() string { return "03:00" },
		Consolidation: func() string { return "suggest" },
		Redact:        func(s string) string { return s },
	})
	if generate != nil {
		app.UseGenerator(generate)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Service: app})
	return r, app, fb
}

func rateReply(t *testing.T, fb *repomessagefeedback.Repository, reason string) {
	t.Helper()
	v, err := valueobject.NewMessageFeedback("dislike", reason, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := fb.Set(t.Context(), drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_2"}, v); err != nil {
		t.Fatal(err)
	}
}

func TestMaintenanceStatusJSON(t *testing.T) {
	r, _, _ := maintenanceApp(t, nil)
	w := do(r, http.MethodGet, "/api/memory/maintenance", "")
	if w.Code != 200 {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["at"] != "03:00" || body["lastRunAt"] != float64(0) || body["lastRunStatus"] != "never" ||
		body["lastRunError"] != "" || body["nextRunAt"].(float64) <= 0 {
		t.Fatalf("status body %s", w.Body)
	}
}

func TestMaintenanceRunConflict(t *testing.T) {
	release := make(chan struct{})
	r, _, fb := maintenanceApp(t, func(context.Context, appconversation.TextCall) (appconversation.TextAnswer, error) {
		<-release
		return appconversation.TextAnswer{Text: `{"ops":[]}`}, nil
	})
	rateReply(t, fb, "Jangan pakai bullet list di jawaban panjang")

	w := do(r, http.MethodPost, "/api/memory/maintenance/run", "")
	if w.Code != http.StatusAccepted {
		t.Fatalf("run %d %s", w.Code, w.Body)
	}
	w = do(r, http.MethodPost, "/api/memory/maintenance/run", "")
	if w.Code != http.StatusConflict {
		t.Fatalf("second run %d %s", w.Code, w.Body)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		w = do(r, http.MethodGet, "/api/memory/maintenance", "")
		if w.Code == 200 && strings.Contains(w.Body.String(), `"lastRunStatus":"ok"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pass did not finish: %s", w.Body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	fbv, err := fb.Get(t.Context(), drepo.MessageFeedbackKey{ConversationID: "c_1", MessageID: "m_2"})
	if err != nil || fbv.ProcessedAt().IsZero() {
		t.Fatalf("rating not processed: %v %v", fbv, err)
	}
}

// shortApp wires the short-memory routes on a scratch database and keeps
// the repository so a test can seed or inspect the topics.
func shortApp(t *testing.T) (*gin.Engine, *repomemoryshort.Repository) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	short := repomemoryshort.New(db)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Service: appmemory.New(appmemory.Deps{
		Memories: repomemory.New(db), Rooms: maintRooms{}, Redact: func(s string) string { return s },
		Short: short,
	})})
	return r, short
}

// seedShort stores topics label → summary at weight 1, seen on seenOn.
func seedShort(t *testing.T, short *repomemoryshort.Repository, topics map[string]string, seenOn string) {
	t.Helper()
	sm := aggregate.NewShortMemory()
	for label, summary := range topics {
		topic, err := entity.NewShortTopic("", label, summary, seenOn, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		sm.Hydrate(topic)
	}
	if err := short.Save(t.Context(), sm); err != nil {
		t.Fatal(err)
	}
}

func TestShortListEmptyIsArray(t *testing.T) {
	r, _ := shortApp(t)
	w := do(r, http.MethodGet, "/api/memory/short", "")
	if w.Code != 200 {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	if strings.TrimSpace(w.Body.String()) != `{"topics":[]}` {
		t.Fatalf("empty set is not an empty array: %s", w.Body)
	}
}

func TestShortListOrderedByTop(t *testing.T) {
	r, short := shortApp(t)
	seedShort(t, short, map[string]string{"deploys": "ship on fridays", "reviews": "read PRs"}, "2026-03-10")
	// Weight decides first: deploys outweighs reviews.
	sm, err := short.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range sm.Topics() {
		if topic.Label() == "deploys" {
			topic.SetWeight(2)
			topic.SetLastSeen("2026-03-09")
		}
	}
	if err := short.Save(t.Context(), sm); err != nil {
		t.Fatal(err)
	}

	w := do(r, http.MethodGet, "/api/memory/short", "")
	if w.Code != 200 {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	var body struct {
		Topics []struct {
			ID       string  `json:"id"`
			Label    string  `json:"label"`
			Summary  string  `json:"summary"`
			Weight   float64 `json:"weight"`
			DaysSeen int     `json:"daysSeen"`
			LastSeen string  `json:"lastSeen"`
		} `json:"topics"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Topics) != 2 || body.Topics[0].Label != "deploys" || body.Topics[1].Label != "reviews" {
		t.Fatalf("topics not in Top order: %s", w.Body)
	}
	first := body.Topics[0]
	if first.Weight != 2 || first.DaysSeen != 1 || first.LastSeen != "2026-03-09" || first.Summary != "ship on fridays" {
		t.Fatalf("topic fields lost: %s", w.Body)
	}
	if !strings.HasPrefix(first.ID, "stt_") {
		t.Fatalf("topic id %q", first.ID)
	}
}

func TestShortDelete(t *testing.T) {
	r, short := shortApp(t)
	seedShort(t, short, map[string]string{"deploys": "ship on fridays"}, "2026-03-10")
	sm, err := short.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	id := sm.Topics()[0].ID()

	if w := do(r, http.MethodDelete, "/api/memory/short/topics/"+id, ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete %d %s", w.Code, w.Body)
	}
	w := do(r, http.MethodGet, "/api/memory/short", "")
	if strings.TrimSpace(w.Body.String()) != `{"topics":[]}` {
		t.Fatalf("the topic survived: %s", w.Body)
	}
	if w := do(r, http.MethodDelete, "/api/memory/short/topics/"+id, ""); w.Code != http.StatusNotFound {
		t.Fatalf("second delete %d %s", w.Code, w.Body)
	}
	if w := do(r, http.MethodDelete, `/api/memory/short/topics/bad\id`, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad id %d %s", w.Code, w.Body)
	}
}

// learnedApp wires the learned routes on a scratch database plus a scratch
// profile directory, and keeps the repositories so a test can seed or
// inspect both sides of a promote.
func learnedApp(t *testing.T) (*gin.Engine, *repolearned.Repository, *repoprofile.Store) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	learned := repolearned.New(db)
	profiles := repoprofile.New(t.TempDir())
	profile := appprofile.New(profiles, profiles.Dir())
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Service: appmemory.New(appmemory.Deps{
		Memories: repomemory.New(db), Rooms: maintRooms{}, Redact: func(s string) string { return s },
		Learned: learned, Profile: profile, Learn: func() bool { return true }, Enabled: func() bool { return true },
	})})
	return r, learned, profiles
}

// seedLearned stores one about and one style line.
func seedLearned(t *testing.T, learned *repolearned.Repository) (aboutID, styleID string) {
	t.Helper()
	p := aggregate.NewLearnedProfile()
	if err := p.Add(enum.LearnedKindAbout, "prefers concise answers", "owner said so", "m_1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := p.Add(enum.LearnedKindStyle, "answer in Indonesian", "owner wrote it", "m_2", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := learned.Save(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	for _, l := range p.Lines() {
		if l.Kind() == enum.LearnedKindAbout {
			aboutID = l.ID()
		} else {
			styleID = l.ID()
		}
	}
	return aboutID, styleID
}

func TestLearnedList(t *testing.T) {
	r, learned, _ := learnedApp(t)
	aboutID, styleID := seedLearned(t, learned)

	w := do(r, http.MethodGet, "/api/memory/learned", "")
	if w.Code != 200 {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	var body struct {
		Enabled bool `json:"enabled"`
		About   []struct {
			ID       string `json:"id"`
			Text     string `json:"text"`
			Evidence string `json:"evidence"`
		} `json:"about"`
		Style []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"style"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Enabled || len(body.About) != 1 || body.About[0].ID != aboutID ||
		body.About[0].Text != "prefers concise answers" || body.About[0].Evidence != "owner said so" ||
		len(body.Style) != 1 || body.Style[0].ID != styleID {
		t.Fatalf("learned view wrong: %s", w.Body)
	}
}

func TestLearnedDelete(t *testing.T) {
	r, learned, _ := learnedApp(t)
	aboutID, _ := seedLearned(t, learned)

	if w := do(r, http.MethodDelete, "/api/memory/learned/"+aboutID, ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete %d %s", w.Code, w.Body)
	}
	w := do(r, http.MethodGet, "/api/memory/learned", "")
	var body struct {
		About []struct{ ID string } `json:"about"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.About) != 0 {
		t.Fatalf("the line survived: %s", w.Body)
	}
	if w := do(r, http.MethodDelete, "/api/memory/learned/"+aboutID, ""); w.Code != http.StatusNotFound {
		t.Fatalf("second delete %d %s", w.Code, w.Body)
	}
}

func TestLearnedPromoteAboutAppendsUserMD(t *testing.T) {
	r, learned, profiles := learnedApp(t)
	aboutID, styleID := seedLearned(t, learned)

	w := do(r, http.MethodPost, "/api/memory/learned/"+aboutID+"/promote", "")
	if w.Code != 200 {
		t.Fatalf("promote %d %s", w.Code, w.Body)
	}
	user, soul, err := profiles.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(user, "prefers concise answers") || strings.Contains(soul, "concise") {
		t.Fatalf("about line did not land in user.md: user=%q soul=%q", user, soul)
	}
	if _, found, err := learned.Get(t.Context(), aboutID); err != nil || found {
		t.Fatalf("learned line survived promote: %v %v", found, err)
	}
	if _, found, _ := learned.Get(t.Context(), styleID); !found {
		t.Fatal("the style line was touched")
	}
}

func TestLearnedPromoteStyleAppendsSoulMD(t *testing.T) {
	r, learned, profiles := learnedApp(t)
	_, styleID := seedLearned(t, learned)

	if w := do(r, http.MethodPost, "/api/memory/learned/"+styleID+"/promote", ""); w.Code != 200 {
		t.Fatalf("promote %d %s", w.Code, w.Body)
	}
	user, soul, err := profiles.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(soul, "answer in Indonesian") || strings.Contains(user, "Indonesian") {
		t.Fatalf("style line did not land in soul.md: user=%q soul=%q", user, soul)
	}
}

func TestLearnedPromoteFullProfileIs413(t *testing.T) {
	r, learned, profiles := learnedApp(t)
	aboutID, _ := seedLearned(t, learned)
	// Fill user.md to the 8 KB cap so the append cannot fit.
	if err := profiles.Write(t.Context(), "user.md", strings.Repeat("x", 8170)); err != nil {
		t.Fatal(err)
	}

	w := do(r, http.MethodPost, "/api/memory/learned/"+aboutID+"/promote", "")
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("promote %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "user.md is full. Shorten it, then move the line again.") {
		t.Fatalf("413 copy wrong: %s", w.Body)
	}
	user, _, err := profiles.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(user, "concise") {
		t.Fatal("the file changed on a refused promote")
	}
	if _, found, _ := learned.Get(t.Context(), aboutID); !found {
		t.Fatal("the learned line was deleted on a refused promote")
	}
}

func TestLearnedPromoteGoneIs404(t *testing.T) {
	r, _, _ := learnedApp(t)
	if w := do(r, http.MethodPost, "/api/memory/learned/ll_nope/promote", ""); w.Code != http.StatusNotFound {
		t.Fatalf("promote gone %d %s", w.Code, w.Body)
	}
	if w := do(r, http.MethodDelete, "/api/memory/learned/ll_nope", ""); w.Code != http.StatusNotFound {
		t.Fatalf("delete gone %d %s", w.Code, w.Body)
	}
}
