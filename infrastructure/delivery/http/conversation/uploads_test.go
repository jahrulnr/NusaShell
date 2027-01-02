package conversation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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

// uploadRoute mounts /api/uploads over a real conversation app: the
// workspace is the host's own files, and uploads are kept in a temp store.
func uploadRoute(t *testing.T) (*gin.Engine, *repoupload.Store, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	envs := map[enum.Environment]appjob.EnvironmentDriver{enum.EnvironmentLocal: appjob.EnvironmentBundle{
		WorkspaceStore: repoworkspace.NewLocal(), DefaultRoot: t.TempDir(),
	}}
	root := t.TempDir()
	uploads, err := repoupload.New(root)
	if err != nil {
		t.Fatal(err)
	}
	app := appconversation.New(repoconversation.NewConversationRepository(t.TempDir()),
		repoprovider.NewProviderRepository(t.TempDir(), nil), envs, config.NewConfig(), nil, "", nil, nil,
		appconversation.WithUploads(uploads, nil), appconversation.WithCredentials(testCredentials{}))
	r := gin.New()
	r.POST("/api/uploads", upload(app))
	r.GET("/api/uploads/:id", uploadPreview(app))
	return r, uploads, root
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
	r, uploads, _ := uploadRoute(t)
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
	r, _, _ := uploadRoute(t)
	rec := postPath(t, r, "/api/uploads?workspace="+url.QueryEscape(t.TempDir()), "absent.png")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
}

func TestUploadFromFileRefusesAFileOverTheLimit(t *testing.T) {
	r, _, _ := uploadRoute(t)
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
	r, _, _ := uploadRoute(t)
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
	r, _, _ := uploadRoute(t)
	rec := postUpload(t, r, "/api/uploads", "application/json", []byte(`{}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
}

func TestMultipartUploadStillStoresTheFile(t *testing.T) {
	r, uploads, _ := uploadRoute(t)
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

func getUpload(t *testing.T, r http.Handler, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// GET /api/uploads/:id serves the stored bytes with the shared file
// headers: the recorded name in Content-Disposition, no-cache, and range
// support — and the request never names a path.
func TestUploadPreviewServesTheStoredFile(t *testing.T) {
	r, uploads, _ := uploadRoute(t)
	want := append([]byte("\x89PNG\r\n\x1a\n"), []byte("pixels")...)
	id, _, err := uploads.Save(t.Context(), "A%20B.png", "image/png", want)
	if err != nil {
		t.Fatal(err)
	}

	rec := getUpload(t, r, "/api/uploads/"+id, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if !bytes.Equal(rec.Body.Bytes(), want) {
		t.Fatalf("body = %d bytes, want %d", rec.Body.Len(), len(want))
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "filename=A%20B.png") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	if ar := rec.Header().Get("Accept-Ranges"); ar != "bytes" {
		t.Fatalf("Accept-Ranges = %q", ar)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing nosniff")
	}

	// A range request answers the slice, not the whole file.
	rec = getUpload(t, r, "/api/uploads/"+id, map[string]string{"Range": "bytes=4-8"})
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d", rec.Code)
	}
	if got := rec.Body.String(); got != string(want[4:9]) {
		t.Fatalf("range body = %q", got)
	}
	if cr := rec.Header().Get("Content-Range"); !strings.HasPrefix(cr, "bytes 4-8/") {
		t.Fatalf("Content-Range = %q", cr)
	}
}

// The preview's ETag is the verified bytes' sha256 in quotes: stable
// across requests, and it drives If-Range — a matching tag keeps the
// range answer, a different one falls back to the whole file. No
// Last-Modified rides along, so date-based conditionals never apply.
func TestUploadPreviewETagDrivesIfRange(t *testing.T) {
	r, uploads, _ := uploadRoute(t)
	want := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	id, _, err := uploads.Save(t.Context(), "etag.txt", "text/plain", want)
	if err != nil {
		t.Fatal(err)
	}

	rec := getUpload(t, r, "/api/uploads/"+id, nil)
	etag := rec.Header().Get("Etag")
	if len(etag) != 66 || etag[0] != '"' || etag[65] != '"' {
		t.Fatalf("Etag = %q, want a quoted 64-hex digest", etag)
	}
	sum := sha256.Sum256(want)
	if etag != `"`+hex.EncodeToString(sum[:])+`"` {
		t.Fatalf("Etag = %q, want sha256 of the bytes", etag)
	}
	if lm := rec.Header().Get("Last-Modified"); lm != "" {
		t.Fatalf("Last-Modified = %q, want none", lm)
	}

	// The same ETag on a range request answers the slice.
	rec = getUpload(t, r, "/api/uploads/"+id, map[string]string{
		"Range": "bytes=4-8", "If-Range": etag,
	})
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("If-Range match status = %d, want 206", rec.Code)
	}
	if got := rec.Body.String(); got != string(want[4:9]) {
		t.Fatalf("If-Range match body = %q", got)
	}

	// The tag is stable: a later GET reports the same ETag.
	rec = getUpload(t, r, "/api/uploads/"+id, nil)
	if got := rec.Header().Get("Etag"); got != etag {
		t.Fatalf("second Etag = %q, want %q", got, etag)
	}

	// A different If-Range tag means the cached copy is stale: the
	// range is ignored and the whole file comes back.
	rec = getUpload(t, r, "/api/uploads/"+id, map[string]string{
		"Range": "bytes=4-8", "If-Range": `"0000000000000000000000000000000000000000000000000000000000000000"`,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("If-Range mismatch status = %d, want 200", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), want) {
		t.Fatal("If-Range mismatch did not serve the whole file")
	}
}

// HTML uploads preview as text under the shared header policy: the bytes
// are exact, the type is forced to plain text, and the sandbox CSP keeps
// the content from running as a page of this origin.
func TestUploadPreviewServesHTMLAsText(t *testing.T) {
	r, uploads, _ := uploadRoute(t)
	html := []byte(`<html><script>alert(1)</script></html>`)
	id, _, err := uploads.Save(t.Context(), "page.html", "text/html", html)
	if err != nil {
		t.Fatal(err)
	}
	rec := getUpload(t, r, "/api/uploads/"+id, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if !bytes.Equal(rec.Body.Bytes(), html) {
		t.Fatal("body is not the stored bytes")
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("Content-Type = %q, want text/plain", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Fatalf("Content-Security-Policy = %q", csp)
	}
}

// Unknown, malformed, and tampered ids are all the same 404 — and a
// payload that went missing answers 404 too.
func TestUploadPreviewRejectsWhatIsNotAServedUpload(t *testing.T) {
	r, uploads, root := uploadRoute(t)
	id, _, err := uploads.Save(t.Context(), "a.txt", "text/plain", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		"/api/uploads/u_missing",
		"/api/uploads/nope",
		"/api/uploads/..%2F..%2Fetc%2Fpasswd",
	} {
		if rec := getUpload(t, r, target, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", target, rec.Code)
		}
	}
	// The payload file is gone but meta.json remains: still 404.
	if err := os.Remove(filepath.Join(root, id, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if rec := getUpload(t, r, "/api/uploads/"+id, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing payload = %d, want 404", rec.Code)
	}
}
