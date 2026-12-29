package document

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	appbrowser "github.com/jahrulnr/nusashell/application/browser"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/http/internal/transport"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// testLabel is a valid capability host label.
const testLabel = "d-0123456789abcdef0123456789abcdef.localhost"

// fakeService is the listener's use-case seam.
type fakeService struct {
	doc     appbrowser.Document
	docErr  error
	file    appbrowser.DocumentOps
	fileErr error
	mu      sync.Mutex
	dirty   []bool
}

func (s *fakeService) Document(ctx context.Context, label string) (appbrowser.Document, error) {
	return s.doc, s.docErr
}

func (s *fakeService) SetDocumentDirty(label string, dirty bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dirty = append(s.dirty, dirty)
}

func (s *fakeService) DocumentFile(ctx context.Context, label string) (appbrowser.DocumentOps, error) {
	return s.file, s.fileErr
}

func (s *fakeService) dirtyCalls() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]bool(nil), s.dirty...)
}

// fakeInfo is the fs.FileInfo the fake ops answer.
type fakeInfo struct {
	name    string
	size    int64
	modTime time.Time
}

func (i fakeInfo) Name() string       { return i.name }
func (i fakeInfo) Size() int64        { return i.size }
func (i fakeInfo) Mode() fs.FileMode  { return 0o644 }
func (i fakeInfo) ModTime() time.Time { return i.modTime }
func (i fakeInfo) IsDir() bool        { return false }
func (i fakeInfo) Sys() any           { return nil }

// seekCloser is a strings.Reader that also closes — the seekable file
// the Range path needs.
type seekCloser struct {
	*strings.Reader
}

func (seekCloser) Close() error { return nil }

// fakeFile is a DocumentOps over an in-memory file; statErr, openErr,
// write, readText, assets, and seek steer the cases under test.
type fakeFile struct {
	mu       sync.Mutex
	name     string
	data     []byte
	mtime    time.Time
	statErr  error
	openErr  error
	seek     bool
	write    func(text, revision string, asCopy bool) (appbrowser.DocumentWrite, error)
	readText appbrowser.DocumentText
	assets   map[string][]byte
	// assetMtimes gives a folder asset its own mtime; absent, it shares
	// the file's — the events version test sets it to isolate a
	// CSS-only change.
	assetMtimes map[string]time.Time
}

func (f *fakeFile) Name() string { return f.name }

func (f *fakeFile) Stat(ctx context.Context) (int64, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statErr != nil {
		return 0, time.Time{}, f.statErr
	}
	return int64(len(f.data)), f.mtime, nil
}

func (f *fakeFile) Open(ctx context.Context) (io.ReadCloser, fs.FileInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		return nil, nil, f.openErr
	}
	info := fakeInfo{name: f.name, size: int64(len(f.data)), modTime: f.mtime}
	if f.seek {
		return seekCloser{strings.NewReader(string(f.data))}, info, nil
	}
	return io.NopCloser(strings.NewReader(string(f.data))), info, nil
}

func (f *fakeFile) ReadText(ctx context.Context) (appbrowser.DocumentText, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		return appbrowser.DocumentText{}, f.openErr
	}
	return f.readText, nil
}

func (f *fakeFile) WriteText(ctx context.Context, text, revision string, asCopy bool) (appbrowser.DocumentWrite, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.write != nil {
		return f.write(text, revision, asCopy)
	}
	return appbrowser.DocumentWrite{Revision: dservice.Revision([]byte(text))}, nil
}

func (f *fakeFile) OpenAsset(ctx context.Context, rel string) (*appbrowser.DocumentAssetStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.assets[rel]
	if !ok {
		return nil, apperror.New(404, "the file is missing, unreadable, or not a regular file", nil)
	}
	return &appbrowser.DocumentAssetStream{
		ReadCloser: io.NopCloser(strings.NewReader(string(data))),
		Info:       fakeInfo{name: rel[strings.LastIndex(rel, "/")+1:], size: int64(len(data)), modTime: f.mtime},
	}, nil
}

