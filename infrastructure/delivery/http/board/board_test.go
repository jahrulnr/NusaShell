package board

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appboard "github.com/jahrulnr/nusashell/application/board"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	repoboard "github.com/jahrulnr/nusashell/infrastructure/repository/board"
	repoproject "github.com/jahrulnr/nusashell/infrastructure/repository/project"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	"github.com/jahrulnr/nusashell/migration"
)

type httpBoardRooms struct{}

func (httpBoardRooms) Info(context.Context, string) (drepo.ConversationInfo, error) {
	return drepo.ConversationInfo{}, nil
}
func (httpBoardRooms) List(context.Context) ([]drepo.ConversationInfo, error) { return nil, nil }

type boardHTTPFixture struct {
	handler   *gin.Engine
	projectID string
}

func setupBoardHTTP(t *testing.T) boardHTTPFixture {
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
	app := appboard.New(repoboard.New(db), httpBoardRooms{}, files, nil, appboard.Options{})
	t.Cleanup(app.Close)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), Deps{Board: app, Projects: projects})
	return boardHTTPFixture{handler: r, projectID: project.ID()}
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
	if len(comment.Files) != 2 || comment.Files[0].Path != "" {
		t.Fatalf("HTTP comment files leak path or count wrong: %+v", comment.Files)
	}
	fileURL := base + "/1/files/" + comment.Files[0].ID
	rec = doBoardRequest(t, fx.handler, "GET", fileURL, "", nil)
	if rec.Code != 200 {
		t.Fatalf("file %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment;") || !strings.Contains(got, "proof.svg") {
		t.Fatalf("svg disposition = %q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "" {
		t.Fatalf("svg served with inline CSP %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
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
