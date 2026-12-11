package deliverymcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appboard "github.com/jahrulnr/nusashell/application/board"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	"github.com/jahrulnr/nusashell/migration"
)

type boardRooms map[string]drepo.ConversationInfo

func (r boardRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	if info, ok := r[id]; ok {
		return info, nil
	}
	return drepo.ConversationInfo{}, apperror.NewNotFoundError("conversation "+id, nil)
}
func (r boardRooms) List(context.Context) ([]drepo.ConversationInfo, error) {
	out := make([]drepo.ConversationInfo, 0, len(r))
	for _, info := range r {
		out = append(out, info)
	}
	return out, nil
}

type boardSpawnFake struct {
	calls  []appboard.ThreadSpawn
	thread appboard.SpawnedThread
}

func (s *boardSpawnFake) SpawnThread(_ context.Context, in appboard.ThreadSpawn) (appboard.SpawnedThread, error) {
	s.calls = append(s.calls, in)
	return s.thread, nil
}

func boardCatalogFixture(t *testing.T) (Catalog, *boardSpawnFake) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	files, err := repoupload.New(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	spawner := &boardSpawnFake{thread: appboard.SpawnedThread{ID: "c_new", Label: "newbie", Title: "Board #1: Delegate"}}
	app := appboard.New(repoboard.New(db), boardRooms{
		"c_a":  {ID: "c_a", ProjectID: "p_1", Label: "fox", Title: "Fox", ProviderID: "prov", ModelID: "m1"},
		"c_b":  {ID: "c_b", ProjectID: "p_1", Label: "bear", Title: "Bear"},
		"c_no": {ID: "c_no", Label: "free", Title: "Free"},
	}, files, nil, appboard.Options{WakeDelay: time.Second, Spawner: spawner})
	t.Cleanup(app.Close)
	return Board(app, func(context.Context, string, string) (appboard.FileInput, error) {
		return appboard.FileInput{Name: "note.txt", MediaType: "text/plain", Data: []byte("evidence")}, nil
	}), spawner
}

func callBoard(t *testing.T, cat Catalog, self, tool, args string) (string, error) {
	t.Helper()
	res, err := cat.Call(context.Background(), self, tool, json.RawMessage(args))
	if err != nil {
		return "", err
	}
	return res.Content[0].Text, nil
}

