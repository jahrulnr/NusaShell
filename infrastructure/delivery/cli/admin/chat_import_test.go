package admin

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeImportServer answers like a running server's import API: auth not
// required (so dialServer never opens storage), records every request —
// including the streamed body and the If-Match tag — and replies with
// the scripted responses.
type fakeImportServer struct {
	mu       sync.Mutex
	requests []recordedImportRequest
	preview  string // JSON for POST /api/conversations/import/preview
	confirm  string // JSON for POST /api/conversations/import
	failWith int    // non-zero → every import call answers this status + problem
}

type recordedImportRequest struct {
	method        string
	path          string
	contentType   string
	contentLength int64
	ifMatch       string
	body          []byte
}

func (f *fakeImportServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		w.Write([]byte(`{"required":false}`))
		return
	}
	raw, _ := io.ReadAll(r.Body)
	rec := recordedImportRequest{
		method: r.Method, path: r.URL.Path,
		contentType: r.Header.Get("Content-Type"), contentLength: r.ContentLength,
		ifMatch: r.Header.Get("If-Match"), body: raw,
	}
	f.mu.Lock()
	f.requests = append(f.requests, rec)
	f.mu.Unlock()

	if f.failWith != 0 {
		w.WriteHeader(f.failWith)
		w.Write([]byte(`{"type":"urn:nusashell:problem:x","title":"Conflict","status":409,"code":"conversation_import_stale","detail":"the request body differs from the previewed document"}`))
		return
	}

	switch {
	case r.Method == "POST" && r.URL.Path == "/api/conversations/import/preview":
		w.Write([]byte(f.preview))
	case r.Method == "POST" && r.URL.Path == "/api/conversations/import":
		w.Write([]byte(f.confirm))
	default:
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"title":"Not Found","detail":"no such route"}`))
	}
}

func (f *fakeImportServer) all() []recordedImportRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedImportRequest(nil), f.requests...)
}

func importTestServer(t *testing.T, f *fakeImportServer) *httptest.Server {
	t.Helper()
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv
}

func runChatImport(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	code := ChatImport(args, &out, &errb)
	return code, out.String(), errb.String()
}

func importFixture(t *testing.T) (string, []byte) {
	t.Helper()
	doc := []byte(`{"exportedAt":"2026-01-02T03:04:05Z","conversation":{"id":"c1","runtime":"harness","environment":"local","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},"messages":[{"id":"m1","role":"user","content":"hi","createdAt":"2026-01-01T00:00:01Z"}]}`)
	file := filepath.Join(t.TempDir(), "export.json")
	if err := os.WriteFile(file, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	return file, doc
}

func TestChatImportPreviewSendsRawBytes(t *testing.T) {
	file, doc := importFixture(t)
	f := &fakeImportServer{preview: `{"id":"c1","state":"` + strings.Repeat("a", 64) + `.` + strings.Repeat("b", 64) + `","messageCount":1}`}
	srv := importTestServer(t, f)

	code, out, errOut := runChatImport(t, srv, "preview", "--file", file)
	if code != 0 {
		t.Fatalf("preview: %d %q", code, errOut)
	}
	if !strings.Contains(out, `"state"`) {
		t.Fatalf("stdout = %q", out)
	}
	reqs := f.all()
	if len(reqs) != 1 || reqs[0].method != "POST" || reqs[0].path != "/api/conversations/import/preview" {
		t.Fatalf("requests = %+v", reqs)
	}
	req := reqs[0]
	if req.contentType != "application/json" {
		t.Fatalf("content type = %q", req.contentType)
	}
	if req.contentLength != int64(len(doc)) {
		t.Fatalf("content length = %d, want %d", req.contentLength, len(doc))
	}
	if !bytes.Equal(req.body, doc) {
		t.Fatalf("body = %q, want the file bytes verbatim", req.body)
	}
	if req.ifMatch != "" {
		t.Fatalf("preview sent If-Match %q", req.ifMatch)
	}
}

func TestChatImportConfirmSendsState(t *testing.T) {
	file, doc := importFixture(t)
	state := strings.Repeat("a", 64) + "." + strings.Repeat("b", 64)
	f := &fakeImportServer{confirm: `{"id":"c1","overwritten":false,"noOp":true}`}
	srv := importTestServer(t, f)

	code, out, errOut := runChatImport(t, srv, "confirm", "--file", file, "--state", state, "--yes")
	if code != 0 {
		t.Fatalf("confirm: %d %q", code, errOut)
	}
	if !strings.Contains(out, `"noOp":true`) {
		t.Fatalf("stdout = %q", out)
	}
	reqs := f.all()
	if len(reqs) != 1 || reqs[0].path != "/api/conversations/import" {
		t.Fatalf("requests = %+v", reqs)
	}
	req := reqs[0]
	if req.ifMatch != `"`+state+`"` {
		t.Fatalf("If-Match = %q, want one strong quoted token", req.ifMatch)
	}
	if req.contentType != "application/json" || !bytes.Equal(req.body, doc) {
		t.Fatalf("request = %+v", req)
	}
}

func TestChatImportUsage(t *testing.T) {
	srv := importTestServer(t, &fakeImportServer{})
	file, _ := importFixture(t)
	state := strings.Repeat("a", 64) + "." + strings.Repeat("b", 64)

	cases := []struct {
		name string
		args []string
	}{
		{"no args", nil},
		{"unknown op", []string{"bogus"}},
		{"preview no file", []string{"preview"}},
		{"preview positional", []string{"preview", "--file", file, "extra"}},
		{"confirm no file", []string{"confirm", "--state", state, "--yes"}},
		{"confirm no state", []string{"confirm", "--file", file, "--yes"}},
		{"confirm no yes", []string{"confirm", "--file", file, "--state", state}},
		{"state not token", []string{"confirm", "--file", file, "--state", "not a token", "--yes"}},
		{"state non-hex", []string{"confirm", "--file", file, "--state", "zz." + strings.Repeat("b", 64), "--yes"}},
		{"state no dot", []string{"confirm", "--file", file, "--state", strings.Repeat("a", 64), "--yes"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, errOut := runChatImport(t, srv, tc.args...)
			if code != 2 {
				t.Fatalf("exit = %d, want 2 (%q)", code, errOut)
			}
		})
	}

	code, out, _ := runChatImport(t, srv, "--help")
	if code != 0 || !strings.Contains(out, "chat-import") {
		t.Fatalf("help exit = %d out = %q", code, out)
	}
}

func TestChatImportFileErrors(t *testing.T) {
	srv := importTestServer(t, &fakeImportServer{})

	code, _, errOut := runChatImport(t, srv, "preview", "--file", filepath.Join(t.TempDir(), "missing.json"))
	if code != 1 {
		t.Fatalf("missing file exit = %d", code)
	}
	if !strings.Contains(errOut, "nusashell:") {
		t.Fatalf("stderr = %q", errOut)
	}

	// A directory is not a regular file.
	code, _, _ = runChatImport(t, srv, "preview", "--file", t.TempDir())
	if code != 1 {
		t.Fatalf("directory exit = %d", code)
	}
}

func TestChatImportServerErrorNoRetry(t *testing.T) {
	file, _ := importFixture(t)
	state := strings.Repeat("a", 64) + "." + strings.Repeat("b", 64)
	f := &fakeImportServer{failWith: http.StatusConflict}
	srv := importTestServer(t, f)

	code, _, errOut := runChatImport(t, srv, "confirm", "--file", file, "--state", state, "--yes")
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(errOut, "previewed document") {
		t.Fatalf("stderr = %q, want the server's detail", errOut)
	}
	// One request, no silent retry or fallback path.
	if got := len(f.all()); got != 1 {
		t.Fatalf("requests = %d, want exactly 1", got)
	}

	// Preview surfaces the same coded refusal.
	code, _, errOut = runChatImport(t, srv, "preview", "--file", file)
	if code != 1 || !strings.Contains(errOut, "previewed document") {
		t.Fatalf("preview exit = %d stderr = %q", code, errOut)
	}
}