func (f *fakeFile) StatAssets(ctx context.Context, rels []string) ([]appbrowser.AssetStat, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]appbrowser.AssetStat, 0, len(rels))
	for _, rel := range rels {
		data, ok := f.assets[rel]
		if !ok {
			continue
		}
		mt := f.mtime
		if m, ok := f.assetMtimes[rel]; ok {
			mt = m
		}
		out = append(out, appbrowser.AssetStat{Rel: rel, Size: int64(len(data)), Mtime: mt})
	}
	return out, nil
}

// mutate rewrites the file under the fake's lock — the events test's
// "the file changed" moment.
func (f *fakeFile) mutate(data string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data = []byte(data)
	f.mtime = time.Now()
}

func (f *fakeFile) failStat(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statErr = err
}

// assetsFS is the embedded bundle the shell and app assets come from.
type assetsFS struct{ files map[string]string }

func (a assetsFS) Open(name string) (fs.File, error) {
	body, ok := a.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return &assetFile{name: name, body: body}, nil
}

type assetFile struct {
	name string
	body string
	off  int64
}

func (f *assetFile) Stat() (fs.FileInfo, error) {
	return fakeInfo{name: f.name, size: int64(len(f.body)), modTime: time.Now()}, nil
}
func (f *assetFile) Read(p []byte) (int, error) {
	if f.off >= int64(len(f.body)) {
		return 0, io.EOF
	}
	n := copy(p, f.body[f.off:])
	f.off += int64(n)
	return n, nil
}
func (f *assetFile) Close() error { return nil }

var testAssets = assetsFS{files: map[string]string{
	"document.html":                   `<!doctype html><title>doc viewer</title><div id="app"></div>`,
	"document.js":                     `console.log("viewer")`,
	"lib/x.css":                       `body { color: red }`,
	"vendor/preact/x.mjs":             `export const html = 1;`,
	"vendor/pdfjs/pdf.mjs":            `export default 1;`,
	"vendor/pdfjs/pdf.worker.min.mjs": `//worker`,
}}

func newServer(t *testing.T, svc Service) *httptest.Server {
	t.Helper()
	return httptest.NewServer(New(svc, testAssets))
}

// do issues a request against the test server with the capability host
// as its Host header — the way a browser on d-<hex>.localhost would.
func do(t *testing.T, srv *httptest.Server, method, target string, body any, headers map[string]string) *http.Response {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, srv.URL+target, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = testLabel
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func jsonHeaders() map[string]string {
	return map[string]string{
		"Content-Type": "application/json",
		"Origin":       "http://" + testLabel,
	}
}

func readBody(t *testing.T, res *http.Response) string {
	t.Helper()
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func liveDoc(kind dservice.ViewerKind) appbrowser.Document {
	return appbrowser.Document{
		ConversationID: "c1", Path: "/tmp/folder/report.csv",
		Machine: "", Kind: kind,
	}
}

func TestDeadCapabilityAnswersEndedText(t *testing.T) {
	svc := &fakeService{docErr: apperror.NewCoded(404, "document_ended", endedText, appbrowser.ErrDocumentEnded)}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/_ns/meta", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content type = %q", ct)
	}
	if body != endedText {
		t.Fatalf("body = %q", body)
	}
	if res.Header.Get("Referrer-Policy") != "no-referrer" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("the shared headers are missing")
	}
}

func TestUnknownHostAnswersEndedText(t *testing.T) {
	svc := &fakeService{doc: liveDoc(dservice.ViewerTable)}
	srv := newServer(t, svc)
	defer srv.Close()

	req, _ := http.NewRequest("GET", srv.URL+"/_ns/meta", nil)
	req.Host = "example.com"
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body := readBody(t, res)
	if res.StatusCode != 404 || body != endedText {
		t.Fatalf("status=%d body=%q", res.StatusCode, body)
	}
}

