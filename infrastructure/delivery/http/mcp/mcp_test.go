package httpmcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appcontrol "github.com/jahrulnr/nusashell/application/control"
	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appproject "github.com/jahrulnr/nusashell/application/project"
	httpproject "github.com/jahrulnr/nusashell/infrastructure/delivery/http/project"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
	"github.com/jahrulnr/nusashell/infrastructure/service/mcp"
	"github.com/jahrulnr/nusashell/migration"
)

// An agent's relay reaches a built-in server as its own thread, and only
// with that thread's token.
func TestRelay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	grants := deliverymcp.NewGrants()
	echo := deliverymcp.Catalog{
		Name:  "echo",
		Tools: []mcp.Tool{{Name: "whoami", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Call: func(_ context.Context, convID, tool string, args json.RawMessage) (mcp.Result, error) {
			if tool != "whoami" {
				return mcp.Result{}, errors.New("no such tool")
			}
			return mcp.TextResult(convID + " " + string(args)), nil
		},
	}
	r := gin.New()
	Register(r.Group("/api"), Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{echo}})
	srv := httptest.NewServer(r)
	defer srv.Close()

	connect := func(token, server string) (*mcp.Client, error) {
		a, b := net.Pipe()
		errc := make(chan error, 1)
		go func() { errc <- deliverymcp.Relay(context.Background(), b, b, srv.URL, token, server); b.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := mcp.Connect(ctx, a, "test", "1")
		if err != nil {
			select {
			case rerr := <-errc:
				return nil, rerr
			case <-time.After(time.Second):
			}
			return nil, err
		}
		return c, nil
	}

	launch := deliverymcp.Launch{Exec: "/bin/nusashell", URL: srv.URL, Grants: grants, Servers: []string{"echo"}}.For("c_1")
	if len(launch) != 1 || launch[0].Args[2] != "echo" || launch[0].Env[deliverymcp.EnvURL] != srv.URL {
		t.Fatalf("launch = %+v", launch)
	}
	c, err := connect(launch[0].Env[deliverymcp.EnvToken], "echo")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tools, err := c.Tools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "whoami" {
		t.Fatalf("tools = %+v, %v", tools, err)
	}
	res, err := c.Call(context.Background(), "whoami", json.RawMessage(`{"x":1}`))
	if err != nil || res.IsError || res.Text() != `c_1 {"x":1}` {
		t.Fatalf("call = %+v, %v", res, err)
	}
	res, _ = c.Call(context.Background(), "nope", nil)
	if !res.IsError || !strings.Contains(res.Text(), "no such tool") {
		t.Fatalf("unknown tool = %+v", res)
	}

	if _, err := connect("forged", "echo"); err == nil || !strings.Contains(err.Error(), "unknown thread token") {
		t.Fatalf("forged token = %v", err)
	}
	grants.Revoke("c_1")
	if _, err := connect(launch[0].Env[deliverymcp.EnvToken], "echo"); err == nil {
		t.Fatal("a revoked token must stop working")
	}
}

func TestRelayArgumentHintMatchesCatalogServer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	grants := deliverymcp.NewGrants()
	cat := deliverymcp.Catalog{
		Name:  "board",
		Tools: []mcp.Tool{{Name: "get", InputSchema: json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"}},"required":["ref"]}`)}},
		Call: func(context.Context, string, string, json.RawMessage) (mcp.Result, error) {
			return mcp.Result{}, errors.New(`ticket ref is required: "#12", "12", or the ticket id`)
		},
	}
	r := gin.New()
	Register(r.Group("/api"), Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{cat}})
	srv := httptest.NewServer(r)
	defer srv.Close()
	a, b := net.Pipe()
	errCh := make(chan error, 1)
	go func() {
		errCh <- deliverymcp.Relay(context.Background(), b, b, srv.URL, grants.Token("c_1"), "board")
		b.Close()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := mcp.Connect(ctx, a, "test", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	res, err := client.Call(ctx, "get", json.RawMessage(`{"id":"tk_x"}`))
	if err != nil || !res.IsError {
		t.Fatalf("relay call = %+v, %v; want MCP error result", res, err)
	}
	want := `ticket ref is required: "#12", "12", or the ticket id (hint: unknown argument "id" for board_get; missing required argument "ref" for board_get — it takes: ref (required))`
	if res.Text() != want {
		t.Fatalf("relay error = %q, want %q", res.Text(), want)
	}
}

// The relay's list applies the catalog's per-room filter: the resident
// thread sees every tool, another thread does not see the gated one, and a
// filter failure is a server error — never a silent full list.
func TestListFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	grants := deliverymcp.NewGrants()
	cat := deliverymcp.Catalog{
		Name: "conv",
		Tools: []mcp.Tool{
			{Name: "list", InputSchema: json.RawMessage(`{"type":"object"}`)},
			{Name: "delete", InputSchema: json.RawMessage(`{"type":"object"}`)},
		},
		FilterTools: func(_ context.Context, self string, tools []mcp.Tool) ([]mcp.Tool, error) {
			if self == "c_err" {
				return nil, errors.New("lookup failed")
			}
			if self == "c_boss" {
				return tools, nil
			}
			out := tools[:0]
			for _, tool := range tools {
				if tool.Name != "delete" {
					out = append(out, tool)
				}
			}
			return out, nil
		},
		Call: func(context.Context, string, string, json.RawMessage) (mcp.Result, error) {
			return mcp.TextResult("ok"), nil
		},
	}
	r := gin.New()
	Register(r.Group("/api"), Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{cat}})
	srv := httptest.NewServer(r)
	defer srv.Close()

	connect := func(convID string) (*mcp.Client, error) {
		token := grants.Token(convID)
		a, b := net.Pipe()
		errc := make(chan error, 1)
		go func() { errc <- deliverymcp.Relay(context.Background(), b, b, srv.URL, token, "conv"); b.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := mcp.Connect(ctx, a, "test", "1")
		if err != nil {
			select {
			case rerr := <-errc:
				return nil, rerr
			case <-time.After(time.Second):
			}
			return nil, err
		}
		return c, nil
	}
	names := func(c *mcp.Client) []string {
		tools, err := c.Tools(context.Background())
		if err != nil {
			t.Fatalf("tools: %v", err)
		}
		out := make([]string, 0, len(tools))
		for _, tool := range tools {
			out = append(out, tool.Name)
		}
		return out
	}

	user, err := connect("c_user")
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	if got := names(user); len(got) != 1 || got[0] != "list" {
		t.Fatalf("non-resident tools = %v", got)
	}

	boss, err := connect("c_boss")
	if err != nil {
		t.Fatal(err)
	}
	defer boss.Close()
	if got := names(boss); len(got) != 2 {
		t.Fatalf("resident tools = %v", got)
	}

	if _, err := connect("c_err"); err == nil || !strings.Contains(err.Error(), "lookup failed") && !strings.Contains(err.Error(), "could not list tools") {
		t.Fatalf("filter failure must surface, got %v", err)
	}
}

// projectEditRooms answers residency for the edit gate; the embedded Rooms
// port also covers the project use case's own room reads.
type projectEditRooms struct{ appcontrol.Rooms }

func (projectEditRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	return drepo.ConversationInfo{ID: id, Marks: valueobject.RoomMarks{Resident: id == "c_boss"}}, nil
}

// projectDeleteRooms answers residency and the room list the project delete
// releases: two rooms in the seeded project and one outside it.
type projectDeleteRooms struct {
	appcontrol.Rooms
	projectID string
	cleared   []string
}

func (r *projectDeleteRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	return drepo.ConversationInfo{ID: id, Marks: valueobject.RoomMarks{Resident: id == "c_boss"}}, nil
}

func (r *projectDeleteRooms) List(context.Context) ([]drepo.ConversationInfo, error) {
	return []drepo.ConversationInfo{
		{ID: "c_one", ProjectID: r.projectID},
		{ID: "c_two", ProjectID: r.projectID},
		{ID: "c_other"},
	}, nil
}

func (r *projectDeleteRooms) Annotate(_ context.Context, id string, a appconversation.Annotation) (bool, error) {
	if a.ProjectID != nil && *a.ProjectID == "" {
		r.cleared = append(r.cleared, id)
	}
	return true, nil
}

// edit_project is resident-only in the relay's list and in the use case, and
// its patch semantics reach the store: omitted fields keep their values, a
// refused write changes nothing, and no file on disk is touched.
func TestEditProjectThroughRelay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first, second := t.TempDir(), t.TempDir()
	for dir, body := range map[string]string{first: "first workspace marker", second: "second workspace marker"} {
		if err := os.WriteFile(filepath.Join(dir, "marker.txt"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	markerSum := func(dir string) [32]byte {
		b, err := os.ReadFile(filepath.Join(dir, "marker.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return sha256.Sum256(b)
	}
	firstSum, secondSum := markerSum(first), markerSum(second)

	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repoproject.New(db)
	rooms := projectEditRooms{}
	projects := appproject.New(repo, repoworkspace.NewLocal(), rooms)
	control := appcontrol.New(ctx, rooms, nil, nil, nil, nil, nil, repo, projects, nil, nil, nil, nil, nil)
	grants := deliverymcp.NewGrants()
	r := gin.New()
	httpproject.Register(r.Group("/api"), projects)
	Register(r.Group("/api"), Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{deliverymcp.Conversation(control)}})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	seed, err := json.Marshal(map[string]any{
		"name": "Site", "folders": []string{first}, "pinned": true, "instructions": "Keep this guidance.",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/projects", bytes.NewReader(seed))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("seed create %d: %s", rec.Code, rec.Body.String())
	}
	var created appproject.View
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" {
		t.Fatalf("seed project has no id: %s", rec.Body.String())
	}

	connect := func(convID string) (*mcp.Client, error) {
		token := grants.Token(convID)
		a, b := net.Pipe()
		errc := make(chan error, 1)
		go func() { errc <- deliverymcp.Relay(ctx, b, b, srv.URL, token, "conversation"); b.Close() }()
		c, err := mcp.Connect(ctx, a, "test", "1")
		if err != nil {
			select {
			case rerr := <-errc:
				return nil, rerr
			case <-time.After(time.Second):
			}
			return nil, err
		}
		return c, nil
	}
	toolNames := func(c *mcp.Client) []string {
		tools, err := c.Tools(ctx)
		if err != nil {
			t.Fatalf("tools: %v", err)
		}
		out := make([]string, 0, len(tools))
		for _, tool := range tools {
			out = append(out, tool.Name)
		}
		return out
	}
	call := func(c *mcp.Client, args map[string]any) mcp.Result {
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		res, err := c.Call(ctx, "edit_project", raw)
		if err != nil {
			t.Fatalf("edit_project call: %v", err)
		}
		return res
	}
	getProject := func() appproject.View {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", "/api/projects/"+created.ID, nil))
		if rec.Code != 200 {
			t.Fatalf("project get %d: %s", rec.Code, rec.Body.String())
		}
		var v appproject.View
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	user, err := connect("c_user")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { user.Close() })
	if slices.Contains(toolNames(user), "edit_project") {
		t.Fatalf("non-resident tools still offer edit_project: %v", toolNames(user))
	}
	if res := call(user, map[string]any{"id": created.ID, "name": "Sneaky"}); !res.IsError || !strings.Contains(res.Text(), "only the resident") {
		t.Fatalf("non-resident edit = %+v", res)
	}

	boss, err := connect("c_boss")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { boss.Close() })
	var editSchema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			MinItems int `json:"minItems"`
		} `json:"properties"`
	}
	foundTool := false
	for _, tool := range mustTools(t, boss) {
		if tool.Name != "edit_project" {
			continue
		}
		foundTool = true
		if err := json.Unmarshal(tool.InputSchema, &editSchema); err != nil {
			t.Fatal(err)
		}
	}
	if !foundTool {
		t.Fatalf("resident tools lost edit_project: %v", toolNames(boss))
	}
	if len(editSchema.Required) != 1 || editSchema.Required[0] != "id" {
		t.Fatalf("edit_project required = %v, want only id", editSchema.Required)
	}
	if got := editSchema.Properties["folders"]; got.MinItems != 1 {
		t.Fatalf("edit_project folders minItems = %d, want 1", got.MinItems)
	}

	// edit_project answers a receipt — ok and the project id — so the
	// stored project is read back through the owner route, not the result.
	editReceipt := func(res mcp.Result) {
		t.Helper()
		var receipt struct {
			OK           bool   `json:"ok"`
			ID           string `json:"id"`
			Instructions string `json:"instructions"`
		}
		if err := json.Unmarshal([]byte(res.Text()), &receipt); err != nil {
			t.Fatalf("edit result is not receipt JSON: %v\n%s", err, res.Text())
		}
		if !receipt.OK || receipt.ID != created.ID || receipt.Instructions != "" {
			t.Fatalf("edit receipt = %s", res.Text())
		}
	}

	res := call(boss, map[string]any{"id": created.ID, "name": "Renamed"})
	if res.IsError {
		t.Fatalf("name edit: %s", res.Text())
	}
	editReceipt(res)
	v := getProject()
	if v.Name != "Renamed" || !slices.Equal(v.Folders, created.Folders) || !v.Pinned || v.Instructions != "Keep this guidance." {
		t.Fatalf("name-only edit = %+v", v)
	}

	res = call(boss, map[string]any{"id": created.ID, "folders": []string{second, first}})
	if res.IsError {
		t.Fatalf("folders edit: %s", res.Text())
	}
	editReceipt(res)
	v = getProject()
	if v.Name != "Renamed" || len(v.Folders) != 2 || v.Folders[1] != created.Folders[0] || v.Folders[0] == created.Folders[0] ||
		!v.Pinned || v.Instructions != "Keep this guidance." {
		t.Fatalf("folders-only edit = %+v", v)
	}

	// Every refused write leaves the stored project exactly as the last
	// accepted edit left it — including a name riding an invalid folder list.
	for _, args := range []map[string]any{
		{"name": "NoID"},
		{"id": created.ID, "folders": []string{"."}},
		{"id": created.ID, "folders": []string{filepath.Join(t.TempDir(), "missing")}},
		{"id": created.ID, "name": "AtomicFail", "folders": []string{}},
	} {
		if res := call(boss, args); !res.IsError {
			t.Fatalf("refused edit args %v answered %+v", args, res)
		}
	}
	stored := getProject()
	if stored.Name != "Renamed" || len(stored.Folders) != 2 || stored.Folders[1] != created.Folders[0] ||
		stored.Folders[0] == created.Folders[0] || !stored.Pinned || stored.Instructions != "Keep this guidance." {
		t.Fatalf("refused edits changed the project: %+v", stored)
	}

	res = call(boss, map[string]any{"id": created.ID})
	if res.IsError {
		t.Fatalf("empty edit: %s", res.Text())
	}
	editReceipt(res)
	if same := getProject(); !same.UpdatedAt.Equal(stored.UpdatedAt) {
		t.Fatalf("empty edit moved updatedAt: %v -> %v", stored.UpdatedAt, same.UpdatedAt)
	}

	if got := markerSum(first); got != firstSum {
		t.Fatal("edit_project changed files in the first folder")
	}
	if got := markerSum(second); got != secondSum {
		t.Fatal("edit_project changed files in the second folder")
	}

	entries := control.Activity(appcontrol.ActivityFilter{Caller: "c_boss", Target: created.ID, Limit: 1})
	if len(entries) != 1 || entries[0].Tool != "edit_project" || entries[0].Outcome != "ok" {
		t.Fatalf("activity = %+v", entries)
	}
}

// delete_project is resident-only in the relay's list and in the use case,
// and it reaches the same hard delete the WebUI route calls: the record
// goes, the project's threads are released, files on disk stay, and the
// receipt the caller holds restores the project through the owner route.
func TestDeleteProjectThroughRelay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first, second := t.TempDir(), t.TempDir()
	for dir, body := range map[string]string{first: "first workspace marker", second: "second workspace marker"} {
		if err := os.WriteFile(filepath.Join(dir, "marker.txt"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	markerSum := func(dir string) [32]byte {
		b, err := os.ReadFile(filepath.Join(dir, "marker.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return sha256.Sum256(b)
	}
	firstSum, secondSum := markerSum(first), markerSum(second)

	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := repoproject.New(db)
	rooms := &projectDeleteRooms{}
	projects := appproject.New(repo, repoworkspace.NewLocal(), rooms)
	control := appcontrol.New(ctx, rooms, nil, nil, nil, nil, nil, repo, projects, nil, nil, nil, nil, nil)
	grants := deliverymcp.NewGrants()
	r := gin.New()
	httpproject.Register(r.Group("/api"), projects)
	Register(r.Group("/api"), Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{deliverymcp.Conversation(control)}})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	seed, err := json.Marshal(map[string]any{
		"name": "Site", "folders": []string{first}, "pinned": true, "instructions": "Keep this guidance.",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/projects", bytes.NewReader(seed))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("seed create %d: %s", rec.Code, rec.Body.String())
	}
	var created appproject.View
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" {
		t.Fatalf("seed project has no id: %s", rec.Body.String())
	}
	rooms.projectID = created.ID

	connect := func(convID string) (*mcp.Client, error) {
		token := grants.Token(convID)
		a, b := net.Pipe()
		errc := make(chan error, 1)
		go func() { errc <- deliverymcp.Relay(ctx, b, b, srv.URL, token, "conversation"); b.Close() }()
		c, err := mcp.Connect(ctx, a, "test", "1")
		if err != nil {
			select {
			case rerr := <-errc:
				return nil, rerr
			case <-time.After(time.Second):
			}
			return nil, err
		}
		return c, nil
	}
	toolNames := func(c *mcp.Client) []string {
		tools, err := c.Tools(ctx)
		if err != nil {
			t.Fatalf("tools: %v", err)
		}
		out := make([]string, 0, len(tools))
		for _, tool := range tools {
			out = append(out, tool.Name)
		}
		return out
	}
	callDelete := func(c *mcp.Client, args map[string]any) mcp.Result {
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		res, err := c.Call(ctx, "delete_project", raw)
		if err != nil {
			t.Fatalf("delete_project call: %v", err)
		}
		return res
	}
	sortedEqual := func(got, want []string) bool {
		g := append([]string(nil), got...)
		w := append([]string(nil), want...)
		slices.Sort(g)
		slices.Sort(w)
		return slices.Equal(g, w)
	}
	getStatus := func() int {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest("GET", "/api/projects/"+created.ID, nil))
		return rec.Code
	}

	user, err := connect("c_user")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { user.Close() })
	if slices.Contains(toolNames(user), "delete_project") {
		t.Fatalf("non-resident tools still offer delete_project: %v", toolNames(user))
	}
	if res := callDelete(user, map[string]any{"id": created.ID}); !res.IsError || !strings.Contains(res.Text(), "only the resident") {
		t.Fatalf("non-resident delete = %+v", res)
	}

	boss, err := connect("c_boss")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { boss.Close() })
	var deleteSchema struct {
		Required []string `json:"required"`
	}
	foundTool := false
	for _, tool := range mustTools(t, boss) {
		if tool.Name != "delete_project" {
			continue
		}
		foundTool = true
		if err := json.Unmarshal(tool.InputSchema, &deleteSchema); err != nil {
			t.Fatal(err)
		}
	}
	if !foundTool {
		t.Fatalf("resident tools lost delete_project: %v", toolNames(boss))
	}
	if len(deleteSchema.Required) != 1 || deleteSchema.Required[0] != "id" {
		t.Fatalf("delete_project required = %v, want only id", deleteSchema.Required)
	}

	res := callDelete(boss, map[string]any{"id": created.ID})
	if res.IsError {
		t.Fatalf("delete: %s", res.Text())
	}
	var deleted struct {
		Deleted  bool     `json:"deleted"`
		ID       string   `json:"id"`
		Released []string `json:"released"`
	}
	if err := json.Unmarshal([]byte(res.Text()), &deleted); err != nil {
		t.Fatalf("delete result is not JSON: %v\n%s", err, res.Text())
	}
	if !deleted.Deleted || deleted.ID != created.ID {
		t.Fatalf("delete = %+v", deleted)
	}
	if !sortedEqual(deleted.Released, []string{"c_one", "c_two"}) {
		t.Fatalf("released = %v, want [c_one c_two]", deleted.Released)
	}
	if !sortedEqual(rooms.cleared, []string{"c_one", "c_two"}) {
		t.Fatalf("annotate cleared = %v, want [c_one c_two]", rooms.cleared)
	}

	if code := getStatus(); code != 404 {
		t.Fatalf("project get after delete = %d, want 404", code)
	}
	if got := markerSum(first); got != firstSum {
		t.Fatal("delete_project changed files in the first folder")
	}
	if got := markerSum(second); got != secondSum {
		t.Fatal("delete_project changed files in the second folder")
	}

	restoreBody, err := json.Marshal(map[string]any{
		"name": created.Name, "folders": created.Folders, "instructions": created.Instructions,
		"pinned": created.Pinned, "released": deleted.Released,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/projects/"+created.ID+"/restore", bytes.NewReader(restoreBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("restore %d: %s", rec.Code, rec.Body.String())
	}
	var restored struct {
		Project  appproject.View `json:"project"`
		Rejoined []string        `json:"rejoined"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Project.ID != created.ID || !slices.Equal(restored.Project.Folders, created.Folders) || restored.Project.Instructions != created.Instructions {
		t.Fatalf("restored project = %+v, want id/folders/instructions of %+v", restored.Project, created)
	}
	if !sortedEqual(restored.Rejoined, deleted.Released) {
		t.Fatalf("rejoined = %v, want released %v", restored.Rejoined, deleted.Released)
	}
	if code := getStatus(); code != 200 {
		t.Fatalf("project get after restore = %d, want 200", code)
	}
	if got := markerSum(first); got != firstSum {
		t.Fatal("restore changed files in the first folder")
	}
	if got := markerSum(second); got != secondSum {
		t.Fatal("restore changed files in the second folder")
	}

	entries := control.Activity(appcontrol.ActivityFilter{Caller: "c_boss", Target: created.ID, Limit: 1})
	if len(entries) != 1 || entries[0].Tool != "delete_project" || entries[0].Outcome != "ok" {
		t.Fatalf("activity = %+v", entries)
	}
}

// keepAlive true on the call body marks the catalog's context; a call
// without the field is not marked.
func TestCallKeepAliveReachesCatalog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	grants := deliverymcp.NewGrants()
	seen := make(chan bool, 2)
	cat := deliverymcp.Catalog{
		Name:  "fusion",
		Tools: []mcp.Tool{{Name: "sidekick", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Call: func(ctx context.Context, convID, tool string, args json.RawMessage) (mcp.Result, error) {
			seen <- mcp.KeepsAlive(ctx)
			return mcp.TextResult(convID + " " + tool), nil
		},
	}
	r := gin.New()
	Register(r.Group("/api"), Deps{Grants: grants, Catalogs: []deliverymcp.Catalog{cat}})
	post := func(body string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/mcp/fusion", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+grants.Token("c_1"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("post %s = %d: %s", body, w.Code, w.Body.String())
		}
	}

	post(`{"tool":"sidekick","arguments":{},"keepAlive":true}`)
	if !<-seen {
		t.Fatal("keepAlive true did not reach the catalog")
	}
	post(`{"tool":"sidekick","arguments":{}}`)
	if <-seen {
		t.Fatal("a call without keepAlive reached the catalog as kept alive")
	}
}

func mustTools(t *testing.T, c *mcp.Client) []mcp.Tool {
	t.Helper()
	tools, err := c.Tools(context.Background())
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	return tools
}
