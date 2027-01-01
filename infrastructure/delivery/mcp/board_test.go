package deliverymcp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	appboard "github.com/jahrulnr/nusashell/application/board"
	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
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
func (r boardRooms) Exists(_ context.Context, id string) (bool, error) {
	_, ok := r[id]
	return ok, nil
}

type boardSpawnFake struct {
	calls  []appboard.ThreadSpawn
	thread appboard.SpawnedThread
	err    error
}

func (s *boardSpawnFake) SpawnThread(_ context.Context, in appboard.ThreadSpawn) (appboard.SpawnedThread, error) {
	s.calls = append(s.calls, in)
	if s.err != nil {
		return appboard.SpawnedThread{}, s.err
	}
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

// The relay's list applies the catalog's project gate: a thread outside a
// project — or one the store does not know — sees an empty tool set, a
// project thread sees all ten, and calls stay gated in ThreadScope either
// way.
func TestBoardCatalogFilterTools(t *testing.T) {
	cat, _ := boardCatalogFixture(t)
	filtered := func(self string) []string {
		tools, err := cat.FilterTools(context.Background(), self, cat.Tools)
		if err != nil {
			t.Fatalf("FilterTools(%q): %v", self, err)
		}
		out := make([]string, 0, len(tools))
		for _, tool := range tools {
			out = append(out, tool.Name)
		}
		return out
	}
	for _, self := range []string{"c_no", "c_missing", ""} {
		if got := filtered(self); len(got) != 0 {
			t.Fatalf("FilterTools(%q) = %v, want no tools", self, got)
		}
	}
	got := filtered("c_a")
	want := []string{"list", "get", "create", "update", "comment", "watch", "unwatch", "archive", "restore", "delete"}
	if !slices.Equal(got, want) {
		t.Fatalf("FilterTools(c_a) = %v, want %v", got, want)
	}
	// The gate narrows the list only: a project-less caller's call still
	// reaches ThreadScope's refusal.
	if _, err := callBoard(t, cat, "c_no", "list", `{}`); err == nil || !strings.Contains(err.Error(), "not in a project") {
		t.Fatalf("non-project call err=%v", err)
	}
}

func TestBoardGetArgumentHintsAndPassesThroughValidExtraArguments(t *testing.T) {
	cat, _ := boardCatalogFixture(t)
	server := cat.Server("c_a")

	_, err := server.Call(context.Background(), "get", json.RawMessage(`{"id":"tk_x"}`))
	if err == nil {
		t.Fatal("wrong-key call should fail")
	}
	for _, want := range []string{
		`unknown argument "id" for board_get`,
		`missing required argument "ref" for board_get`,
		`ref (required)`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}

	_, err = server.Call(context.Background(), "get", json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), `ticket ref is required: "#12", "12", or the ticket id`) || !strings.Contains(err.Error(), `missing required argument "ref"`) {
		t.Fatalf("empty ref error = %v", err)
	}

	if _, err := callBoard(t, cat, "c_a", "create", `{"title":"Hint test"}`); err != nil {
		t.Fatal(err)
	}
	res, err := server.Call(context.Background(), "get", json.RawMessage(`{"ref":"#1","note":"x"}`))
	if err != nil || strings.Contains(res.Content[0].Text, "hint:") {
		t.Fatalf("valid ref with tolerated extra argument = %+v, %v", res, err)
	}
	_, err = server.Call(context.Background(), "get", json.RawMessage(`{"ref":"#999"}`))
	if err == nil || err.Error() != "ticket not found" || strings.Contains(err.Error(), "hint:") {
		t.Fatalf("missing ticket error = %v, want original not-found without hint", err)
	}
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
	if !strings.Contains(out, `"ref": "#1"`) || strings.Contains(out, `"body"`) || strings.Contains(out, `"title"`) {
		t.Fatalf("clear body receipt: %s", out)
	}
	out, err = callBoard(t, cat, "c_a", "get", `{"ref":"#1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"body": ""`) || !strings.Contains(out, `"backend"`) {
		t.Fatalf("cleared body not stored: %s", out)
	}
	if _, err = callBoard(t, cat, "c_a", "update", `{"ref":"#1","clear":["labels"]}`); err != nil {
		t.Fatal(err)
	}
	out, err = callBoard(t, cat, "c_a", "get", `{"ref":"#1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"labels": null`) {
		t.Fatalf("clear labels: %s", out)
	}
}

