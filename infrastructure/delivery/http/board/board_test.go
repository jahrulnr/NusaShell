package board

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appboard "github.com/jahrulnr/nusashell/application/board"
	deliverymcp "github.com/jahrulnr/nusashell/infrastructure/delivery/mcp"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	"github.com/jahrulnr/nusashell/migration"
)

type httpBoardRooms map[string]drepo.ConversationInfo

func (r httpBoardRooms) Info(_ context.Context, id string) (drepo.ConversationInfo, error) {
	return r[id], nil
}
func (httpBoardRooms) List(context.Context) ([]drepo.ConversationInfo, error) { return nil, nil }
func (r httpBoardRooms) Exists(_ context.Context, id string) (bool, error) {
	_, ok := r[id]
	return ok, nil
}

type boardHTTPSpawner struct {
	calls []appboard.ThreadSpawn
}

func (s *boardHTTPSpawner) SpawnThread(_ context.Context, in appboard.ThreadSpawn) (appboard.SpawnedThread, error) {
	s.calls = append(s.calls, in)
	return appboard.SpawnedThread{ID: "c_new", Label: "newbie", Title: in.Title}, nil
}

type boardHTTPFixture struct {
	handler   *gin.Engine
	projectID string
	spawner   *boardHTTPSpawner
	app       *appboard.App
}

func setupBoardHTTP(t *testing.T) boardHTTPFixture {
	t.Helper()
	return setupBoardHTTPWith(t, nil, 0)
}