func TestMetaAnswersFileFacts(t *testing.T) {
	mtime := time.Unix(1700000000, 123)
	svc := &fakeService{
		doc:  liveDoc(dservice.ViewerTable),
		file: &fakeFile{name: "report.csv", data: []byte("a,b\n"), mtime: mtime},
	}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/_ns/meta", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("status = %d body %q", res.StatusCode, body)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(body), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["name"] != "report.csv" || meta["path"] != "/tmp/folder/report.csv" ||
		meta["kind"] != "table" || meta["editable"] != true {
		t.Fatalf("meta = %v", meta)
	}
	if meta["size"] != float64(4) {
		t.Fatalf("size = %v", meta["size"])
	}
	want := "4-" + strconv.FormatInt(mtime.UnixNano(), 10)
	if meta["version"] != want {
		t.Fatalf("version = %v want %v", meta["version"], want)
	}
}

func TestFileStreamsBytes(t *testing.T) {
	data := []byte("hello document bytes")
	svc := &fakeService{
		doc:  liveDoc(dservice.ViewerText),
		file: &fakeFile{name: "notes.txt", data: data, mtime: time.Now()},
	}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/_ns/file", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || body != string(data) {
		t.Fatalf("status=%d body=%q", res.StatusCode, body)
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("nosniff missing")
	}
}

func TestFileRangeOnSeekable(t *testing.T) {
	data := []byte("hello document bytes")
	svc := &fakeService{
		doc:  liveDoc(dservice.ViewerText),
		file: &fakeFile{name: "notes.txt", data: data, mtime: time.Now(), seek: true},
	}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/_ns/file", nil, map[string]string{"Range": "bytes=0-4"})
	body := readBody(t, res)
	if res.StatusCode != http.StatusPartialContent || body != "hello" {
		t.Fatalf("range status=%d body=%q", res.StatusCode, body)
	}
}

func TestTextReadWriteRoundTrip(t *testing.T) {
	ff := &fakeFile{name: "notes.txt", mtime: time.Now(),
		readText: appbrowser.DocumentText{Text: "hello", Revision: "rev1"}}
	var gotText, gotRev string
	var gotCopy bool
	ff.write = func(text, revision string, asCopy bool) (appbrowser.DocumentWrite, error) {
		gotText, gotRev, gotCopy = text, revision, asCopy
		return appbrowser.DocumentWrite{Revision: "rev2"}, nil
	}
	svc := &fakeService{doc: liveDoc(dservice.ViewerText), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/_ns/text", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var got appbrowser.DocumentText
	if err := json.Unmarshal([]byte(body), &got); err != nil || got.Text != "hello" || got.Revision != "rev1" {
		t.Fatalf("body = %q err %v", body, err)
	}

	res = do(t, srv, "PUT", "/_ns/text", map[string]any{"text": "world", "revision": "rev1"}, jsonHeaders())
	body = readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("put status = %d body %q", res.StatusCode, body)
	}
	if gotText != "world" || gotRev != "rev1" || gotCopy {
		t.Fatalf("write args = %q %q %v", gotText, gotRev, gotCopy)
	}
	var out appbrowser.DocumentWrite
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Revision != "rev2" || out.Path != "" {
		t.Fatalf("put body = %q", body)
	}

	res = do(t, srv, "PUT", "/_ns/text", map[string]any{"text": "copy", "copy": true}, jsonHeaders())
	readBody(t, res)
	if !gotCopy {
		t.Fatal("copy flag did not reach the use case")
	}
}

