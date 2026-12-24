package project

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appproject "github.com/jahrulnr/nusashell/application/project"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/migration"
)

type projectHTTPRooms struct{}

func (projectHTTPRooms) List(context.Context) ([]drepo.ConversationInfo, error) { return nil, nil }

func (projectHTTPRooms) Annotate(context.Context, string, appconversation.Annotation) (bool, error) {
	return true, nil
}

// setupProjectHTTP wires the real use case and repository behind the routes,
// so a request proves the body, the use case, and the stored row.
func setupProjectHTTP(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	app := appproject.New(repoproject.New(db), repoworkspace.NewLocal(), projectHTTPRooms{})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), app)
	return r, dir
}

func doProjectRequest(t *testing.T, h *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Instructions ride the create and the full edit, come back in the project
// body, and an over-cap body is a 400 whose detail names the cap.
func TestProjectHTTPInstructionsRoundTripAndCap(t *testing.T) {
	handler, dir := setupProjectHTTP(t)

	body, err := json.Marshal(map[string]any{
		"name": "Site", "folders": []string{dir}, "instructions": "Always run go test ./... first.",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := doProjectRequest(t, handler, "POST", "/api/projects", string(body))
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created["instructions"] != "Always run go test ./... first." {
		t.Fatalf("created instructions = %v", created["instructions"])
	}
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("created project has no id: %s", rec.Body.String())
	}

	rec = doProjectRequest(t, handler, "GET", "/api/projects/"+id, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Always run go test ./... first.") {
		t.Fatalf("get %d: %s", rec.Code, rec.Body.String())
	}

	updatedAt, _ := created["updatedAt"].(string)
	body, err = json.Marshal(map[string]any{
		"name": "Site", "folders": []string{dir}, "instructions": "Second version.", "updatedAt": updatedAt,
		"memoryGlobalEnabled": true, "memoryProjectEnabled": true, "localModelsOnly": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = doProjectRequest(t, handler, "PUT", "/api/projects/"+id, string(body))
	if rec.Code != 200 {
		t.Fatalf("update %d: %s", rec.Code, rec.Body.String())
	}
	var updated map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated["instructions"] != "Second version." {
		t.Fatalf("updated instructions = %v", updated["instructions"])
	}

	// Replaying the same body still carries the pre-edit revision: 409.
	rec = doProjectRequest(t, handler, "PUT", "/api/projects/"+id, string(body))
	if rec.Code != 409 {
		t.Fatalf("replayed update %d: %s", rec.Code, rec.Body.String())
	}

	// A body without the field is still a project with none.
	body, err = json.Marshal(map[string]any{
		"name": "Site", "folders": []string{dir}, "updatedAt": updated["updatedAt"],
		"memoryGlobalEnabled": true, "memoryProjectEnabled": true, "localModelsOnly": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = doProjectRequest(t, handler, "PUT", "/api/projects/"+id, string(body))
	if rec.Code != 200 {
		t.Fatalf("update without instructions %d: %s", rec.Code, rec.Body.String())
	}
	var cleared map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared["instructions"] != "" {
		t.Fatalf("omitted instructions = %v, want empty", cleared["instructions"])
	}

	// Over the cap: 400 whose detail names the limit, and nothing stored.
	over, err := json.Marshal(map[string]any{
		"name": "Big", "folders": []string{dir}, "instructions": strings.Repeat("x", aggregate.ProjectInstructionsMax+1),
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = doProjectRequest(t, handler, "POST", "/api/projects", string(over))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "project instructions exceed 16 KiB") {
		t.Fatalf("over-cap create %d: %s", rec.Code, rec.Body.String())
	}
	rec = doProjectRequest(t, handler, "GET", "/api/projects", "")
	if rec.Code != 200 {
		t.Fatalf("list %d: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Data) != 1 {
		t.Fatalf("projects after a refused create = %d, want the one project", len(list.Data))
	}
}

// The memory gates ride the owner-facing project contract: create defaults
// omitted values on, full edit requires both explicit booleans, and restore
// carries them back exactly rather than silently re-enabling memory.
func TestProjectHTTPMemoryGates(t *testing.T) {
	handler, dir := setupProjectHTTP(t)

	rec := doProjectRequest(t, handler, "POST", "/api/projects", `{"name":"Defaulted","folders":["`+dir+`"]}`)
	if rec.Code != 201 {
		t.Fatalf("create default %d: %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created["memoryGlobalEnabled"] != true || created["memoryProjectEnabled"] != true {
		t.Fatalf("omitted create gates = %v/%v", created["memoryGlobalEnabled"], created["memoryProjectEnabled"])
	}
	defaultedID, _ := created["id"].(string)

	rec = doProjectRequest(t, handler, "POST", "/api/projects", `{"name":"Gated","folders":["`+dir+`"],"memoryGlobalEnabled":false,"memoryProjectEnabled":true}`)
	if rec.Code != 201 {
		t.Fatalf("create gated %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created["memoryGlobalEnabled"] != false || created["memoryProjectEnabled"] != true {
		t.Fatalf("created gates = %v/%v", created["memoryGlobalEnabled"], created["memoryProjectEnabled"])
	}
	id, _ := created["id"].(string)

	missing, err := json.Marshal(map[string]any{
		"name": "Gated", "folders": []string{dir}, "updatedAt": created["updatedAt"],
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = doProjectRequest(t, handler, "PUT", "/api/projects/"+id, string(missing))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "required in a full edit") {
		t.Fatalf("full edit without gates %d: %s", rec.Code, rec.Body.String())
	}

	body, err := json.Marshal(map[string]any{
		"name": "Gated", "folders": []string{dir}, "updatedAt": created["updatedAt"],
		"memoryGlobalEnabled": true, "memoryProjectEnabled": false, "localModelsOnly": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = doProjectRequest(t, handler, "PUT", "/api/projects/"+id, string(body))
	if rec.Code != 200 {
		t.Fatalf("full edit gates %d: %s", rec.Code, rec.Body.String())
	}
	var updated map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated["memoryGlobalEnabled"] != true || updated["memoryProjectEnabled"] != false || updated["localModelsOnly"] != true {
		t.Fatalf("updated gates = %v/%v/%v", updated["memoryGlobalEnabled"], updated["memoryProjectEnabled"], updated["localModelsOnly"])
	}

	rec = doProjectRequest(t, handler, "DELETE", "/api/projects/"+id, "")
	if rec.Code != 200 {
		t.Fatalf("delete %d: %s", rec.Code, rec.Body.String())
	}
	restore, err := json.Marshal(map[string]any{
		"name": "Gated", "folders": []string{dir}, "released": []string{},
		"memoryGlobalEnabled": true, "memoryProjectEnabled": false, "localModelsOnly": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = doProjectRequest(t, handler, "POST", "/api/projects/"+id+"/restore", string(restore))
	if rec.Code != 201 {
		t.Fatalf("restore %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"memoryGlobalEnabled":true`) || !strings.Contains(rec.Body.String(), `"memoryProjectEnabled":false`) || !strings.Contains(rec.Body.String(), `"localModelsOnly":true`) {
		t.Fatalf("restore gates body = %s", rec.Body.String())
	}

	// Older restore callers that do not know the fields cannot disable memory
	// by accident: omitted values still mean enabled.
	rec = doProjectRequest(t, handler, "DELETE", "/api/projects/"+defaultedID, "")
	if rec.Code != 200 {
		t.Fatalf("delete defaulted %d: %s", rec.Code, rec.Body.String())
	}
	oldRestore, err := json.Marshal(map[string]any{
		"name": "Defaulted", "folders": []string{dir}, "released": []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = doProjectRequest(t, handler, "POST", "/api/projects/"+defaultedID+"/restore", string(oldRestore))
	if rec.Code != 201 {
		t.Fatalf("old restore %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"memoryGlobalEnabled":true`) || !strings.Contains(rec.Body.String(), `"memoryProjectEnabled":true`) {
		t.Fatalf("old restore gates body = %s", rec.Body.String())
	}
}
