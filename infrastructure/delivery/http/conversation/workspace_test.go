package conversation

import (
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	appconversation "github.com/jahrulnr/nusashell/application/conversation"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// fileWorkspace serves the host file the path names, the way the real
// surface's OpenHost does — a seekable *os.File.
type fileWorkspace struct{ root string }

func (f fileWorkspace) Roots(context.Context, appconversation.Place) (drepo.Workspace, []string, error) {
	return nil, nil, nil
}

func (f fileWorkspace) ReferenceCandidates(context.Context, appconversation.Place, string, []string) ([]appconversation.ReferenceCandidate, bool, error) {
	return nil, false, nil
}

func (f fileWorkspace) OpenFile(_ context.Context, _ appconversation.Place, path string) (io.ReadCloser, fs.FileInfo, string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(f.root, path)
	}
	rc, err := os.Open(path)
	if err != nil {
		return nil, nil, "", err
	}
	info, err := rc.Stat()
	if err != nil {
		rc.Close()
		return nil, nil, "", err
	}
	return rc, info, path, nil
}

func fileRoute(t *testing.T, root string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerWorkspace(r.Group("/api"), fileWorkspace{root: root})
	return r
}

func getFile(t *testing.T, r http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

// A Markdown file opens inline as plain text under the shared rule, a
// Range request still answers 206, and download=1 saves it.
func TestFilesRouteServesTextInline(t *testing.T) {
	root := t.TempDir()
	body := "# Guide\n\nsome **markdown** text\n"
	if err := os.WriteFile(filepath.Join(root, "guide.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := fileRoute(t, root)

	rec := getFile(t, r, "/api/files?path="+urlQuery(filepath.Join(root, "guide.md")))
	if rec.Code != 200 {
		t.Fatalf("file %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "inline;") {
		t.Fatalf("disposition = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "sandbox") {
		t.Fatalf("CSP = %q", got)
	}
	if rec.Body.String() != body {
		t.Fatalf("body = %q", rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/api/files?path="+urlQuery(filepath.Join(root, "guide.md")), nil)
	req.Header.Set("Range", "bytes=0-6")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "# Guide" {
		t.Fatalf("range %d %q", rec.Code, rec.Body.String())
	}

	rec = getFile(t, r, "/api/files?path="+urlQuery(filepath.Join(root, "guide.md"))+"&download=1")
	if rec.Code != 200 {
		t.Fatalf("download %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment;") {
		t.Fatalf("download disposition = %q", got)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("download content type = %q — download keeps the chosen type", got)
	}
}

func urlQuery(path string) string {
	return url.QueryEscape(path)
}
