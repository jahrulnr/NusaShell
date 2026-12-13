package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeRestoreServer answers like a running server's restore API: auth
// not required (so dialServer never opens storage), records every
// request — including the upload's raw streamed body — and replies
// with the scripted responses.
type fakeRestoreServer struct {
	mu       sync.Mutex
	requests []recordedRestoreRequest
	upload   string // intake JSON for POST /api/restore/upload
	unlock   string // intake JSON for POST /api/restore/unlock
	state    string // JSON for GET /api/restore
	confirm  string // JSON for POST /api/restore/confirm
	failWith int    // non-zero → every restore call answers this status
}

type recordedRestoreRequest struct {
	method        string
	path          string
	query         string
	contentType   string
	contentLength int64
	body          []byte
}

func (f *fakeRestoreServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		w.Write([]byte(`{"required":false}`))
		return
	}
	if f.failWith != 0 {
		w.WriteHeader(f.failWith)
		w.Write([]byte(`{"title":"Error","detail":"server said no"}`))
		return
	}
	raw, _ := io.ReadAll(r.Body)
	rec := recordedRestoreRequest{
		method: r.Method, path: r.URL.Path, query: r.URL.RawQuery,
		contentType: r.Header.Get("Content-Type"), contentLength: r.ContentLength,
		body: raw,
	}
	f.mu.Lock()
	f.requests = append(f.requests, rec)
	f.mu.Unlock()

	var reply string
	switch {
	case r.Method == "POST" && r.URL.Path == "/api/restore/upload":
		reply = f.upload
	case r.Method == "POST" && r.URL.Path == "/api/restore/unlock":
		reply = f.unlock
	case r.Method == "GET" && r.URL.Path == "/api/restore":
		reply = f.state
	case r.Method == "POST" && r.URL.Path == "/api/restore/confirm":
		reply = f.confirm
	case r.Method == "DELETE" && r.URL.Path == "/api/restore":
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"title":"Not Found","detail":"no such route"}`))
		return
	}
	w.Write([]byte(reply))
}

func (f *fakeRestoreServer) last() recordedRestoreRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[len(f.requests)-1]
}

func (f *fakeRestoreServer) all() []recordedRestoreRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRestoreRequest(nil), f.requests...)
}

func runRestore(t *testing.T, srv *httptest.Server, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	code := Restore(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func restoreTestServer(t *testing.T, f *fakeRestoreServer) *httptest.Server {
	t.Helper()
	t.Setenv("CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return srv
}

func TestRestorePreviewUploadsAndPrintsState(t *testing.T) {
	archive := []byte("PK\x03\x04fake-archive-bytes")
	file := filepath.Join(t.TempDir(), "backup.nsbak")
	if err := os.WriteFile(file, archive, 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeRestoreServer{
		upload: `{"state":"ready","name":"backup.nsbak","size":24,"sealed":true}`,
		state:  `{"intake":{"state":"ready"},"preview":{"modes":["replace","extend"]},"lastResult":null,"confirm":{"state":"idle"}}`,
	}
	srv := restoreTestServer(t, f)

	code, out, errOut := runRestore(t, srv, "", "preview", "--file", file)
	if code != 0 {
		t.Fatalf("preview: %d %q", code, errOut)
	}
	if !strings.Contains(out, `"modes":["replace","extend"]`) {
		t.Fatalf("stdout = %q", out)
	}
	reqs := f.all()
	if len(reqs) != 2 || reqs[0].method != "POST" || reqs[0].path != "/api/restore/upload" {
		t.Fatalf("requests = %+v", reqs)
	}
	up := reqs[0]
	if up.query != "name=backup.nsbak" {
		t.Fatalf("upload query = %q", up.query)
	}
	if up.contentType != "application/octet-stream" || up.contentLength != int64(len(archive)) {
		t.Fatalf("upload headers = %q len %d", up.contentType, up.contentLength)
	}
	if !bytes.Equal(up.body, archive) {
		t.Fatalf("upload body = %q, want the file bytes verbatim", up.body)
	}
	if reqs[1].method != "GET" || reqs[1].path != "/api/restore" {
		t.Fatalf("second request = %+v", reqs[1])
	}
}

func TestRestorePreviewLockedFlows(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sealed.nsbak")
	if err := os.WriteFile(file, []byte("sealed"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeRestoreServer{
		upload: `{"state":"locked","sealed":true}`,
		unlock: `{"state":"ready","sealed":true}`,
		state:  `{"intake":{"state":"locked","sealed":true},"preview":null}`,
	}
	srv := restoreTestServer(t, f)

	// Without --password-stdin the locked state prints and nothing
	// confirms or unlocks.
	code, out, errOut := runRestore(t, srv, "", "preview", "--file", file)
	if code != 0 || !strings.Contains(out, `"locked"`) {
		t.Fatalf("locked preview: %d %q %q", code, out, errOut)
	}
	for _, r := range f.all() {
		if r.path == "/api/restore/unlock" || r.path == "/api/restore/confirm" {
			t.Fatalf("unexpected call without password: %+v", r)
		}
	}

	// With the flag the password travels one stdin line into the unlock
	// body — never argv, stdout, or stderr.
	f.requests = nil
	secret := "correct horse battery"
	code, out, errOut = runRestore(t, srv, secret+"\n", "preview", "--file", file, "--password-stdin")
	if code != 0 {
		t.Fatalf("unlock preview: %d %q", code, errOut)
	}
	var sawUnlock bool
	for _, r := range f.all() {
		if r.path == "/api/restore/unlock" {
			sawUnlock = true
			var body map[string]string
			if err := json.Unmarshal(r.body, &body); err != nil || body["password"] != secret {
				t.Fatalf("unlock body = %s", r.body)
			}
		}
	}
	if !sawUnlock {
		t.Fatal("unlock was not called")
	}
	if strings.Contains(out, secret) || strings.Contains(errOut, secret) {
		t.Fatal("password leaked into output")
	}
}

func TestRestorePreviewInvalidAndUsage(t *testing.T) {
	file := filepath.Join(t.TempDir(), "bad.zip")
	if err := os.WriteFile(file, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeRestoreServer{
		upload: `{"state":"invalid","reason":{"code":"manifest_invalid","detail":"manifest.json is not valid JSON"}}`,
	}
	srv := restoreTestServer(t, f)

	code, _, errOut := runRestore(t, srv, "", "preview", "--file", file)
	if code != 1 || !strings.Contains(errOut, "manifest.json is not valid JSON") {
		t.Fatalf("invalid: %d %q", code, errOut)
	}

	// Usage errors are 2 and never reach the server.
	for _, args := range [][]string{
		{"preview"},
		{"preview", "--file", file, "extra"},
		{"confirm", "--mode", "bogus", "--yes"},
		{"confirm", "--mode", "extend"}, // missing --yes
		{"bogus"},
	} {
		code, _, _ := runRestore(t, srv, "", args...)
		if code != 2 {
			t.Fatalf("%v: code %d, want 2", args, code)
		}
	}
	// A directory is not a regular file.
	code, _, _ = runRestore(t, srv, "", "preview", "--file", t.TempDir())
	if code != 1 {
		t.Fatalf("dir --file: %d, want 1", code)
	}
}

func TestRestoreConfirmPostsExactRequest(t *testing.T) {
	f := &fakeRestoreServer{
		confirm: `{"state":"running","phase":"stage","filesDone":0,"filesTotal":12,"bytesDone":0,"bytesTotal":4096,"restart":"","error":""}`,
	}
	srv := restoreTestServer(t, f)

	code, out, errOut := runRestore(t, srv, "",
		"confirm", "--mode", "extend", "--categories", "settings, memory ,",
		"--restore-owner-password", "--yes")
	if code != 0 {
		t.Fatalf("confirm: %d %q", code, errOut)
	}
	if !strings.Contains(out, `"filesTotal":12`) {
		t.Fatalf("stdout = %q", out)
	}
	req := f.last()
	if req.method != "POST" || req.path != "/api/restore/confirm" {
		t.Fatalf("request = %+v", req)
	}
	var body map[string]any
	if err := json.Unmarshal(req.body, &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"mode":                 "extend",
		"categories":           []any{"settings", "memory"},
		"restoreOwnerPassword": true,
	}
	got, _ := json.Marshal(body)
	wjson, _ := json.Marshal(want)
	if string(got) != string(wjson) {
		t.Fatalf("confirm body = %s want %s", got, wjson)
	}
}

func TestRestoreStatusAndDiscard(t *testing.T) {
	f := &fakeRestoreServer{
		state: `{"intake":{"state":"ready"},"preview":{"modes":["extend"]},"lastResult":null,"confirm":{"state":"idle"}}`,
	}
	srv := restoreTestServer(t, f)

	code, out, errOut := runRestore(t, srv, "", "status")
	if code != 0 || !strings.Contains(out, `"ready"`) {
		t.Fatalf("status: %d %q %q", code, out, errOut)
	}
	code, out, errOut = runRestore(t, srv, "", "discard")
	if code != 0 {
		t.Fatalf("discard: %d %q", code, errOut)
	}
	var sawDelete bool
	for _, r := range f.all() {
		if r.method == "DELETE" && r.path == "/api/restore" {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Fatal("discard never DELETEd /api/restore")
	}
	// discard prints the post-delete state.
	if !strings.Contains(out, `"intake"`) {
		t.Fatalf("discard stdout = %q", out)
	}
}

func TestRestoreServerError(t *testing.T) {
	f := &fakeRestoreServer{failWith: http.StatusConflict}
	srv := restoreTestServer(t, f)
	file := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runRestore(t, srv, "", "status")
	if code != 1 || !strings.Contains(errOut, "server said no") {
		t.Fatalf("status error: %d %q", code, errOut)
	}
	code, _, _ = runRestore(t, srv, "", "preview", "--file", file)
	if code != 1 {
		t.Fatalf("preview error: %d", code)
	}
}