func TestWriteGuards(t *testing.T) {
	ff := &fakeFile{name: "a.png", mtime: time.Now()}
	svc := &fakeService{doc: liveDoc(dservice.ViewerImage), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	// No Origin → 403.
	res := do(t, srv, "PUT", "/_ns/text", map[string]any{"text": "x"},
		map[string]string{"Content-Type": "application/json"})
	readBody(t, res)
	if res.StatusCode != 403 {
		t.Fatalf("missing origin: %d", res.StatusCode)
	}

	// Wrong Origin → 403.
	res = do(t, srv, "PUT", "/_ns/text", map[string]any{"text": "x"},
		map[string]string{"Content-Type": "application/json", "Origin": "http://evil.example"})
	readBody(t, res)
	if res.StatusCode != 403 {
		t.Fatalf("wrong origin: %d", res.StatusCode)
	}

	// Form content type → 403.
	res = do(t, srv, "PUT", "/_ns/text", map[string]any{"text": "x"},
		map[string]string{"Content-Type": "text/plain", "Origin": "http://" + testLabel})
	readBody(t, res)
	if res.StatusCode != 403 {
		t.Fatalf("wrong content type: %d", res.StatusCode)
	}

	// A named app error keeps its own status and code — not_editable is
	// a local 403, not the upstream-credential collapse.
	ff.write = func(text, revision string, asCopy bool) (appbrowser.DocumentWrite, error) {
		return appbrowser.DocumentWrite{}, apperror.NewCoded(403, "not_editable", "this file cannot be edited here", nil)
	}
	res = do(t, srv, "PUT", "/_ns/text", map[string]any{"text": "x", "revision": "r"}, jsonHeaders())
	body := readBody(t, res)
	if res.StatusCode != 403 {
		t.Fatalf("not_editable: %d body %q", res.StatusCode, body)
	}
	if !strings.Contains(body, "not_editable") {
		t.Fatalf("body = %q", body)
	}
}

func TestDirtyMarksAndAnswers204(t *testing.T) {
	svc := &fakeService{doc: liveDoc(dservice.ViewerText), file: &fakeFile{name: "a.txt"}}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "POST", "/_ns/dirty", map[string]any{"dirty": true}, jsonHeaders())
	readBody(t, res)
	if res.StatusCode != 204 {
		t.Fatalf("status = %d", res.StatusCode)
	}
	calls := svc.dirtyCalls()
	if len(calls) != 1 || !calls[0] {
		t.Fatalf("dirty calls = %v", calls)
	}
}

// sseBuf accumulates one event stream for predicate waits.
type sseBuf struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (s *sseBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *sseBuf) add(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.WriteString(line + "\n")
}

// wait polls the buffer until cond holds or the deadline ends.
func (s *sseBuf) wait(cond func(string) bool, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if got := s.String(); cond(got) {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	return s.String()
}

func TestEventsStreamChangeAndGone(t *testing.T) {
	ff := &fakeFile{name: "a.txt", data: []byte("one"), mtime: time.Now()}
	svc := &fakeService{doc: liveDoc(dservice.ViewerText), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	req, _ := http.NewRequest("GET", srv.URL+"/_ns/events", nil)
	req.Host = testLabel
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status=%d ct=%q", res.StatusCode, res.Header.Get("Content-Type"))
	}

	var stream sseBuf
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			stream.add(sc.Text())
		}
	}()

	// The connect event carries the current version.
	got := stream.wait(func(b string) bool { return strings.Contains(b, `"version"`) }, 2*time.Second)
	if !strings.Contains(got, "event: change") {
		t.Fatalf("no connect change in %q", got)
	}

	// A rewrite shows up once the new version holds for two sightings —
	// the second change event.
	ff.mutate("one-two")
	got = stream.wait(func(b string) bool { return strings.Count(b, "event: change") >= 2 }, 4*time.Second)
	if strings.Count(got, "event: change") < 2 {
		t.Fatalf("no second change event in %q", got)
	}

	// The file disappearing sends gone — and the stream stays open.
	ff.failStat(&fs.PathError{Op: "open", Path: "a.txt", Err: fs.ErrNotExist})
	got = stream.wait(func(b string) bool { return strings.Contains(b, "event: gone") }, 4*time.Second)
	if !strings.Contains(got, "event: gone") {
		t.Fatalf("no gone event in %q", got)
	}
}