// The write tools answer receipts, not the ticket or comment the caller
// sent: create and update carry ref, id, status, and assignee when set;
// comment carries the new comment's id; archive and restore carry ok.
// The stored content is read back through get.
func TestBoardWriteReceipts(t *testing.T) {
	cat, spawner := boardCatalogFixture(t)

	out, err := callBoard(t, cat, "c_a", "create", `{"title":"Receipt ticket","body":"the full description","assignee":"@bear"}`)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Ref      string `json:"ref"`
		ID       string `json:"id"`
		Status   string `json:"status"`
		Assignee string `json:"assignee"`
		Title    string `json:"title"`
		Body     string `json:"body"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("create receipt is not JSON: %v\n%s", err, out)
	}
	if created.Ref != "#1" || created.ID == "" || created.Status != "backlog" || created.Assignee != "@bear" {
		t.Fatalf("create receipt = %+v\n%s", created, out)
	}
	if created.Title != "" || created.Body != "" || strings.Contains(out, "the full description") {
		t.Fatalf("create receipt echoes the ticket:\n%s", out)
	}
	out, err = callBoard(t, cat, "c_a", "get", `{"ref":"#1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"body": "the full description"`) || !strings.Contains(out, `"title": "Receipt ticket"`) {
		t.Fatalf("get does not show the stored ticket:\n%s", out)
	}

	out, err = callBoard(t, cat, "c_a", "update", `{"ref":"#1","status":"in_progress"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"ref": "#1"`) || !strings.Contains(out, `"status": "in_progress"`) || strings.Contains(out, `"body"`) {
		t.Fatalf("update receipt = %s", out)
	}

	out, err = callBoard(t, cat, "c_a", "comment", `{"ref":"#1","body":"a progress note"}`)
	if err != nil {
		t.Fatal(err)
	}
	var comment struct {
		OK        bool   `json:"ok"`
		CommentID string `json:"commentId"`
		Body      string `json:"body"`
	}
	if err := json.Unmarshal([]byte(out), &comment); err != nil {
		t.Fatalf("comment receipt is not JSON: %v\n%s", err, out)
	}
	if !comment.OK || !strings.HasPrefix(comment.CommentID, "cm_") || comment.Body != "" {
		t.Fatalf("comment receipt = %+v\n%s", comment, out)
	}
	out, err = callBoard(t, cat, "c_a", "get", `{"ref":"#1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "a progress note") {
		t.Fatalf("get does not show the comment:\n%s", out)
	}

	for _, tool := range []string{"archive", "restore"} {
		out, err = callBoard(t, cat, "c_a", tool, `{"ref":"#1"}`)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		if strings.TrimSpace(out) != `{"ok":true}` {
			t.Fatalf("%s = %s", tool, out)
		}
	}

	// assignee "new" names the resolved label on success and reports the
	// spawn failure on the receipt when no room took the assignment.
	spawner.err = errors.New("spawn refused")
	out, err = callBoard(t, cat, "c_a", "create", `{"title":"Delegate","assignee":"new"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "newAgentError") || strings.Contains(out, `"assignee"`) {
		t.Fatalf("failed new-agent receipt = %s", out)
	}
}

// get pages activity by seq cursor: the first call answers the newest 100
// of 161 rows with activityPage.hasMore, and activityBefore=nextCursor
// resumes with the remaining 61. The old silent [:30] slice is gone.
func TestBoardGetPagesActivity(t *testing.T) {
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
	repo := repoboard.New(db)
	app := appboard.New(repo, boardRooms{
		"c_a": {ID: "c_a", ProjectID: "p_1", Label: "fox", Title: "Fox"},
	}, files, nil, appboard.Options{})
	t.Cleanup(app.Close)
	cat := Board(app, func(context.Context, string, string) (appboard.FileInput, error) {
		return appboard.FileInput{}, nil
	})

	out, err := callBoard(t, cat, "c_a", "create", `{"title":"Busy ticket"}`)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatal(err)
	}
	agg, err := repo.GetTicket(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	acts := make([]entity.TicketActivity, 160)
	for i := range acts {
		acts[i] = entity.TicketActivity{
			TicketID: created.ID, Actor: valueobject.OwnerActor(), Kind: enum.TicketActivityEdited,
			Field: "title", From: "a", To: "b", At: time.Now(),
		}
	}
	if err := repo.SaveTicket(context.Background(), agg, acts); err != nil {
		t.Fatal(err)
	}

	page1, err := callBoard(t, cat, "c_a", "get", `{"ref":"#1"}`)
	if err != nil {
		t.Fatal(err)
	}
	var d1 struct {
		Activity     []json.RawMessage `json:"activity"`
		ActivityPage struct {
			Total      int   `json:"total"`
			Returned   int   `json:"returned"`
			Remaining  int   `json:"remaining"`
			HasMore    bool  `json:"hasMore"`
			NextCursor int64 `json:"nextCursor"`
		} `json:"activityPage"`
	}
	if err := json.Unmarshal([]byte(page1), &d1); err != nil {
		t.Fatal(err)
	}
	if len(d1.Activity) != 100 {
		t.Fatalf("first page activity = %d, want 100 (the [:30] slice is gone)", len(d1.Activity))
	}
	if d1.ActivityPage.Total != 161 || d1.ActivityPage.Returned != 100 || d1.ActivityPage.Remaining != 61 || !d1.ActivityPage.HasMore || d1.ActivityPage.NextCursor == 0 {
		t.Fatalf("activityPage = %+v", d1.ActivityPage)
	}

	page2, err := callBoard(t, cat, "c_a", "get", `{"ref":"#1","activityBefore":`+strconv.FormatInt(d1.ActivityPage.NextCursor, 10)+`}`)
	if err != nil {
		t.Fatal(err)
	}
	var d2 struct {
		Activity     []json.RawMessage `json:"activity"`
		ActivityPage struct {
			Total     int  `json:"total"`
			Returned  int  `json:"returned"`
			Remaining int  `json:"remaining"`
			HasMore   bool `json:"hasMore"`
		} `json:"activityPage"`
	}
	if err := json.Unmarshal([]byte(page2), &d2); err != nil {
		t.Fatal(err)
	}
	if len(d2.Activity) != 61 || d2.ActivityPage.Total != 161 || d2.ActivityPage.Remaining != 0 || d2.ActivityPage.HasMore {
		t.Fatalf("second page = %d rows, pageInfo %+v", len(d2.Activity), d2.ActivityPage)
	}
}

// The get tool's schema offers the three paging parameters.
func TestBoardGetSchemaPagingParams(t *testing.T) {
	cat, _ := boardCatalogFixture(t)
	var schema json.RawMessage
	for _, tool := range cat.Tools {
		if tool.Name == "get" {
			schema = tool.InputSchema
		}
	}
	if schema == nil {
		t.Fatal("no get tool")
	}
	var parsed struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(schema, &parsed); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"commentsAfter", "commentsBefore", "activityBefore", "limit"} {
		if _, ok := parsed.Properties[p]; !ok {
			t.Fatalf("get schema missing %s: %s", p, schema)
		}
	}
}

