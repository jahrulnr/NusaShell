package conversation

import (
	"context"
	"encoding/json"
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

func (f fileWorkspace) ResolveLinkedPath(_ context.Context, _ appconversation.Place, path string) (appconversation.LinkedPath, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(f.root, path)
	}
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		return appconversation.LinkedPath{Kind: "folder", Path: path}, nil
	}
	return appconversation.LinkedPath{Kind: "file", Path: path}, nil
}

// LinkFrom mirrors the application's rule: an absolute path answers
// cleaned, a relative one joins under the document's folder — a relative
// from landing on the mock's root, like the primary folder.
func (f fileWorkspace) LinkFrom(_ context.Context, _ appconversation.Place, from, path string) (string, error) {
	if !filepath.IsAbs(from) {
		from = filepath.Join(f.root, from)
	}
	from = filepath.Clean(from)
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	return filepath.Clean(filepath.Join(filepath.Dir(from), path)), nil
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

// resolve=1 answers what the path is — file or folder — as JSON on both
// files routes instead of streaming bytes.
func TestFilesRouteResolve(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "sub")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "a.go")
	if err := os.WriteFile(file, []byte("package a"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := fileRoute(t, root)

	for _, target := range []string{
		"/api/files?path=" + urlQuery(dir) + "&resolve=1",
		"/api/conversations/c1/files?path=" + urlQuery(dir) + "&resolve=1",
	} {
		rec := getFile(t, r, target)
		if rec.Code != 200 {
			t.Fatalf("%s = %d: %s", target, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
			t.Fatalf("resolve content type = %q", got)
		}
		var lp appconversation.LinkedPath
		if err := json.Unmarshal(rec.Body.Bytes(), &lp); err != nil {
			t.Fatalf("resolve body: %v", err)
		}
		if lp.Kind != "folder" || lp.Path != dir {
			t.Fatalf("resolve = %+v, want folder %s", lp, dir)
		}
	}

	rec := getFile(t, r, "/api/files?path="+urlQuery(file)+"&resolve=1")
	var lp appconversation.LinkedPath
	if err := json.Unmarshal(rec.Body.Bytes(), &lp); err != nil || lp.Kind != "file" || lp.Path != file {
		t.Fatalf("file resolve = %+v, %v", lp, err)
	}
}

// from names the document a link is written in: a relative path resolves
// under that document's folder on both files routes, for bytes and for
// resolve=1 — while a from that is not a local path is a 400.
func TestFilesRouteFrom(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	guide := filepath.Join(docs, "guide.md")
	readme := filepath.Join(root, "README.md")
	if err := os.WriteFile(guide, []byte("guide"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(readme, []byte("# Readme\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := fileRoute(t, root)
	from := urlQuery(guide)

	for _, target := range []string{
		"/api/files?path=" + urlQuery("../README.md") + "&from=" + from,
		"/api/conversations/c1/files?path=" + urlQuery("../README.md") + "&from=" + from,
	} {
		rec := getFile(t, r, target)
		if rec.Code != 200 || rec.Body.String() != "# Readme\n" {
			t.Fatalf("%s = %d %q", target, rec.Code, rec.Body.String())
		}
	}
	for _, target := range []string{
		"/api/files?path=" + urlQuery("../README.md") + "&from=" + from + "&resolve=1",
		"/api/conversations/c1/files?path=" + urlQuery("../README.md") + "&from=" + from + "&resolve=1",
	} {
		rec := getFile(t, r, target)
		if rec.Code != 200 {
			t.Fatalf("%s = %d: %s", target, rec.Code, rec.Body.String())
		}
		var lp appconversation.LinkedPath
		if err := json.Unmarshal(rec.Body.Bytes(), &lp); err != nil {
			t.Fatalf("resolve body: %v", err)
		}
		if lp.Kind != "file" || lp.Path != readme {
			t.Fatalf("resolve = %+v, want file %s", lp, readme)
		}
	}

	rec := getFile(t, r, "/api/files?path="+urlQuery("../README.md")+"&from="+urlQuery("https://x/a.md"))
	if rec.Code != 400 {
		t.Fatalf("https from = %d, want 400", rec.Code)
	}
}

func urlQuery(path string) string {
	return url.QueryEscape(path)
}