func TestLiveJSAndAppAssets(t *testing.T) {
	svc := &fakeService{doc: liveDoc(dservice.ViewerText), file: &fakeFile{name: "a.txt"}}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/_ns/live.js", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, "EventSource") {
		t.Fatalf("live.js status=%d", res.StatusCode)
	}

	res = do(t, srv, "GET", "/_ns/app/document.js", nil, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || body != `console.log("viewer")` {
		t.Fatalf("app asset status=%d body=%q", res.StatusCode, body)
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("app asset ct = %q", ct)
	}

	res = do(t, srv, "GET", "/_ns/app/lib/x.css", nil, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || body != `body { color: red }` {
		t.Fatalf("nested asset status=%d body=%q", res.StatusCode, body)
	}

	res = do(t, srv, "GET", "/_ns/app/../secret", nil, nil)
	readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("traversal status = %d", res.StatusCode)
	}

	// The shell's modules import /vendor/... absolutely; the same files
	// answer at that path on this origin.
	res = do(t, srv, "GET", "/vendor/preact/x.mjs", nil, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || body != `export const html = 1;` {
		t.Fatalf("vendor asset status=%d body=%q", res.StatusCode, body)
	}
	res = do(t, srv, "GET", "/vendor/../secret", nil, nil)
	readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("vendor traversal status = %d", res.StatusCode)
	}
}

func TestNonHTMLKindServesShell(t *testing.T) {
	svc := &fakeService{doc: liveDoc(dservice.ViewerPDF), file: &fakeFile{name: "a.pdf"}}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, "doc viewer") {
		t.Fatalf("shell status=%d body=%q", res.StatusCode, body)
	}
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("csp = %q", csp)
	}

	res = do(t, srv, "GET", "/anything", nil, nil)
	readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("other path status = %d", res.StatusCode)
	}
}

func TestHTMLKindServesFolder(t *testing.T) {
	ff := &fakeFile{
		name: "site.html", mtime: time.Now(),
		data:   []byte(`<html><body>hi</body></html>`),
		assets: map[string][]byte{"css/site.css": []byte("body{}"), "page2.html": []byte("<p>two</p>")},
	}
	svc := &fakeService{doc: liveDoc(dservice.ViewerHTML), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	// "/" redirects to the escaped file name — checked without following.
	cli := *srv.Client()
	cli.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, _ := http.NewRequest("GET", srv.URL+"/", nil)
	req.Host = testLabel
	res, err := cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("root status = %d", res.StatusCode)
	}
	if loc := res.Header.Get("Location"); loc != "/site.html" {
		t.Fatalf("location = %q", loc)
	}

	// The file itself streams with the live script appended.
	res = do(t, srv, "GET", "/site.html", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, "<body>hi</body>") ||
		!strings.Contains(body, `/_ns/live.js`) {
		t.Fatalf("html status=%d body=%q", res.StatusCode, body)
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("html ct = %q", ct)
	}

	// A sibling asset serves with its own type.
	res = do(t, srv, "GET", "/css/site.css", nil, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || body != "body{}" {
		t.Fatalf("asset status=%d body=%q", res.StatusCode, body)
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "text/css") {
		t.Fatalf("asset ct = %q", ct)
	}

	// "." segments never reach the session — the mux cleans the path and
	// the asset rule refuses what remains.
	res = do(t, srv, "GET", "/./secret", nil, nil)
	readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("dotseg status = %d", res.StatusCode)
	}

	// A dot-prefixed name is refused by the asset rule.
	res = do(t, srv, "GET", "/.env", nil, nil)
	readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("dotfile status = %d", res.StatusCode)
	}

	// The listener's own prefix is not an asset.
	res = do(t, srv, "GET", "/_ns/evil", nil, nil)
	readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("_ns asset status = %d", res.StatusCode)
	}

	// An .html sibling also gets the live script.
	res = do(t, srv, "GET", "/page2.html", nil, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || !strings.Contains(body, "/_ns/live.js") {
		t.Fatalf("html asset status=%d body=%q", res.StatusCode, body)
	}
}

func TestFileErrorRendersProblem(t *testing.T) {
	ff := &fakeFile{name: "gone.txt", openErr: apperror.New(404, "the file is missing, unreadable, or not a regular file", errors.New("enoent"))}
	svc := &fakeService{doc: liveDoc(dservice.ViewerText), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/_ns/file", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 404 {
		t.Fatalf("status = %d", res.StatusCode)
	}
	// A file's own 404 is a problem, not the ended text.
	if strings.Contains(body, endedText) {
		t.Fatalf("file 404 rendered as ended: %q", body)
	}
	if !strings.Contains(res.Header.Get("Content-Type"), "problem+json") {
		t.Fatalf("ct = %q", res.Header.Get("Content-Type"))
	}
}

