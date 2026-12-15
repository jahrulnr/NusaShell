package conversation

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	appjob "github.com/jahrulnr/nusashell/application/job"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	repoconversation "github.com/jahrulnr/nusashell/infrastructure/repository/conversation"
	repoprovider "github.com/jahrulnr/nusashell/infrastructure/repository/provider"
	repoupload "github.com/jahrulnr/nusashell/infrastructure/repository/upload"
	repoworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/workspace"
)

// uploadRoute mounts POST /api/uploads over a real conversation app: the
// workspace is the host's own files, and uploads are kept in a temp store.
func uploadRoute(t *testing.T) (*gin.Engine, *repoupload.Store) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	envs := map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
		WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: t.TempDir(),
	}}
	uploads, err := repoupload.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := appconversation.New(repoconversation.NewConversationRepository(t.TempDir()),
		repoprovider.NewProviderRepository(t.TempDir(), nil), envs, config.NewConfig(), nil, "", nil, nil,
		appconversation.WithUploads(uploads, nil), appconversation.WithCredentials(testCredentials{}))
	r := gin.New()
	r.POST("/api/uploads", upload(app))
	return r, uploads
}

func postUpload(t *testing.T, r http.Handler, target string, contentType string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func postPath(t *testing.T, r http.Handler, target string, path string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		t.Fatal(err)
	}
	return postUpload(t, r, target, "application/json", raw)
}

func TestUploadFromFileStoresTheWorkspaceFile(t *testing.T) {
	r, uploads := uploadRoute(t)
	dir := t.TempDir()
	want := append([]byte("\x89PNG\r\n\x1a\n"), []byte("pixels")...)
	if err := os.WriteFile(filepath.Join(dir, "photo.png"), want, 0o644); err != nil {
		t.Fatal(err)
	}
	rec := postPath(t, r, "/api/uploads?workspace="+url.QueryEscape(dir), "photo.png")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Upload appconversation.Upload `json:"upload"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Upload.ID == "" || got.Upload.Name != "photo.png" || got.Upload.MediaType != "image/png" || got.Upload.Size != len(want) {
		t.Fatalf("receipt = %+v", got.Upload)
	}
	stored, err := uploads.Get(context.Background(), got.Upload.ID)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(stored.URI())
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(u.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(onDisk, want) {
		t.Fatal("the stored file is not the workspace file's bytes")
	}
}

func TestUploadFromFileNamesAMissingFile(t *testing.T) {
	r, _ := uploadRoute(t)
	rec := postPath(t, r, "/api/uploads?workspace="+url.QueryEscape(t.TempDir()), "absent.png")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
}

func TestUploadFromFileRefusesAFileOverTheLimit(t *testing.T) {
	r, _ := uploadRoute(t)
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "huge.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(appconversation.MaxUpload + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()
	rec := postPath(t, r, "/api/uploads?workspace="+url.QueryEscape(dir), "huge.bin")
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
}

func TestUploadFromFileRefusesAnEmptyFile(t *testing.T) {
	r, _ := uploadRoute(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "blank.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	rec := postPath(t, r, "/api/uploads?workspace="+url.QueryEscape(dir), "blank.txt")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
}

func TestUploadFromFileNeedsAPath(t *testing.T) {
	r, _ := uploadRoute(t)
	rec := postUpload(t, r, "/api/uploads", "application/json", []byte(`{}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
}

func TestMultipartUploadStillStoresTheFile(t *testing.T) {
	r, uploads := uploadRoute(t)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "note.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	rec := postUpload(t, r, "/api/uploads", mw.FormDataContentType(), body.Bytes())
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var got struct {
		Upload appconversation.Upload `json:"upload"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if _, err := uploads.Get(context.Background(), got.Upload.ID); err != nil || got.Upload.Name != "note.txt" || got.Upload.Size != 5 {
		t.Fatalf("receipt = %+v, get err = %v", got.Upload, err)
	}
}