// blockedBy rides create and update as a replacement set; get resolves the
// links both ways and list names the active blockers.
func TestBoardBlockedByLinks(t *testing.T) {
	cat, _ := boardCatalogFixture(t)
	if _, err := callBoard(t, cat, "c_a", "create", `{"title":"Blocker"}`); err != nil {
		t.Fatal(err)
	}
	out, err := callBoard(t, cat, "c_a", "create", `{"title":"Waiter","blockedBy":["#1"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"ref": "#2"`) || !strings.Contains(out, `"blocked": true`) || strings.Contains(out, `"title"`) {
		t.Fatalf("create with blockedBy: %s", out)
	}
	out, err = callBoard(t, cat, "c_a", "get", `{"ref":"#2"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"blockedBy"`) || !strings.Contains(out, `"blockedManual": false`) || !strings.Contains(out, `"title": "Blocker"`) {
		t.Fatalf("get blockedBy: %s", out)
	}
	// The blocker's own view lists the waiting ticket under blocks.
	out, err = callBoard(t, cat, "c_a", "get", `{"ref":"#1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"blocks"`) || !strings.Contains(out, `"title": "Waiter"`) {
		t.Fatalf("get blocks: %s", out)
	}
	out, err = callBoard(t, cat, "c_a", "list", `{"blocked":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 of 1 tickets") || !strings.Contains(out, "blocked by #1") {
		t.Fatalf("list blocked: %s", out)
	}
	// blockedBy: [] clears the set; the ticket is no longer effectively blocked.
	out, err = callBoard(t, cat, "c_a", "update", `{"ref":"#2","blockedBy":[]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"ref": "#2"`) || strings.Contains(out, `"blocked"`) || strings.Contains(out, `"title"`) {
		t.Fatalf("cleared blockedBy receipt: %s", out)
	}
	out, err = callBoard(t, cat, "c_a", "get", `{"ref":"#2"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"blocked": false`) || strings.Contains(out, `"title": "Blocker"`) {
		t.Fatalf("cleared blockedBy: %s", out)
	}
	// The schemas carry the new fields.
	var createSchema, updateSchema, listSchema json.RawMessage
	for _, tool := range cat.Tools {
		switch tool.Name {
		case "create":
			createSchema = tool.InputSchema
		case "update":
			updateSchema = tool.InputSchema
		case "list":
			listSchema = tool.InputSchema
		}
	}
	for name, schema := range map[string]json.RawMessage{"create": createSchema, "update": updateSchema} {
		if !strings.Contains(string(schema), "blockedBy") {
			t.Fatalf("%s schema lacks blockedBy: %s", name, schema)
		}
	}
	if !strings.Contains(string(listSchema), `"blocked"`) {
		t.Fatalf("list schema lacks blocked: %s", listSchema)
	}
}

// CB10: the get tool's commentsBefore input reaches DetailQuery — the
// newest page answers by default and the cursor walks older comments.
func TestBoardGetCommentsBeforeCursor(t *testing.T) {
	cat, _ := boardCatalogFixture(t)
	if _, err := callBoard(t, cat, "c_a", "create", `{"title":"Cursor ticket"}`); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"first", "second", "third"} {
		if _, err := callBoard(t, cat, "c_a", "comment", `{"ref":"#1","body":"`+body+`"}`); err != nil {
			t.Fatal(err)
		}
	}
	type detail struct {
		Comments []struct {
			Body string `json:"body"`
		} `json:"comments"`
		CommentsPage struct {
			Remaining  int   `json:"remaining"`
			HasMore    bool  `json:"hasMore"`
			NextCursor int64 `json:"nextCursor"`
		} `json:"commentsPage"`
	}
	get := func(args string) detail {
		t.Helper()
		out, err := callBoard(t, cat, "c_a", "get", args)
		if err != nil {
			t.Fatal(err)
		}
		var d detail
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("get %s: %v\n%s", args, err, out)
		}
		return d
	}
	bodies := func(d detail) []string {
		out := make([]string, len(d.Comments))
		for i, c := range d.Comments {
			out[i] = c.Body
		}
		return out
	}
	d := get(`{"ref":"#1","limit":2}`)
	if got := bodies(d); !slices.Equal(got, []string{"second", "third"}) {
		t.Fatalf("newest page = %v", got)
	}
	if !d.CommentsPage.HasMore || d.CommentsPage.NextCursor == 0 {
		t.Fatalf("newest page pageInfo = %+v", d.CommentsPage)
	}
	d2 := get(`{"ref":"#1","commentsBefore":` + strconv.FormatInt(d.CommentsPage.NextCursor, 10) + `}`)
	if got := bodies(d2); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("commentsBefore page = %v", got)
	}
	if d2.CommentsPage.Remaining != 0 || d2.CommentsPage.HasMore {
		t.Fatalf("commentsBefore pageInfo = %+v", d2.CommentsPage)
	}
	// Both cursors is the app's 400, surfaced as a tool error.
	if _, err := callBoard(t, cat, "c_a", "get", `{"ref":"#1","commentsAfter":1,"commentsBefore":2}`); err == nil || !strings.Contains(err.Error(), "commentsAfter and commentsBefore are exclusive") {
		t.Fatalf("both cursors err = %v, want exclusive", err)
	}
}

// The list tool's ref query ignores the other filters: a done ticket
// answers under a todo status filter.
func TestBoardListRefQueryBypassesFilters(t *testing.T) {
	cat, _ := boardCatalogFixture(t)
	if _, err := callBoard(t, cat, "c_a", "create", `{"title":"Done target","status":"done"}`); err != nil {
		t.Fatal(err)
	}
	out, err := callBoard(t, cat, "c_a", "list", `{"query":"#1","status":["todo"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1 of 1 tickets") || !strings.Contains(out, "#1 [task · done · medium] Done target") {
		t.Fatalf("ref list: %s", out)
	}
}

// mcpBoardSearch is a canned appboard.BoardIndexer for list output tests.
type mcpBoardSearch struct {
	model string
	hits  []dservice.BoardMeaningHit
}

func (f *mcpBoardSearch) Reindex(context.Context, string) {}
func (f *mcpBoardSearch) Drop(context.Context, string)    {}
func (f *mcpBoardSearch) Meaning(context.Context, string, string) (string, []dservice.BoardMeaningHit, error) {
	return f.model, f.hits, nil
}

func TestBoardMCPListSemanticOutput(t *testing.T) {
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
	app := appboard.New(repoboard.New(db), boardRooms{
		"c_a": {ID: "c_a", ProjectID: "p_1", Label: "fox", Title: "Fox"},
	}, files, nil, appboard.Options{WakeDelay: time.Second})
	t.Cleanup(app.Close)
	ctx := context.Background()
	w, err := app.Create(ctx, "p_1", valueobject.OwnerActor(), appboard.CreateInput{Title: "alpha report"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := app.Create(ctx, "p_1", valueobject.OwnerActor(), appboard.CreateInput{Title: "beta popup"})
	if err != nil {
		t.Fatal(err)
	}
	app.UseBoardSearch(&mcpBoardSearch{model: "prov/m1", hits: []dservice.BoardMeaningHit{
		{TicketID: m.ID, Score: 0.516},
		{TicketID: w.ID, Score: 0.9},
	}})
	cat := Board(app, func(context.Context, string, string) (appboard.FileInput, error) {
		return appboard.FileInput{}, nil
	})

	text, err := callBoard(t, cat, "c_a", "list", `{"query":"alpha"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "semantic: on") {
		t.Fatalf("missing semantic state:\n%s", text)
	}
	if !strings.Contains(text, "meaning 0.52") {
		t.Fatalf("missing meaning score suffix:\n%s", text)
	}
	if strings.Count(text, "meaning 0.52") != 1 {
		t.Fatalf("word hit must not carry a meaning suffix:\n%s", text)
	}

	// Empty query: exactly today's shape — no semantic segment.
	text, err = callBoard(t, cat, "c_a", "list", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, "semantic") || strings.Contains(text, "meaning") {
		t.Fatalf("empty query leaked search fields:\n%s", text)
	}
}