// mutateAsset rewrites one folder asset under the fake's lock — the
// events test's "only the CSS changed" moment.
func (f *fakeFile) mutateAsset(rel, data string, mt time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.assets[rel] = []byte(data)
	if f.assetMtimes == nil {
		f.assetMtimes = map[string]time.Time{}
	}
	f.assetMtimes[rel] = mt
}

// An HTML document's own vendor/ folder wins over the embedded bundle —
// the page's vendored files are never shadowed; a path the folder does
// not have still falls back to the bundle.
func TestVendorDocumentFolderWinsForHTML(t *testing.T) {
	ff := &fakeFile{
		name: "site.html", mtime: time.Now(),
		data:   []byte(`<html><body>hi</body></html>`),
		assets: map[string][]byte{"vendor/preact/x.mjs": []byte("doc version")},
	}
	svc := &fakeService{doc: liveDoc(dservice.ViewerHTML), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/vendor/preact/x.mjs", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || body != "doc version" {
		t.Fatalf("doc vendor status=%d body=%q", res.StatusCode, body)
	}

	res = do(t, srv, "GET", "/vendor/pdfjs/pdf.mjs", nil, nil)
	body = readBody(t, res)
	if res.StatusCode != 200 || body != `export default 1;` {
		t.Fatalf("bundle fallback status=%d body=%q", res.StatusCode, body)
	}
}

// A non-HTML document keeps the bundle at /vendor/ — its folder is not
// served at all.
func TestVendorBundleForNonHTML(t *testing.T) {
	ff := &fakeFile{
		name: "a.txt", mtime: time.Now(),
		data:   []byte("plain"),
		assets: map[string][]byte{"vendor/preact/x.mjs": []byte("doc version")},
	}
	svc := &fakeService{doc: liveDoc(dservice.ViewerText), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/vendor/preact/x.mjs", nil, nil)
	body := readBody(t, res)
	if res.StatusCode != 200 || body != `export const html = 1;` {
		t.Fatalf("vendor status=%d body=%q", res.StatusCode, body)
	}
}

// The PUT body shares /api/fs/text's 8 MiB cap: past it the answer is
// the same 413 input_too_large, and the 1 MiB text rule stays below.
func TestPutTextBodyLimit(t *testing.T) {
	ff := &fakeFile{name: "big.txt", mtime: time.Now()}
	svc := &fakeService{doc: liveDoc(dservice.ViewerText), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "PUT", "/_ns/text",
		map[string]any{"text": strings.Repeat("x", transport.TextBodyLimit), "revision": "r"},
		jsonHeaders())
	body := readBody(t, res)
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d body %q", res.StatusCode, body)
	}
	if !strings.Contains(body, "input_too_large") {
		t.Fatalf("body = %q", body)
	}
}

// The html live version covers every folder asset the capability has
// served: a CSS-only edit — file bytes and mtime untouched — still
// reports a change.
func TestEventsVersionTracksServedAssets(t *testing.T) {
	ff := &fakeFile{
		name: "site.html", mtime: time.Now(),
		data:   []byte(`<html><body>hi</body></html>`),
		assets: map[string][]byte{"css/site.css": []byte("body{}")},
	}
	svc := &fakeService{doc: liveDoc(dservice.ViewerHTML), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	// Serve the page and its stylesheet so the asset joins the version.
	if res := do(t, srv, "GET", "/site.html", nil, nil); res.StatusCode != 200 {
		t.Fatalf("html status = %d", res.StatusCode)
	} else {
		res.Body.Close()
	}
	if res := do(t, srv, "GET", "/css/site.css", nil, nil); res.StatusCode != 200 {
		t.Fatalf("css status = %d", res.StatusCode)
	} else {
		res.Body.Close()
	}

	req, _ := http.NewRequest("GET", srv.URL+"/_ns/events", nil)
	req.Host = testLabel
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var stream sseBuf
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			stream.add(sc.Text())
		}
	}()

	got := stream.wait(func(b string) bool { return strings.Contains(b, `"version"`) }, 2*time.Second)
	if !strings.Contains(got, "css/site.css") {
		t.Fatalf("first version lacks the served asset: %q", got)
	}

	// Only the asset moves — the document's own stat stays put.
	ff.mu.Lock()
	fileMtime := ff.mtime
	ff.mu.Unlock()
	ff.mutateAsset("css/site.css", "body{color:red}", time.Now())
	got = stream.wait(func(b string) bool { return strings.Count(b, "event: change") >= 2 }, 4*time.Second)
	if strings.Count(got, "event: change") < 2 {
		t.Fatalf("no asset-driven change in %q", got)
	}
	ff.mu.Lock()
	if !ff.mtime.Equal(fileMtime) {
		t.Fatal("the document's own mtime moved — the test did not isolate the asset")
	}
	ff.mu.Unlock()
}