func setupBoardHTTPWith(t *testing.T, waker appboard.Waker, wakeDelay time.Duration) boardHTTPFixture {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(dir, "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	projects := repoproject.New(db)
	project, err := aggregate.NewProject("", "Board", []string{dir}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := projects.Create(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	files, err := repoupload.New(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	spawner := &boardHTTPSpawner{}
	app := appboard.New(repoboard.New(db), httpBoardRooms{
		"c_here":  {ID: "c_here", ProjectID: project.ID()},
		"c_other": {ID: "c_other", ProjectID: "p_elsewhere"},
	}, files, waker, appboard.Options{
		WakeDelay: wakeDelay,
		Spawner:   spawner,
		ThreadRoute: func() (appboard.ThreadRoute, error) {
			return appboard.ThreadRoute{Provider: "prov", Model: "m1"}, nil
		},
	})
	t.Cleanup(app.Close)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Board: app, Projects: projects})
	return boardHTTPFixture{handler: r, projectID: project.ID(), spawner: spawner, app: app}
}

func doBoardRequest(t *testing.T, h *gin.Engine, method, path, contentType string, body *bytes.Reader) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = body
	}
	req := httptest.NewRequest(method, path, reader)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestBoardHTTPFlowFiltersMultipartFileHeadersAndDelete(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"
	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Fix login","kind":"bug","priority":"high"}`)))
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	var ticket map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &ticket); err != nil {
		t.Fatal(err)
	}
	ref := ticket["ref"].(string)
	rec = doBoardRequest(t, fx.handler, "PATCH", base+"/1", "application/json", bytes.NewReader([]byte(`{"status":"review"}`)))
	if rec.Code != 200 {
		t.Fatalf("patch %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"?q=fix&status=review&kind=bug&priority=high&sort=number&limit=10&offset=0", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("filtered list %d: %s", rec.Code, rec.Body.String())
	}

	var multipartBody bytes.Buffer
	writer := multipart.NewWriter(&multipartBody)
	if err := writer.WriteField("body", "evidence comment"); err != nil {
		t.Fatal(err)
	}
	svg, err := writer.CreatePart(map[string][]string{"Content-Disposition": {`form-data; name="files"; filename="proof.svg"`}, "Content-Type": {"image/svg+xml"}})
	if err != nil {
		t.Fatal(err)
	}
	svg.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	text, err := writer.CreatePart(map[string][]string{"Content-Disposition": {`form-data; name="files"; filename="note.txt"`}, "Content-Type": {"text/plain"}})
	if err != nil {
		t.Fatal(err)
	}
	text.Write([]byte("plain note"))
	md, err := writer.CreatePart(map[string][]string{"Content-Disposition": {`form-data; name="files"; filename="guide.md"`}, "Content-Type": {"text/markdown"}})
	if err != nil {
		t.Fatal(err)
	}
	md.Write([]byte("# Guide\n\nsteps"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	rec = doBoardRequest(t, fx.handler, "POST", base+"/1/comments", writer.FormDataContentType(), bytes.NewReader(multipartBody.Bytes()))
	if rec.Code != 201 {
		t.Fatalf("comment %d: %s", rec.Code, rec.Body.String())
	}
	var comment struct {
		Files []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &comment); err != nil {
		t.Fatal(err)
	}
	if len(comment.Files) != 3 || comment.Files[0].Path != "" {
		t.Fatalf("HTTP comment files leak path or count wrong: %+v", comment.Files)
	}
	fileURL := base + "/1/files/" + comment.Files[0].ID
	rec = doBoardRequest(t, fx.handler, "GET", fileURL, "", nil)
	if rec.Code != 200 {
		t.Fatalf("file %d: %s", rec.Code, rec.Body.String())
	}
	// An SVG opens inline under the sandbox policy: it renders as an
	// image, and its scripts can never run as a page of this origin.
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "inline;") || !strings.Contains(got, "proof.svg") {
		t.Fatalf("svg disposition = %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/svg+xml" {
		t.Fatalf("svg content type = %q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "sandbox") {
		t.Fatalf("svg CSP = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}
	// A Markdown file opens inline as plain text; download=1 saves it.
	mdURL := base + "/1/files/" + comment.Files[2].ID
	rec = doBoardRequest(t, fx.handler, "GET", mdURL, "", nil)
	if rec.Code != 200 {
		t.Fatalf("md file %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "inline;") {
		t.Fatalf("md disposition = %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("md content type = %q", got)
	}
	rec = doBoardRequest(t, fx.handler, "GET", mdURL+"?download=1", "", nil)
	if rec.Code != 200 {
		t.Fatalf("md download %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment;") {
		t.Fatalf("md download disposition = %q", got)
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"/"+ref+"?seen=1", "", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"path"`) {
		t.Fatalf("detail %d leaks path: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "DELETE", base+"/1", "", nil)
	if rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("delete %d body=%q", rec.Code, rec.Body.String())
	}
}

// A ticket is created with its description's files in one multipart call,
// files attach and detach on their own routes, and no response leaks a
// local path.
func TestBoardHTTPTicketDescriptionFiles(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"
	multipartOf := func(fields map[string]string, files map[string]string) (string, *bytes.Reader) {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		for k, v := range fields {
			if err := w.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
		for name, data := range files {
			part, err := w.CreatePart(map[string][]string{"Content-Disposition": {`form-data; name="files"; filename="` + name + `"`}, "Content-Type": {"text/plain"}})
			if err != nil {
				t.Fatal(err)
			}
			part.Write([]byte(data))
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return w.FormDataContentType(), bytes.NewReader(body.Bytes())
	}
	type view struct {
		Ref   string `json:"ref"`
		Files []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"files"`
	}
	decodeView := func(raw []byte) view {
		var v view
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	ct, body := multipartOf(map[string]string{"ticket": `{"title":"Crash on save","kind":"bug"}`}, map[string]string{"trace.txt": "stack"})
	rec := doBoardRequest(t, fx.handler, "POST", base, ct, body)
	if rec.Code != 201 {
		t.Fatalf("multipart create %d: %s", rec.Code, rec.Body.String())
	}
	created := decodeView(rec.Body.Bytes())
	if len(created.Files) != 1 || created.Files[0].Name != "trace.txt" || created.Files[0].Path != "" {
		t.Fatalf("created files = %+v", created.Files)
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1/files/"+created.Files[0].ID, "", nil)
	if rec.Code != 200 || rec.Body.String() != "stack" {
		t.Fatalf("description file read %d: %s", rec.Code, rec.Body.String())
	}

	ct, body = multipartOf(nil, map[string]string{"more.txt": "more"})
	rec = doBoardRequest(t, fx.handler, "POST", base+"/1/files", ct, body)
	if rec.Code != 200 {
		t.Fatalf("attach %d: %s", rec.Code, rec.Body.String())
	}
	if got := decodeView(rec.Body.Bytes()); len(got.Files) != 2 {
		t.Fatalf("attach files = %+v", got.Files)
	}

	rec = doBoardRequest(t, fx.handler, "GET", base+"/1", "", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"path"`) {
		t.Fatalf("detail %d leaks a path: %s", rec.Code, rec.Body.String())
	}

	rec = doBoardRequest(t, fx.handler, "DELETE", base+"/1/files/"+created.Files[0].ID, "", nil)
	if rec.Code != 200 {
		t.Fatalf("detach %d: %s", rec.Code, rec.Body.String())
	}
	if got := decodeView(rec.Body.Bytes()); len(got.Files) != 1 || got.Files[0].Name != "more.txt" {
		t.Fatalf("detach files = %+v", got.Files)
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1/files/"+created.Files[0].ID, "", nil)
	if rec.Code != 404 {
		t.Fatalf("detached file still served: %d", rec.Code)
	}

	ct, body = multipartOf(map[string]string{"title": "no ticket field"}, nil)
	if rec = doBoardRequest(t, fx.handler, "POST", base, ct, body); rec.Code != 400 {
		t.Fatalf("multipart create without ticket field = %d", rec.Code)
	}
}

// The status filter accepts canceled and returns the canceled ticket; an
// unknown status is a 400 naming the accepted set.
func TestBoardHTTPCanceledStatusFilter(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"
	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Dropped","status":"canceled"}`)))
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"?status=canceled", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total":1`) || !strings.Contains(rec.Body.String(), `"status":"canceled"`) {
		t.Fatalf("canceled filter %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"?status=bogus", "", nil)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "backlog, todo, in_progress, review, done, canceled") {
		t.Fatalf("invalid status %d: %s", rec.Code, rec.Body.String())
	}
}

// The owner-facing routes accept assignee "new": create and update spawn a
// project room on the configured thread route and answer the spawned
// label as the final assignee — never the sentinel itself.
func TestBoardHTTPNewAgentAssignee(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"

	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Delegate","assignee":"new"}`)))
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"@newbie"`) || strings.Contains(rec.Body.String(), "newAgentError") {
		t.Fatalf("create body: %s", rec.Body.String())
	}
	if len(fx.spawner.calls) != 1 || fx.spawner.calls[0].Provider != "prov" || fx.spawner.calls[0].Model != "m1" {
		t.Fatalf("spawn calls = %+v", fx.spawner.calls)
	}

	rec = doBoardRequest(t, fx.handler, "PATCH", base+"/1", "application/json", bytes.NewReader([]byte(`{"assignee":"new"}`)))
	if rec.Code != 200 {
		t.Fatalf("update %d: %s", rec.Code, rec.Body.String())
	}
	if len(fx.spawner.calls) != 2 {
		t.Fatalf("update did not spawn: %+v", fx.spawner.calls)
	}

	// The list filter never accepts the sentinel: "new" is not an actor.
	rec = doBoardRequest(t, fx.handler, "GET", base+"?assignee=new", "", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("filter by new = %d: %s", rec.Code, rec.Body.String())
	}
}

// The owner adds and removes ticket watchers over HTTP: both routes answer
// the refreshed detail, adding a thread outside the project is a 409, a
// malformed thread id a 400, and neither route marks the ticket seen.
func TestBoardHTTPWatchers(t *testing.T) {
	fx := setupBoardHTTP(t)
	ctx := context.Background()
	// A thread-filed ticket starts owner-unread, so a watch write that
	// touched the seen mark would show up in every answer below.
	created, err := fx.app.Create(ctx, fx.projectID, valueobject.ThreadActor("c_a", "fox", "Fox room"), appboard.CreateInput{Title: "Watch me"})
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/projects/" + fx.projectID + "/tickets/" + strings.TrimPrefix(created.Ref, "#")
	watch := base + "/watch"
	type detail struct {
		Ticket struct {
			ID          string `json:"id"`
			OwnerUnread bool   `json:"ownerUnread"`
		} `json:"ticket"`
		Comments []json.RawMessage `json:"comments"`
		Activity []struct {
			Kind string `json:"kind"`
		} `json:"activity"`
		Watchers []string `json:"watchers"`
	}
	check := func(rec *httptest.ResponseRecorder, want []string) detail {
		t.Helper()
		if rec.Code != 200 {
			t.Fatalf("%d: %s", rec.Code, rec.Body.String())
		}
		var d detail
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		if d.Ticket.ID != created.ID {
			t.Fatalf("ticket id = %q, want %q", d.Ticket.ID, created.ID)
		}
		if d.Comments == nil || d.Activity == nil || d.Watchers == nil {
			t.Fatalf("detail fields missing: %s", rec.Body.String())
		}
		if !slices.Equal(d.Watchers, want) {
			t.Fatalf("watchers = %v, want %v", d.Watchers, want)
		}
		if !d.Ticket.OwnerUnread {
			t.Fatal("a watch write marked the ticket seen")
		}
		return d
	}

	rec := doBoardRequest(t, fx.handler, "POST", watch, "application/json", bytes.NewReader([]byte(`{"threadId":"c_here"}`)))
	d := check(rec, []string{"c_here"})
	if len(d.Activity) != 1 || d.Activity[0].Kind != "created" {
		t.Fatalf("activity = %+v, want the original created entry", d.Activity)
	}
	// Idempotent: the same watch again does not duplicate.
	rec = doBoardRequest(t, fx.handler, "POST", watch, "application/json", bytes.NewReader([]byte(`{"threadId":"c_here"}`)))
	check(rec, []string{"c_here"})
	// A thread outside the project cannot be added.
	rec = doBoardRequest(t, fx.handler, "POST", watch, "application/json", bytes.NewReader([]byte(`{"threadId":"c_other"}`)))
	if rec.Code != 409 {
		t.Fatalf("other-project watch %d: %s", rec.Code, rec.Body.String())
	}
	// Empty, blank, and unknown fields are all 400s.
	for _, body := range []string{`{}`, `{"threadId":""}`, `{"threadId":"  "}`, `{"threadIdx":"c_here"}`} {
		rec = doBoardRequest(t, fx.handler, "POST", watch, "application/json", bytes.NewReader([]byte(body)))
		if rec.Code != 400 {
			t.Fatalf("POST body %s → %d: %s", body, rec.Code, rec.Body.String())
		}
	}
	rec = doBoardRequest(t, fx.handler, "POST", watch, "text/plain", bytes.NewReader([]byte(`{"threadId":"c_here"}`)))
	if rec.Code != 400 {
		t.Fatalf("POST text/plain %d: %s", rec.Code, rec.Body.String())
	}

	// Removal is by query, idempotent, and answers the same detail shape.
	rec = doBoardRequest(t, fx.handler, "DELETE", watch+"?thread=c_here", "", nil)
	check(rec, []string{})
	rec = doBoardRequest(t, fx.handler, "DELETE", watch+"?thread=c_here", "", nil)
	check(rec, []string{})
	for _, suffix := range []string{"", "?thread=", "?thread=%20%20"} {
		rec = doBoardRequest(t, fx.handler, "DELETE", watch+suffix, "", nil)
		if rec.Code != 400 {
			t.Fatalf("DELETE %q → %d: %s", suffix, rec.Code, rec.Body.String())
		}
	}

	// A plain read still reports the ticket unread: no watch write marked it.
	rec = doBoardRequest(t, fx.handler, "GET", base, "", nil)
	if rec.Code != 200 {
		t.Fatalf("detail %d: %s", rec.Code, rec.Body.String())
	}
	var plain struct {
		Ticket struct {
			OwnerUnread bool `json:"ownerUnread"`
		} `json:"ticket"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &plain); err != nil {
		t.Fatal(err)
	}
	if !plain.Ticket.OwnerUnread {
		t.Fatal("watch writes cleared owner-unread")
	}
}

type boardHTTPWaker struct {
	mu    sync.Mutex
	calls []string
}

func (w *boardHTTPWaker) Wake(_ context.Context, _, text string) (appboard.WakeOutcome, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, text)
	return appboard.WakeOutcome{Delivery: "queued"}, nil
}

func (w *boardHTTPWaker) snapshot() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.calls...)
}

// The owner unwatch route drops that ticket's queued wake too: the entry
// queued before DELETE /watch never reaches the thread, while a re-watch
// queues the next change normally.
func TestBoardHTTPUnwatchDropsQueuedWake(t *testing.T) {
	waker := &boardHTTPWaker{}
	fx := setupBoardHTTPWith(t, waker, 80*time.Millisecond)
	ctx := context.Background()
	created, err := fx.app.Create(ctx, fx.projectID, valueobject.ThreadActor("c_a", "fox", "Fox room"), appboard.CreateInput{Title: "Queued wake"})
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/projects/" + fx.projectID + "/tickets/" + strings.TrimPrefix(created.Ref, "#")
	watch := base + "/watch"
	rec := doBoardRequest(t, fx.handler, "POST", watch, "application/json", bytes.NewReader([]byte(`{"threadId":"c_here"}`)))
	if rec.Code != 200 {
		t.Fatalf("watch %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := fx.app.Comment(ctx, fx.projectID, valueobject.OwnerActor(), created.Ref, appboard.CommentInput{Body: "queued note"}); err != nil {
		t.Fatal(err)
	}
	rec = doBoardRequest(t, fx.handler, "DELETE", watch+"?thread=c_here", "", nil)
	if rec.Code != 200 {
		t.Fatalf("unwatch %d: %s", rec.Code, rec.Body.String())
	}
	// Past the wake delay the dropped entry must never arrive.
	time.Sleep(300 * time.Millisecond)
	if calls := waker.snapshot(); len(calls) != 0 {
		t.Fatalf("unwatched thread woke: %v", calls)
	}
	// Re-watch and change again: the fresh event queues and delivers.
	rec = doBoardRequest(t, fx.handler, "POST", watch, "application/json", bytes.NewReader([]byte(`{"threadId":"c_here"}`)))
	if rec.Code != 200 {
		t.Fatalf("re-watch %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := fx.app.Comment(ctx, fx.projectID, valueobject.OwnerActor(), created.Ref, appboard.CommentInput{Body: "fresh note"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(waker.snapshot()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	calls := waker.snapshot()
	if len(calls) != 1 {
		t.Fatalf("wake calls = %d, want 1", len(calls))
	}
	if !strings.Contains(calls[0], "fresh note") || strings.Contains(calls[0], "queued note") {
		t.Fatalf("wake text =\n%s", calls[0])
	}
}

// The detail endpoint pages comments and activity by the same cursors the
// application defines; hasMore/nextCursor drive the walk and limit clamps.
func TestBoardHTTPDetailPaging(t *testing.T) {
	fx := setupBoardHTTP(t)
	ctx := context.Background()
	base := "/api/projects/" + fx.projectID + "/tickets"
	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Paged"}`)))
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	var ticket struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ticket); err != nil {
		t.Fatal(err)
	}
	for range 120 {
		if _, err := fx.app.Comment(ctx, fx.projectID, valueobject.OwnerActor(), ticket.Ref, appboard.CommentInput{Body: "c"}); err != nil {
			t.Fatal(err)
		}
	}
	type page struct {
		Total      int   `json:"total"`
		Returned   int   `json:"returned"`
		Remaining  int   `json:"remaining"`
		HasMore    bool  `json:"hasMore"`
		NextCursor int64 `json:"nextCursor"`
	}
	type detail struct {
		Comments     []json.RawMessage `json:"comments"`
		Activity     []json.RawMessage `json:"activity"`
		CommentsPage page              `json:"commentsPage"`
		ActivityPage page              `json:"activityPage"`
	}
	get := func(query string) detail {
		t.Helper()
		rec := doBoardRequest(t, fx.handler, "GET", base+"/"+ticket.Ref+query, "", nil)
		if rec.Code != 200 {
			t.Fatalf("detail %s → %d: %s", query, rec.Code, rec.Body.String())
		}
		var d detail
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}

	// No cursor answers the newest page: the 100 newest of 120 comments,
	// with the 20 older rows remaining behind the backward cursor.
	d1 := get("")
	if len(d1.Comments) != 100 || d1.CommentsPage.Total != 120 || d1.CommentsPage.Remaining != 20 || !d1.CommentsPage.HasMore {
		t.Fatalf("page1 comments = %d, pageInfo %+v", len(d1.Comments), d1.CommentsPage)
	}
	if d1.CommentsPage.NextCursor == 0 {
		t.Fatal("page1 hasMore without nextCursor")
	}
	// 121 activity rows (created + 120 commented): newest 100, then 21.
	if len(d1.Activity) != 100 || d1.ActivityPage.Total != 121 || d1.ActivityPage.Remaining != 21 || !d1.ActivityPage.HasMore {
		t.Fatalf("page1 activity = %d, pageInfo %+v", len(d1.Activity), d1.ActivityPage)
	}
	// commentsBefore walks the older window; activityBefore the newer one.
	d2 := get("?commentsBefore=" + strconv.FormatInt(d1.CommentsPage.NextCursor, 10) + "&activityBefore=" + strconv.FormatInt(d1.ActivityPage.NextCursor, 10))
	if len(d2.Comments) != 20 || d2.CommentsPage.Remaining != 0 || d2.CommentsPage.HasMore {
		t.Fatalf("page2 comments = %d, pageInfo %+v", len(d2.Comments), d2.CommentsPage)
	}
	if len(d2.Activity) != 21 || d2.ActivityPage.Remaining != 0 || d2.ActivityPage.HasMore {
		t.Fatalf("page2 activity = %d, pageInfo %+v", len(d2.Activity), d2.ActivityPage)
	}

	// A smaller limit pages sooner; invalid cursors and limits are 400s.
	d3 := get("?limit=10")
	if len(d3.Comments) != 10 || !d3.CommentsPage.HasMore {
		t.Fatalf("limit=10 comments = %d, pageInfo %+v", len(d3.Comments), d3.CommentsPage)
	}
	for _, q := range []string{"?limit=-1", "?commentsAfter=-1", "?commentsBefore=-1", "?activityBefore=-1", "?commentsAfter=abc", "?commentsBefore=abc", "?commentsAfter=1&commentsBefore=2"} {
		rec := doBoardRequest(t, fx.handler, "GET", base+"/"+ticket.Ref+q, "", nil)
		if rec.Code != 400 {
			t.Fatalf("%s → %d: %s", q, rec.Code, rec.Body.String())
		}
	}
	// CB9: a non-integer commentsBefore names its parameter in the problem.
	rec = doBoardRequest(t, fx.handler, "GET", base+"/"+ticket.Ref+"?commentsBefore=abc", "", nil)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "commentsBefore must be an integer") {
		t.Fatalf("commentsBefore=abc → %d: %s", rec.Code, rec.Body.String())
	}
}

// blockedBy rides POST and PATCH bodies; the detail and list answers carry
// the resolved links and the effective blocked state.
func TestBoardHTTPBlockedBy(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"

	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Blocker"}`)))
	if rec.Code != 201 {
		t.Fatalf("create blocker %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Waiter","blockedBy":["#1"]}`)))
	if rec.Code != 201 {
		t.Fatalf("create waiter %d: %s", rec.Code, rec.Body.String())
	}
	var waiter map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &waiter); err != nil {
		t.Fatal(err)
	}
	if waiter["blocked"] != true || waiter["blockedManual"] != false {
		t.Fatalf("create waiter blocked fields: %v", waiter)
	}
	by, _ := waiter["blockedBy"].([]any)
	if len(by) != 1 {
		t.Fatalf("create waiter blockedBy = %v", waiter["blockedBy"])
	}

	rec = doBoardRequest(t, fx.handler, "GET", base+"/2", "", nil)
	if rec.Code != 200 {
		t.Fatalf("detail %d: %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Ticket struct {
			Blocked   bool `json:"blocked"`
			BlockedBy []struct {
				Ref    string `json:"ref"`
				Title  string `json:"title"`
				Status string `json:"status"`
			} `json:"blockedBy"`
			Blocks []struct {
				Ref string `json:"ref"`
			} `json:"blocks"`
		} `json:"ticket"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if !detail.Ticket.Blocked || len(detail.Ticket.BlockedBy) != 1 || detail.Ticket.BlockedBy[0].Ref != "#1" || detail.Ticket.BlockedBy[0].Title != "Blocker" {
		t.Fatalf("detail ticket = %+v", detail.Ticket)
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Ticket.Blocks) != 1 || detail.Ticket.Blocks[0].Ref != "#2" {
		t.Fatalf("blocker blocks = %+v", detail.Ticket.Blocks)
	}

	// The list filter and items agree.
	rec = doBoardRequest(t, fx.handler, "GET", base+"?blocked=1", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total":1`) || !strings.Contains(rec.Body.String(), `"ref":"#2"`) {
		t.Fatalf("blocked list %d: %s", rec.Code, rec.Body.String())
	}

	// PATCH replaces the set; [] clears it.
	rec = doBoardRequest(t, fx.handler, "PATCH", base+"/2", "application/json", bytes.NewReader([]byte(`{"blockedBy":[]}`)))
	if rec.Code != 200 {
		t.Fatalf("clear patch %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"blocked": true`) {
		t.Fatalf("cleared ticket still blocked: %s", rec.Body.String())
	}
}

// Pin-down: board_get, board_list, and the HTTP detail must report the same
// effective blocked state for one ticket — they all read the one view
// builder, and this test proves no adapter recomputes it.
func TestBoardBlockedConsistencyAcrossSurfaces(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"

	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Blocker"}`)))
	if rec.Code != 201 {
		t.Fatalf("create blocker %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Waiter","blockedBy":["#1"]}`)))
	if rec.Code != 201 {
		t.Fatalf("create waiter %d: %s", rec.Code, rec.Body.String())
	}

	cat := deliverymcp.Board(fx.app, func(context.Context, string, string) (appboard.FileInput, error) {
		return appboard.FileInput{}, nil
	})

	// MCP get: JSON detail.
	res, err := cat.Call(context.Background(), "c_here", "get", json.RawMessage(`{"ref":"2"}`))
	if err != nil {
		t.Fatalf("mcp get: %v", err)
	}
	var mcpGet struct {
		Ticket struct {
			Blocked   bool `json:"blocked"`
			BlockedBy []struct {
				Ref string `json:"ref"`
			} `json:"blockedBy"`
			Blocks []struct {
				Ref string `json:"ref"`
			} `json:"blocks"`
		} `json:"ticket"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), &mcpGet); err != nil {
		t.Fatalf("mcp get json: %v\n%s", err, res.Content[0].Text)
	}
	if !mcpGet.Ticket.Blocked || len(mcpGet.Ticket.BlockedBy) != 1 || mcpGet.Ticket.BlockedBy[0].Ref != "#1" {
		t.Fatalf("mcp get ticket = %+v", mcpGet.Ticket)
	}

	// MCP list: the #2 line carries the effective marker and the blocker refs.
	res, err = cat.Call(context.Background(), "c_here", "list", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("mcp list: %v", err)
	}
	var line2 string
	for line := range strings.SplitSeq(res.Content[0].Text, "\n") {
		if strings.Contains(line, "#2") {
			line2 = line
		}
	}
	if !strings.Contains(line2, "blocked") || !strings.Contains(line2, "blocked by #1") {
		t.Fatalf("mcp list #2 line = %q", line2)
	}

	// HTTP detail and list agree.
	rec = doBoardRequest(t, fx.handler, "GET", base+"/2", "", nil)
	if rec.Code != 200 {
		t.Fatalf("http detail %d: %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Ticket struct {
			Blocked   bool `json:"blocked"`
			BlockedBy []struct {
				Ref string `json:"ref"`
			} `json:"blockedBy"`
		} `json:"ticket"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if !detail.Ticket.Blocked || len(detail.Ticket.BlockedBy) != 1 || detail.Ticket.BlockedBy[0].Ref != "#1" {
		t.Fatalf("http detail ticket = %+v", detail.Ticket)
	}
	rec = doBoardRequest(t, fx.handler, "GET", base, "", nil)
	if rec.Code != 200 {
		t.Fatalf("http list %d: %s", rec.Code, rec.Body.String())
	}
	var list struct {
		Tickets []struct {
			Ref     string `json:"ref"`
			Blocked bool   `json:"blocked"`
		} `json:"tickets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	var httpRow *struct {
		Ref     string `json:"ref"`
		Blocked bool   `json:"blocked"`
	}
	for i := range list.Tickets {
		if list.Tickets[i].Ref == "#2" {
			httpRow = &list.Tickets[i]
		}
	}
	if httpRow == nil || !httpRow.Blocked {
		t.Fatalf("http list #2 row = %+v", httpRow)
	}
}

// A query that is exactly a ticket ref ignores the status filter: the
// done ticket answers under status=todo, and a missing number is empty.
func TestBoardHTTPRefQueryBypassesStatusFilter(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"
	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Done target","status":"done"}`)))
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"?q=%231&status=todo", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total":1`) || !strings.Contains(rec.Body.String(), `"number":1`) {
		t.Fatalf("ref query %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"?q=%23999&status=todo", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total":0`) {
		t.Fatalf("missing ref %d: %s", rec.Code, rec.Body.String())
	}
}

// httpBoardSearch is a canned appboard.BoardIndexer for response-shape tests.
type httpBoardSearch struct {
	model string
	hits  []dservice.BoardMeaningHit
	err   error
}

func (f *httpBoardSearch) Reindex(context.Context, string) {}
func (f *httpBoardSearch) Drop(context.Context, string)    {}
func (f *httpBoardSearch) Meaning(context.Context, string, string) (string, []dservice.BoardMeaningHit, error) {
	return f.model, f.hits, f.err
}

func TestBoardHTTPListSemanticFields(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"
	ctx := context.Background()
	owner := valueobject.OwnerActor()
	w1, err := fx.app.Create(ctx, fx.projectID, owner, appboard.CreateInput{Title: "alpha report"})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := fx.app.Create(ctx, fx.projectID, owner, appboard.CreateInput{Title: "beta popup"})
	if err != nil {
		t.Fatal(err)
	}
	fx.app.UseBoardSearch(&httpBoardSearch{model: "prov/m1", hits: []dservice.BoardMeaningHit{
		{TicketID: m1.ID, Score: 0.52},
		{TicketID: w1.ID, Score: 0.9}, // word hit: deduplicated
	}})

	rec := doBoardRequest(t, fx.handler, "GET", base+"?q=alpha", "", nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Semantic string `json:"semantic"`
		Tickets  []struct {
			ID    string  `json:"id"`
			Match string  `json:"match"`
			Score float64 `json:"score"`
		} `json:"tickets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Semantic != "on" || len(out.Tickets) != 2 {
		t.Fatalf("list = %s", rec.Body.String())
	}
	if out.Tickets[0].ID != w1.ID || out.Tickets[0].Match != "word" || out.Tickets[0].Score != 0 {
		t.Fatalf("word row = %+v", out.Tickets[0])
	}
	if out.Tickets[1].ID != m1.ID || out.Tickets[1].Match != "meaning" || out.Tickets[1].Score != 0.52 {
		t.Fatalf("meaning row = %+v", out.Tickets[1])
	}

	// Empty query: no semantic field at all.
	rec = doBoardRequest(t, fx.handler, "GET", base, "", nil)
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["semantic"]; ok {
		t.Fatalf("empty query emitted semantic: %s", rec.Body.String())
	}
}

func TestBoardHTTPCommentEditDelete(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"
	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Comment rules"}`)))
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	commentsURL := base + "/1/comments"
	rec = doBoardRequest(t, fx.handler, "POST", commentsURL, "application/json", bytes.NewReader([]byte(`{"body":"draft wording"}`)))
	if rec.Code != 201 {
		t.Fatalf("comment %d: %s", rec.Code, rec.Body.String())
	}
	var comment struct {
		ID   string `json:"id"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &comment); err != nil {
		t.Fatal(err)
	}
	commentURL := commentsURL + "/" + comment.ID

	// Missing body field and malformed JSON are both 400.
	for _, payload := range []string{`{}`, `{"body":123}`, `not json`} {
		rec = doBoardRequest(t, fx.handler, "PATCH", commentURL, "application/json", bytes.NewReader([]byte(payload)))
		if rec.Code != 400 {
			t.Fatalf("patch %s -> %d: %s", payload, rec.Code, rec.Body.String())
		}
	}
	rec = doBoardRequest(t, fx.handler, "PATCH", commentURL, "application/json", bytes.NewReader([]byte(`{"body":"edited wording"}`)))
	if rec.Code != 200 {
		t.Fatalf("edit %d: %s", rec.Code, rec.Body.String())
	}
	var edited struct {
		ID   string `json:"id"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &edited); err != nil {
		t.Fatal(err)
	}
	if edited.ID != comment.ID || edited.Body != "edited wording" {
		t.Fatalf("edited comment = %+v", edited)
	}
	if strings.Contains(rec.Body.String(), `"path"`) {
		t.Fatalf("edit leaks a file path: %s", rec.Body.String())
	}

	// A thread-authored comment refuses the owner edit path.
	threadComment, err := fx.app.Comment(context.Background(), fx.projectID, valueobject.ThreadActor("c_here", "here", "Here room"), "1", appboard.CommentInput{Body: "thread note"})
	if err != nil {
		t.Fatal(err)
	}
	rec = doBoardRequest(t, fx.handler, "PATCH", commentsURL+"/"+threadComment.ID, "application/json", bytes.NewReader([]byte(`{"body":"owner over thread"}`)))
	if rec.Code != 403 {
		t.Fatalf("thread comment edit %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "PATCH", commentsURL+"/cm_missing", "application/json", bytes.NewReader([]byte(`{"body":"ghost"}`)))
	if rec.Code != 404 {
		t.Fatalf("unknown comment edit %d: %s", rec.Code, rec.Body.String())
	}

	// Archived tickets refuse comment changes.
	rec = doBoardRequest(t, fx.handler, "POST", base+"/1/archive", "application/json", nil)
	if rec.Code != 200 {
		t.Fatalf("archive %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "PATCH", commentURL, "application/json", bytes.NewReader([]byte(`{"body":"too late"}`)))
	if rec.Code != 409 {
		t.Fatalf("archived edit %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "POST", base+"/1/restore", "application/json", nil)
	if rec.Code != 200 {
		t.Fatalf("restore %d: %s", rec.Code, rec.Body.String())
	}

	rec = doBoardRequest(t, fx.handler, "DELETE", commentURL, "", nil)
	if rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("delete %d body=%q", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1?commentsAfter=0", "", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), comment.ID) {
		t.Fatalf("detail still lists deleted comment %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "DELETE", commentURL, "", nil)
	if rec.Code != 404 {
		t.Fatalf("repeat delete %d: %s", rec.Code, rec.Body.String())
	}
	// The thread comment survives untouched.
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1?commentsAfter=0", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), threadComment.ID) {
		t.Fatalf("thread comment missing after owner delete %d: %s", rec.Code, rec.Body.String())
	}
}

// GET one comment is the read a commentChange client makes: any stored
// comment answers — thread-authored included — with attachment paths
// stripped, while a missing, wrong-ticket, or wrong-project id is 404.
func TestBoardHTTPGetComment(t *testing.T) {
	fx := setupBoardHTTP(t)
	ctx := context.Background()
	base := "/api/projects/" + fx.projectID + "/tickets"
	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Readable comments"}`)))
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Other ticket"}`)))
	if rec.Code != 201 {
		t.Fatalf("create other %d: %s", rec.Code, rec.Body.String())
	}
	ownerComment, err := fx.app.Comment(ctx, fx.projectID, valueobject.OwnerActor(), "1", appboard.CommentInput{
		Body:  "owner note",
		Files: []appboard.FileInput{{Name: "ev.txt", Data: []byte("x")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	threadComment, err := fx.app.Comment(ctx, fx.projectID, valueobject.ThreadActor("c_here", "here", "Here room"), "1", appboard.CommentInput{Body: "thread note"})
	if err != nil {
		t.Fatal(err)
	}
	otherComment, err := fx.app.Comment(ctx, fx.projectID, valueobject.OwnerActor(), "2", appboard.CommentInput{Body: "elsewhere"})
	if err != nil {
		t.Fatal(err)
	}

	// A thread-authored comment reads back — no owner restriction on reads.
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1/comments/"+threadComment.ID, "", nil)
	if rec.Code != 200 {
		t.Fatalf("thread comment get %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		ID     string `json:"id"`
		Body   string `json:"body"`
		Author struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		} `json:"author"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != threadComment.ID || got.Body != "thread note" || got.Author.Kind != "thread" || got.Author.ID != "c_here" {
		t.Fatalf("thread comment view = %+v", got)
	}

	// The owner comment answers with its file listed but no storage path.
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1/comments/"+ownerComment.ID, "", nil)
	if rec.Code != 200 {
		t.Fatalf("owner comment get %d: %s", rec.Code, rec.Body.String())
	}
	var withFile struct {
		ID    string `json:"id"`
		Files []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &withFile); err != nil {
		t.Fatal(err)
	}
	if withFile.ID != ownerComment.ID || len(withFile.Files) != 1 || withFile.Files[0].Name != "ev.txt" {
		t.Fatalf("owner comment view = %+v", withFile)
	}
	if strings.Contains(rec.Body.String(), `"path"`) {
		t.Fatalf("comment get leaks a file path: %s", rec.Body.String())
	}

	// Archived tickets still answer reads.
	rec = doBoardRequest(t, fx.handler, "POST", base+"/1/archive", "application/json", nil)
	if rec.Code != 200 {
		t.Fatalf("archive %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1/comments/"+ownerComment.ID, "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), ownerComment.ID) {
		t.Fatalf("archived comment get %d: %s", rec.Code, rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "POST", base+"/1/restore", "application/json", nil)
	if rec.Code != 200 {
		t.Fatalf("restore %d: %s", rec.Code, rec.Body.String())
	}

	// Missing, wrong-ticket, and wrong-project reads are all 404.
	for _, path := range []string{
		base + "/1/comments/cm_missing",
		base + "/1/comments/" + otherComment.ID, // lives on ticket 2
		base + "/2/comments/" + ownerComment.ID, // lives on ticket 1
		base + "/99/comments/" + ownerComment.ID,
		"/api/projects/p_elsewhere/tickets/1/comments/" + ownerComment.ID,
	} {
		rec = doBoardRequest(t, fx.handler, "GET", path, "", nil)
		if rec.Code != 404 {
			t.Fatalf("get %s -> %d: %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestBoardHTTPActorRemovedFlag(t *testing.T) {
	fx := setupBoardHTTP(t)
	ctx := context.Background()
	base := "/api/projects/" + fx.projectID + "/tickets"
	rec := doBoardRequest(t, fx.handler, "POST", base, "application/json", bytes.NewReader([]byte(`{"title":"Actor flags"}`)))
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	// c_gone is absent from the rooms map — its stored record is gone;
	// c_here exists. Both commented while alive; the read decides.
	gone, err := fx.app.Comment(ctx, fx.projectID, valueobject.ThreadActor("c_gone", "sample", "Sample room"), "1", appboard.CommentInput{Body: "gone note"})
	if err != nil {
		t.Fatal(err)
	}
	live, err := fx.app.Comment(ctx, fx.projectID, valueobject.ThreadActor("c_here", "here", "Here room"), "1", appboard.CommentInput{Body: "live note"})
	if err != nil {
		t.Fatal(err)
	}

	rec = doBoardRequest(t, fx.handler, "GET", base+"/1", "", nil)
	if rec.Code != 200 {
		t.Fatalf("detail %d: %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Comments []struct {
			ID     string `json:"id"`
			Author struct {
				Kind    string `json:"kind"`
				ID      string `json:"id"`
				Name    string `json:"name"`
				Removed *bool  `json:"removed"`
			} `json:"author"`
		} `json:"comments"`
		Activity []struct {
			Actor struct {
				Kind    string `json:"kind"`
				Removed *bool  `json:"removed"`
			} `json:"actor"`
		} `json:"activity"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	byID := map[string]bool{}
	for _, c := range detail.Comments {
		if c.Author.Removed == nil {
			t.Fatalf("thread author %s carried no removed answer: %+v", c.Author.ID, c.Author)
		}
		byID[c.ID] = *c.Author.Removed
		if c.Author.ID == "c_gone" && (!*c.Author.Removed || c.Author.Name != "@sample") {
			t.Fatalf("gone author = %+v", c.Author)
		}
		if c.Author.ID == "c_here" && *c.Author.Removed {
			t.Fatalf("live author flagged removed: %+v", c.Author)
		}
	}
	if !byID[gone.ID] || byID[live.ID] {
		t.Fatalf("removed flags = %v", byID)
	}
	// A definitive live answer emits removed:false; only unprobed actors —
	// the owner's activity rows — leave the key off entirely.
	if !strings.Contains(rec.Body.String(), `"removed":false`) {
		t.Fatalf("definitive live answer lost removed:false: %s", rec.Body.String())
	}
	for _, a := range detail.Activity {
		if a.Actor.Kind == "owner" && a.Actor.Removed != nil {
			t.Fatalf("owner actor carried removed: %+v", a.Actor)
		}
	}

	// The single-comment read resolves the same flag.
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1/comments/"+gone.ID, "", nil)
	if rec.Code != 200 {
		t.Fatalf("comment get %d: %s", rec.Code, rec.Body.String())
	}
	var one struct {
		Author struct {
			Removed *bool `json:"removed"`
		} `json:"author"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &one); err != nil {
		t.Fatal(err)
	}
	if one.Author.Removed == nil || !*one.Author.Removed {
		t.Fatalf("single comment read lost removed: %s", rec.Body.String())
	}
	rec = doBoardRequest(t, fx.handler, "GET", base+"/1/comments/"+live.ID, "", nil)
	if rec.Code != 200 {
		t.Fatalf("live comment get %d: %s", rec.Code, rec.Body.String())
	}
	one.Author.Removed = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &one); err != nil {
		t.Fatal(err)
	}
	if one.Author.Removed == nil || *one.Author.Removed {
		t.Fatalf("live single comment read lost removed:false: %s", rec.Body.String())
	}
}

func TestBoardHTTPActorStatus(t *testing.T) {
	fx := setupBoardHTTP(t)
	base := "/api/projects/" + fx.projectID + "/tickets"
	// c_here and c_other are stored rooms; c_gone is not. The repeated id
	// collapses — the answer maps each determined id once.
	rec := doBoardRequest(t, fx.handler, "POST", base+"/actor-status", "application/json",
		bytes.NewReader([]byte(`{"ids":["c_here","c_gone","c_here","c_other"]}`)))
	if rec.Code != 200 {
		t.Fatalf("actor-status %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Removed map[string]bool `json:"removed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"c_here": false, "c_other": false, "c_gone": true}
	if len(out.Removed) != len(want) {
		t.Fatalf("removed = %v, want %v", out.Removed, want)
	}
	for id, removed := range want {
		if out.Removed[id] != removed {
			t.Fatalf("removed[%q] = %v, want %v (all: %v)", id, out.Removed[id], removed, out.Removed)
		}
	}

	// The cap counts distinct ids: 100 answers, 101 is a 400.
	ids := make([]string, 101)
	for i := range ids {
		ids[i] = "c_" + strconv.Itoa(i)
	}
	body, err := json.Marshal(map[string]any{"ids": ids[:100]})
	if err != nil {
		t.Fatal(err)
	}
	rec = doBoardRequest(t, fx.handler, "POST", base+"/actor-status", "application/json", bytes.NewReader(body))
	if rec.Code != 200 {
		t.Fatalf("100 ids %d: %s", rec.Code, rec.Body.String())
	}
	body, err = json.Marshal(map[string]any{"ids": ids})
	if err != nil {
		t.Fatal(err)
	}
	rec = doBoardRequest(t, fx.handler, "POST", base+"/actor-status", "application/json", bytes.NewReader(body))
	if rec.Code != 400 {
		t.Fatalf("101 ids %d: %s, want 400", rec.Code, rec.Body.String())
	}

	// An unknown project never reaches the probe.
	rec = doBoardRequest(t, fx.handler, "POST", "/api/projects/p_missing/tickets/actor-status", "application/json",
		bytes.NewReader([]byte(`{"ids":["c_here"]}`)))
	if rec.Code != 404 {
		t.Fatalf("unknown project %d: %s, want 404", rec.Code, rec.Body.String())
	}
}
