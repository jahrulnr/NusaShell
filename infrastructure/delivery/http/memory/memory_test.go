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

	"github.com/gin-gonic/gin"

	appmemory "github.com/jahrulnr/nusashell/application/memory"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repomemory "github.com/jahrulnr/nusashell/infrastructure/repository/memory"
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
	Register(r.Group("/api"), appmemory.New(appmemory.Deps{
		Memories: memRepo, Resets: memRepo, Projects: repoproject.New(db), Proposals: repomemory.NewProposals(db),
		Redact: func(s string) string { return s },
	}))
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
	for i := 0; i < 120; i++ {
		desc := "desc"
		if i >= 110 {
			desc = "special desc"
		}
		m, err := aggregate.NewMemory("", valueobject.GlobalMemoryScope(), enum.MemoryTypeUser,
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
			ConversationID: conv, MessageID: "m_1", Op: enum.MemoryProposalAdd, Scope: valueobject.GlobalMemoryScope(),
			Type: enum.MemoryTypeUser, Name: name, Description: "d", Body: "b", Evidence: "e",
		}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := props.Add(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 1150; i++ {
		add("c_new", fmt.Sprintf("fresh-%04d", i))
	}
	for i := 0; i < 50; i++ {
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
			ConversationID: "c_1", MessageID: "m_1", Op: enum.MemoryProposalAdd, Scope: valueobject.GlobalMemoryScope(),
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
		ConversationID: "c_1", MessageID: "m_1", Op: enum.MemoryProposalAdd, Scope: projScope,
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