// The appended script tag carries the version its page was served with,
// and live.js bakes that version in as SERVED — the first event's
// comparison the reload decision reads.
func TestLiveTagCarriesServedVersion(t *testing.T) {
	ff := &fakeFile{
		name: "site.html", mtime: time.Now(),
		data: []byte(`<html><body>hi</body></html>`),
	}
	svc := &fakeService{doc: liveDoc(dservice.ViewerHTML), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	res := do(t, srv, "GET", "/site.html", nil, nil)
	body := readBody(t, res)
	m := regexp.MustCompile(`/_ns/live\.js\?v=([^"']+)`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no versioned live tag in %q", body)
	}
	res = do(t, srv, "GET", "/_ns/live.js?v="+m[1], nil, nil)
	js := readBody(t, res)
	if res.StatusCode != 200 {
		t.Fatalf("live.js status = %d", res.StatusCode)
	}
	v, _ := url.QueryUnescape(m[1])
	if !strings.Contains(js, `SERVED = "`+v+`"`) {
		t.Fatalf("live.js does not carry the served version %q:\n%s", v, js)
	}
}

// After gone, a file back at the same version still reports a change —
// the client forgot the old one.
func TestEventsReturnAfterGoneAlwaysChanges(t *testing.T) {
	ff := &fakeFile{name: "a.txt", data: []byte("one"), mtime: time.Now()}
	svc := &fakeService{doc: liveDoc(dservice.ViewerText), file: ff}
	srv := newServer(t, svc)
	defer srv.Close()

	req, _ := http.NewRequest("GET", srv.URL+"/_ns/events", nil)
	req.Host = testLabel
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var stream sseBuf
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			stream.add(sc.Text())
		}
	}()

	stream.wait(func(b string) bool { return strings.Contains(b, `"version"`) }, 2*time.Second)
	ff.failStat(&fs.PathError{Op: "open", Path: "a.txt", Err: fs.ErrNotExist})
	stream.wait(func(b string) bool { return strings.Contains(b, "event: gone") }, 4*time.Second)

	// The file returns at the very version last held: still a change.
	ff.failStat(nil)
	got := stream.wait(func(b string) bool { return strings.Count(b, "event: change") >= 2 }, 4*time.Second)
	if strings.Count(got, "event: change") < 2 {
		t.Fatalf("no change after the file returned in %q", got)
	}
}

// Stop ends the open event streams so the server's Shutdown does not
// wait on them.
func TestStopEndsEventStreams(t *testing.T) {
	h := New(&fakeService{doc: liveDoc(dservice.ViewerText),
		file: &fakeFile{name: "a.txt", data: []byte("one"), mtime: time.Now()}}, testAssets)
	srv := httptest.NewServer(h)
	defer srv.Close()

	req, _ := http.NewRequest("GET", srv.URL+"/_ns/events", nil)
	req.Host = testLabel
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	// The connect change proves the stream is live, then Stop ends it.
	read := make(chan error, 2)
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := res.Body.Read(buf); err != nil {
				read <- err
				return
			}
		}
	}()
	select {
	case <-read:
		t.Fatal("stream ended before Stop")
	case <-time.After(300 * time.Millisecond):
	}
	h.Stop()
	select {
	case err := <-read:
		if err == nil {
			t.Fatal("stream read returned nil error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the stream stayed open after Stop")
	}
}