func TestBoardCatalogScopeCreateListAndMeAssignee(t *testing.T) {
	cat, _ := boardCatalogFixture(t)
	for _, tool := range []string{"list", "get", "create", "update", "comment", "watch", "unwatch", "archive", "restore", "delete"} {
		if !cat.Has(tool) {
			t.Fatalf("missing tool %s", tool)
		}
	}
	if _, err := callBoard(t, cat, "c_no", "list", `{}`); err == nil || !strings.Contains(err.Error(), "not in a project") {
		t.Fatalf("non-project thread err=%v", err)
	}
	out, err := callBoard(t, cat, "c_a", "create", `{"title":"Fix login","body":"owner sees this","kind":"bug","assignee":"me"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"ref": "#1"`) {
		t.Fatalf("create: %s", out)
	}
	out, err = callBoard(t, cat, "c_a", "list", `{"query":"login","assignee":"me"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 of 1 tickets") || !strings.Contains(out, "#1 [bug · backlog · medium] Fix login") || !strings.Contains(out, "@fox") {
		t.Fatalf("list: %s", out)
	}
	out, err = callBoard(t, cat, "c_a", "get", `{"ref":"#1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"watching": true`) || !strings.Contains(out, `"description"`) && !strings.Contains(out, `"body"`) {
		t.Fatalf("get: %s", out)
	}
}

// assignee "new" passes through create and update untouched: the board
// spawns the room on the calling thread's runtime and the answer carries
// the spawned label as the final assignee.
func TestBoardNewAgentAssigneePassthrough(t *testing.T) {
	cat, spawner := boardCatalogFixture(t)
	out, err := callBoard(t, cat, "c_a", "create", `{"title":"Delegate","body":"hand this off","assignee":"new"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"@newbie"`) || strings.Contains(out, "newAgentError") {
		t.Fatalf("create with new: %s", out)
	}
	if len(spawner.calls) != 1 || spawner.calls[0].Project != "p_1" || spawner.calls[0].Provider != "prov" || spawner.calls[0].Model != "m1" {
		t.Fatalf("spawn calls = %+v", spawner.calls)
	}
	if !strings.Contains(spawner.calls[0].Prompt, "ticket #1: Delegate") {
		t.Fatalf("prompt = %q", spawner.calls[0].Prompt)
	}
	_, err = callBoard(t, cat, "c_a", "update", `{"ref":"#1","assignee":"new"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(spawner.calls) != 2 {
		t.Fatalf("update did not spawn: %+v", spawner.calls)
	}
}

// The list filter accepts canceled and reports it; an unknown status names
// the whole accepted set.
func TestBoardListCanceledStatusAndInvalidStatus(t *testing.T) {
	cat, _ := boardCatalogFixture(t)
	if _, err := callBoard(t, cat, "c_a", "create", `{"title":"Dropped","status":"canceled"}`); err != nil {
		t.Fatal(err)
	}
	out, err := callBoard(t, cat, "c_a", "list", `{"status":["canceled"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 of 1 tickets") || !strings.Contains(out, "#1 [task · canceled · medium] Dropped") {
		t.Fatalf("list canceled: %s", out)
	}
	if _, err := callBoard(t, cat, "c_a", "list", `{"status":["bogus"]}`); err == nil || !strings.Contains(err.Error(), "backlog, todo, in_progress, review, done, canceled") {
		t.Fatalf("invalid status err = %v", err)
	}
}

// The update tool's schema offers clear with the body/labels enum, clear
// reaches the app, and the incident payload — every field present, most of
// them empty — is refused without moving the ticket.
func TestBoardUpdateClearSchemaAndIncidentPayload(t *testing.T) {
	cat, _ := boardCatalogFixture(t)

	var updateSchema json.RawMessage
	for _, tool := range cat.Tools {
		if tool.Name == "update" {
			updateSchema = tool.InputSchema
		}
	}
	if updateSchema == nil {
		t.Fatal("no update tool")
	}
	var schema struct {
		Properties map[string]struct {
			Items struct {
				Enum []string `json:"enum"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(updateSchema, &schema); err != nil {
		t.Fatal(err)
	}
	clearProp, ok := schema.Properties["clear"]
	if !ok || !slices.Equal(clearProp.Items.Enum, []string{"body", "labels"}) {
		t.Fatalf("clear schema = %+v", clearProp)
	}

	if _, err := callBoard(t, cat, "c_a", "create", `{"title":"Clear via MCP","body":"the description","labels":["backend","auth"]}`); err != nil {
		t.Fatal(err)
	}
	_, err := callBoard(t, cat, "c_a", "update", `{"ref":"#1","assignee":"me","blocked":false,"blockedReason":"","body":"","kind":"","labels":[],"priority":"","status":"in_progress","title":""}`)
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("incident payload err = %v", err)
	}
	out, err := callBoard(t, cat, "c_a", "get", `{"ref":"#1"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"body": "the description"`, `"labels": [`, `"backend"`, `"auth"`, `"status": "backlog"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("ticket changed by refused update, missing %q in:\n%s", want, out)
		}
	}

	out, err = callBoard(t, cat, "c_a", "update", `{"ref":"#1","clear":["body"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"body": ""`) || !strings.Contains(out, `"backend"`) {
		t.Fatalf("clear body: %s", out)
	}
	out, err = callBoard(t, cat, "c_a", "update", `{"ref":"#1","clear":["labels"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"labels": null`) {
		t.Fatalf("clear labels: %s", out)
	}
}
