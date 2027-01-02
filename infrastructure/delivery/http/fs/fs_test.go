package fs

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/jahrulnr/nusashell/application/filemanager"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repocodeworkspace "github.com/jahrulnr/nusashell/infrastructure/repository/codeworkspace"
	repofiletree "github.com/jahrulnr/nusashell/infrastructure/repository/filetree"
)

// newMux mounts the boundary on a real local tree; root is a fresh temp
// dir the tests fill.
func newMux(t *testing.T, protected ...string) (*gin.Engine, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	fm := repofiletree.NewLocal()
	files := filemanager.New(fm, protected, runtime.GOOS, repocodeworkspace.Codec{})
	r := gin.New()
	Register(r.Group("/api"), fm, files, nil, nil)
	return r, root
}

func do(r *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	rreq := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		rreq.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, rreq)
	return rec
}

func problem(t *testing.T, rec *httptest.ResponseRecorder) (int, string) {
	t.Helper()
	var doc struct {
		Status int    `json:"status"`
		Code   string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("problem body %q: %v", rec.Body.String(), err)
	}
	return doc.Status, doc.Code
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBrowseTruncated(t *testing.T) {
	root := t.TempDir()
	for i := range maxEntries + 3 {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprintf("dir%05d", i)), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), repofiletree.NewLocal(), nil, nil, nil)

	req := httptest.NewRequest("GET", "/api/fs/browse?path="+url.QueryEscape(root), nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out browseDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Entries) != maxEntries {
		t.Fatalf("entries = %d, want %d", len(out.Entries), maxEntries)
	}
	if !out.Truncated {
		t.Fatal("want truncated true when listing exceeds cap")
	}
}

// The problem code must come from the contract's closed enum —
// "forbidden" is not a member (the catalog's 403 code is
// forbidden_origin). An unreadable directory emits the undocumented
// string today.
func TestBrowseUnreadableDirUsesCatalogCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits differ on Windows")
	}
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(locked, 0o700) }() // let TempDir clean up

	r := gin.New()
	Register(r.Group("/api"), repofiletree.NewLocal(), nil, nil, nil)
	req := httptest.NewRequest("GET", "/api/fs/browse?path="+url.QueryEscape(locked), nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	catalog := map[string]bool{
		"invalid_argument": true, "forbidden_origin": true, "not_found": true,
		"interrupted": true, "gone": true, "input_too_large": true,
		"queue_full": true, "internal": true, "upstream_error": true,
		"unavailable": true, "upstream_timeout": true, "access_denied": true,
		"agent_credential": true, "protected_path": true, "name_exists": true,
		"folder_conflict": true, "file_changed": true, "not_text": true,
		"trash_unavailable": true, "conflict": true,
	}
	if !catalog[fmt.Sprint(doc["code"])] {
		t.Fatalf("code %q is not in the contract's closed enum", doc["code"])
	}
}

// A Stat that fails for permission reasons is not a missing directory —
// today every Stat error reports 404 "no such directory", hiding the
// real cause from the picker.
func TestBrowseStatPermissionIsNotNotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), permTree{}, nil, nil, nil)
	req := httptest.NewRequest("GET", "/api/fs/browse?path=/locked", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code == 404 {
		t.Fatal("permission-denied stat reported as not_found")
	}
}

// The Files pane's drive buttons come from the same roots browse answers:
// "/" on unix, the present drive letters on Windows.
func TestListRoots(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("drive roots differ on Windows")
	}
	r, dir := newMux(t)

	rec := do(r, "GET", "/api/fs/list?path="+url.QueryEscape(dir), "")
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out fileListingDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Roots) != 1 || out.Roots[0].Name != "/" || out.Roots[0].Path != "/" {
		t.Fatalf("roots = %+v, want [{Name:/ Path:/}]", out.Roots)
	}
	if out.Path != dir {
		t.Fatalf("path = %q, want %q", out.Path, dir)
	}
}

// permTree denies every path — the shape of a directory the picker can
// see but not open.
type permTree struct{}

func (permTree) Stat(string) (fs.FileInfo, error)      { return nil, fs.ErrPermission }
func (permTree) ReadDir(string) ([]fs.DirEntry, error) { return nil, fs.ErrPermission }
func (permTree) HomeDir() (string, error)              { return "/home/x", nil }

// fakeConsent is an in-memory ConsentService for the endpoint tests.
type fakeConsent struct {
	on    bool
	calls []string
}

func (f *fakeConsent) Consent(_ context.Context, root string) (string, bool, error) {
	f.calls = append(f.calls, "get:"+root)
	return filepath.Clean(root), f.on, nil
}

func (f *fakeConsent) SetConsent(_ context.Context, root string, enabled bool) (string, bool, error) {
	f.calls = append(f.calls, "put:"+root)
	f.on = enabled
	return filepath.Clean(root), enabled, nil
}

func TestMeaningConsentEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fc := &fakeConsent{}
	r := gin.New()
	Register(r.Group("/api"), repofiletree.NewLocal(), nil, nil, fc)

	// GET missing row → enabled false
	req := httptest.NewRequest("GET", "/api/fs/meaning-consent?path=/tmp", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out consentDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Path != "/tmp" || out.Enabled {
		t.Fatalf("GET out = %+v", out)
	}

	// PUT enables → same shape back
	body := `{"path":"/tmp","enabled":true}`
	req = httptest.NewRequest("PUT", "/api/fs/meaning-consent", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("PUT status = %d, body = %s", rec.Code, rec.Body.String())
	}
	out = consentDTO{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Path != "/tmp" || !out.Enabled {
		t.Fatalf("PUT out = %+v", out)
	}
	if !fc.on {
		t.Fatal("service did not store enabled")
	}
}

// A bad body is a 400; a service error maps through RespondError.
func TestMeaningConsentBadRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fc := &fakeConsent{}
	r := gin.New()
	Register(r.Group("/api"), repofiletree.NewLocal(), nil, nil, fc)

	req := httptest.NewRequest("PUT", "/api/fs/meaning-consent", strings.NewReader("not json"))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("bad body status = %d", rec.Code)
	}

	// nil consent → routes unregistered
	r2 := gin.New()
	Register(r2.Group("/api"), repofiletree.NewLocal(), nil, nil, nil)
	req = httptest.NewRequest("GET", "/api/fs/meaning-consent?path=/tmp", nil)
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Fatalf("nil consent status = %d, want 404", rec.Code)
	}
}

// --- the file actions -----------------------------------------------

func TestListPageShape(t *testing.T) {
	r, dir := newMux(t)
	write(t, filepath.Join(dir, "b.txt"), "bb")
	write(t, filepath.Join(dir, "a.txt"), "a")
	if err := os.Mkdir(filepath.Join(dir, "Folder"), 0o755); err != nil {
		t.Fatal(err)
	}

	rec := do(r, "GET", "/api/fs/list?path="+url.QueryEscape(dir)+"&hidden=1", "")
	if rec.Code != 200 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out fileListingDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Total != 3 || len(out.Entries) != 3 {
		t.Fatalf("total/entries = %d/%d", out.Total, len(out.Entries))
	}
	if out.Entries[0].Kind != "folder" || out.Entries[0].Name != "Folder" {
		t.Fatalf("first entry = %+v, want folder first", out.Entries[0])
	}
	if out.Entries[1].Name != "a.txt" || out.Entries[1].Kind != "file" {
		t.Fatalf("second entry = %+v", out.Entries[1])
	}
	if out.Entries[1].Size == nil || *out.Entries[1].Size != 1 {
		t.Fatalf("size = %+v", out.Entries[1].Size)
	}
	if out.Entries[1].ModifiedAt == nil {
		t.Fatal("modifiedAt missing on a file")
	}
}

func TestListPagePathRules(t *testing.T) {
	r, dir := newMux(t)

	rec := do(r, "GET", "/api/fs/list?path=relative/dir", "")
	if rec.Code != 400 {
		t.Fatalf("relative status = %d", rec.Code)
	}
	if _, code := problem(t, rec); code != "invalid_argument" {
		t.Fatalf("relative code = %q", code)
	}

	rec = do(r, "GET", "/api/fs/list?path="+url.QueryEscape(filepath.Join(dir, "missing")), "")
	if rec.Code != 404 {
		t.Fatalf("missing status = %d", rec.Code)
	}
	if _, code := problem(t, rec); code != "not_found" {
		t.Fatalf("missing code = %q", code)
	}
}

func TestListPageUnreadableIsForbiddenOrigin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission bits differ on Windows")
	}
	r, dir := newMux(t)
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(locked, 0o700) }()

	// The listing shares browse's documented 403 — forbidden_origin,
	// not the file actions' access_denied.
	rec := do(r, "GET", "/api/fs/list?path="+url.QueryEscape(locked), "")
	if rec.Code != 403 {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, code := problem(t, rec); code != "forbidden_origin" {
		t.Fatalf("code = %q, want forbidden_origin", code)
	}
}

func TestCreateEntryEndpoint(t *testing.T) {
	r, dir := newMux(t)

	rec := do(r, "POST", "/api/fs/entries",
		fmt.Sprintf(`{"dir":%q,"name":"d","kind":"folder"}`, dir))
	if rec.Code != 201 {
		t.Fatalf("create folder status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var e fileEntryDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if e.Kind != "folder" || e.Name != "d" {
		t.Fatalf("entry = %+v", e)
	}

	rec = do(r, "POST", "/api/fs/entries",
		fmt.Sprintf(`{"dir":%q,"name":"f.txt","kind":"file"}`, dir))
	if rec.Code != 201 {
		t.Fatalf("create file status = %d", rec.Code)
	}

	rec = do(r, "POST", "/api/fs/entries",
		fmt.Sprintf(`{"dir":%q,"name":"f.txt","kind":"file"}`, dir))
	if rec.Code != 409 {
		t.Fatalf("duplicate status = %d", rec.Code)
	}
	if _, code := problem(t, rec); code != "name_exists" {
		t.Fatalf("duplicate code = %q", code)
	}

	rec = do(r, "POST", "/api/fs/entries",
		fmt.Sprintf(`{"dir":%q,"name":"a/b","kind":"file"}`, dir))
	if rec.Code != 400 {
		t.Fatalf("slash name status = %d", rec.Code)
	}

	rec = do(r, "POST", "/api/fs/entries",
		fmt.Sprintf(`{"dir":%q,"name":"x","kind":"weird"}`, dir))
	if rec.Code != 400 {
		t.Fatalf("bad kind status = %d", rec.Code)
	}

	rec = do(r, "POST", "/api/fs/entries",
		fmt.Sprintf(`{"dir":%q,"name":"x","kind":"file"}`, filepath.Join(dir, "missing")))
	if rec.Code != 404 {
		t.Fatalf("missing dir status = %d", rec.Code)
	}

	// Wrong content type → 400 before the body is read.
	req := httptest.NewRequest("POST", "/api/fs/entries", strings.NewReader(`{"dir":"/tmp"}`))
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("wrong content-type status = %d", rec.Code)
	}
}

func TestRenameEntryEndpoint(t *testing.T) {
	r, dir := newMux(t)
	p := filepath.Join(dir, "old.txt")
	write(t, p, "x")

	rec := do(r, "POST", "/api/fs/rename",
		fmt.Sprintf(`{"path":%q,"name":"new.txt"}`, p))
	if rec.Code != 200 {
		t.Fatalf("rename status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var e fileEntryDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if e.Name != "new.txt" {
		t.Fatalf("entry = %+v", e)
	}

	write(t, filepath.Join(dir, "taken.txt"), "x")
	rec = do(r, "POST", "/api/fs/rename",
		fmt.Sprintf(`{"path":%q,"name":"taken.txt"}`, filepath.Join(dir, "new.txt")))
	if rec.Code != 409 {
		t.Fatalf("collision status = %d", rec.Code)
	}
	if _, code := problem(t, rec); code != "name_exists" {
		t.Fatalf("collision code = %q", code)
	}

	rec = do(r, "POST", "/api/fs/rename",
		fmt.Sprintf(`{"path":%q,"name":"y"}`, filepath.Join(dir, "gone.txt")))
	if rec.Code != 404 {
		t.Fatalf("missing status = %d", rec.Code)
	}
}

func TestTransferEndpoint(t *testing.T) {
	r, dir := newMux(t)
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	for _, d := range []string{src, dst} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(src, "a.txt"), "A")
	write(t, filepath.Join(src, "b.txt"), "B")

	// copy → done holds both entries
	rec := do(r, "POST", "/api/fs/transfer",
		fmt.Sprintf(`{"action":"copy","paths":[%q,%q],"dir":%q,"onConflict":"fail"}`,
			filepath.Join(src, "a.txt"), filepath.Join(src, "b.txt"), dst))
	if rec.Code != 200 {
		t.Fatalf("copy status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var res fileResultDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 2 || res.Failed != nil {
		t.Fatalf("result = %+v", res)
	}

	// fail with a taken name → 409 name_exists, nothing more copied
	rec = do(r, "POST", "/api/fs/transfer",
		fmt.Sprintf(`{"action":"copy","paths":[%q,%q],"dir":%q,"onConflict":"fail"}`,
			filepath.Join(src, "a.txt"), filepath.Join(src, "b.txt"), dst))
	if rec.Code != 409 {
		t.Fatalf("conflict status = %d", rec.Code)
	}
	if _, code := problem(t, rec); code != "name_exists" {
		t.Fatalf("conflict code = %q", code)
	}

	// keep_both numbers the colliding names
	rec = do(r, "POST", "/api/fs/transfer",
		fmt.Sprintf(`{"action":"copy","paths":[%q],"dir":%q,"onConflict":"keep_both"}`,
			filepath.Join(src, "a.txt"), dst))
	if rec.Code != 200 {
		t.Fatalf("keep_both status = %d, body = %s", rec.Code, rec.Body.String())
	}
	res = fileResultDTO{}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 || res.Done[0].Name != "a (2).txt" {
		t.Fatalf("keep_both done = %+v", res.Done)
	}

	// move works too — dst already holds b.txt from the first copy, so
	// move a third file instead.
	write(t, filepath.Join(src, "c.txt"), "C")
	rec = do(r, "POST", "/api/fs/transfer",
		fmt.Sprintf(`{"action":"move","paths":[%q],"dir":%q,"onConflict":"fail"}`,
			filepath.Join(src, "c.txt"), dst))
	if rec.Code != 200 {
		t.Fatalf("move status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(src, "c.txt")); !os.IsNotExist(err) {
		t.Fatal("move left the source")
	}

	// a missing source lands in failed, not an HTTP error
	rec = do(r, "POST", "/api/fs/transfer",
		fmt.Sprintf(`{"action":"copy","paths":[%q,%q],"dir":%q,"onConflict":"fail"}`,
			filepath.Join(src, "gone.txt"), filepath.Join(src, "gone2.txt"), dst))
	if rec.Code != 200 {
		t.Fatalf("per-entry failure status = %d", rec.Code)
	}
	res = fileResultDTO{}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Failed == nil || res.Failed.Code != "not_found" {
		t.Fatalf("failed = %+v", res.Failed)
	}
	if len(res.Done) != 0 {
		t.Fatalf("done = %+v, want empty (first failure stops)", res.Done)
	}

	// bad action → 400
	rec = do(r, "POST", "/api/fs/transfer",
		fmt.Sprintf(`{"action":"merge","paths":[%q],"dir":%q}`, filepath.Join(src, "a.txt"), dst))
	if rec.Code != 400 {
		t.Fatalf("bad action status = %d", rec.Code)
	}

	// folder onto folder name with replace → 409 folder_conflict
	if err := os.Mkdir(filepath.Join(dst, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec = do(r, "POST", "/api/fs/transfer",
		fmt.Sprintf(`{"action":"copy","paths":[%q],"dir":%q,"onConflict":"replace"}`,
			filepath.Join(src, "sub"), dst))
	if rec.Code != 409 {
		t.Fatalf("folder_conflict status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, code := problem(t, rec); code != "folder_conflict" {
		t.Fatalf("folder_conflict code = %q", code)
	}
}

func TestDeleteEndpoint(t *testing.T) {
	r, dir := newMux(t)
	p := filepath.Join(dir, "gone.txt")
	write(t, p, "x")

	// permanent only — trash coverage lives in the application tests;
	// this binary must never touch the real wastebasket.
	rec := do(r, "POST", "/api/fs/delete",
		fmt.Sprintf(`{"paths":[%q],"permanent":true}`, p))
	if rec.Code != 200 {
		t.Fatalf("delete status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var res fileResultDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Done) != 1 || res.Done[0].Name != "gone.txt" {
		t.Fatalf("done = %+v", res.Done)
	}
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatal("file still present")
	}

	// missing → failed not_found inside a 200
	rec = do(r, "POST", "/api/fs/delete",
		fmt.Sprintf(`{"paths":[%q],"permanent":true}`, filepath.Join(dir, "missing.txt")))
	if rec.Code != 200 {
		t.Fatalf("missing delete status = %d", rec.Code)
	}
	res = fileResultDTO{}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Failed == nil || res.Failed.Code != "not_found" {
		t.Fatalf("failed = %+v", res.Failed)
	}
}

func TestDeleteProtectedPath(t *testing.T) {
	home := t.TempDir()
	r, _ := newMux(t, home)

	rec := do(r, "POST", "/api/fs/delete",
		fmt.Sprintf(`{"paths":[%q],"permanent":true}`, home))
	if rec.Code != 400 {
		t.Fatalf("protected delete status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if _, code := problem(t, rec); code != "protected_path" {
		t.Fatalf("code = %q, want protected_path", code)
	}
}

func TestUploadEndpoint(t *testing.T) {
	r, dir := newMux(t)

	upload := func(name, onConflict, body string) *httptest.ResponseRecorder {
		target := "/api/fs/upload?dir=" + url.QueryEscape(dir) +
			"&name=" + url.QueryEscape(name) + "&onConflict=" + onConflict
		req := httptest.NewRequest("PUT", target, strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	rec := upload("up.bin", "fail", "data")
	if rec.Code != 201 {
		t.Fatalf("upload status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var e fileEntryDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if e.Name != "up.bin" || e.Size == nil || *e.Size != 4 {
		t.Fatalf("entry = %+v", e)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "up.bin")); string(got) != "data" {
		t.Fatal("uploaded bytes wrong")
	}

	rec = upload("up.bin", "fail", "again")
	if rec.Code != 409 {
		t.Fatalf("conflict status = %d", rec.Code)
	}
	if _, code := problem(t, rec); code != "name_exists" {
		t.Fatalf("conflict code = %q", code)
	}

	rec = upload("up.bin", "keep_both", "v2")
	if rec.Code != 201 {
		t.Fatalf("keep_both status = %d", rec.Code)
	}
	e = fileEntryDTO{}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if e.Name != "up (2).bin" {
		t.Fatalf("keep_both name = %q", e.Name)
	}

	rec = upload("up.bin", "replace", "v3")
	if rec.Code != 201 {
		t.Fatalf("replace status = %d", rec.Code)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "up.bin")); string(got) != "v3" {
		t.Fatal("replace content wrong")
	}

	// missing params → 400
	req := httptest.NewRequest("PUT", "/api/fs/upload?dir="+url.QueryEscape(dir), strings.NewReader("x"))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("missing name status = %d", rec.Code)
	}

	// bad onConflict → 400
	rec = upload("x.bin", "merge", "x")
	if rec.Code != 400 {
		t.Fatalf("bad onConflict status = %d", rec.Code)
	}
}

func TestTextEndpoints(t *testing.T) {
	r, dir := newMux(t)
	p := filepath.Join(dir, "note.txt")
	write(t, p, "hello\r\nworld\n")

	// GET → {path,text,digest}
	rec := do(r, "GET", "/api/fs/text?path="+url.QueryEscape(p), "")
	if rec.Code != 200 {
		t.Fatalf("read status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var tf textFileDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &tf); err != nil {
		t.Fatal(err)
	}
	if tf.Text != "hello\r\nworld\n" || tf.Digest == "" {
		t.Fatalf("text file = %+v", tf)
	}

	// PUT with the digest → 200, new digest
	body := fmt.Sprintf(`{"path":%q,"text":"edited\n","digest":%q}`, p, tf.Digest)
	rec = do(r, "PUT", "/api/fs/text", body)
	if rec.Code != 200 {
		t.Fatalf("write status = %d, body = %s", rec.Code, rec.Body.String())
	}
	tf2 := textFileDTO{}
	if err := json.Unmarshal(rec.Body.Bytes(), &tf2); err != nil {
		t.Fatal(err)
	}
	if tf2.Digest == tf.Digest || tf2.Text != "edited\n" {
		t.Fatalf("write out = %+v", tf2)
	}
	if got, _ := os.ReadFile(p); string(got) != "edited\n" {
		t.Fatal("file not written")
	}

	// stale digest → 409 file_changed
	body = fmt.Sprintf(`{"path":%q,"text":"clobber","digest":%q}`, p, tf.Digest)
	rec = do(r, "PUT", "/api/fs/text", body)
	if rec.Code != 409 {
		t.Fatalf("stale digest status = %d", rec.Code)
	}
	if _, code := problem(t, rec); code != "file_changed" {
		t.Fatalf("stale digest code = %q", code)
	}
	if got, _ := os.ReadFile(p); string(got) != "edited\n" {
		t.Fatal("file_changed still wrote")
	}

	// binary → 400 not_text
	bin := filepath.Join(dir, "bin.dat")
	write(t, bin, string([]byte{0xff, 0xfe}))
	rec = do(r, "GET", "/api/fs/text?path="+url.QueryEscape(bin), "")
	if rec.Code != 400 {
		t.Fatalf("binary status = %d", rec.Code)
	}
	if _, code := problem(t, rec); code != "not_text" {
		t.Fatalf("binary code = %q", code)
	}

	// missing → 404; folder → 400
	rec = do(r, "GET", "/api/fs/text?path="+url.QueryEscape(filepath.Join(dir, "missing.txt")), "")
	if rec.Code != 404 {
		t.Fatalf("missing status = %d", rec.Code)
	}
	rec = do(r, "GET", "/api/fs/text?path="+url.QueryEscape(dir), "")
	if rec.Code != 400 {
		t.Fatalf("folder status = %d", rec.Code)
	}

	// >1 MiB file → 413 input_too_large
	big := filepath.Join(dir, "big.txt")
	write(t, big, strings.Repeat("x", (1<<20)+1))
	rec = do(r, "GET", "/api/fs/text?path="+url.QueryEscape(big), "")
	if rec.Code != 413 {
		t.Fatalf("oversize status = %d, body = %.200s", rec.Code, rec.Body.String())
	}
	if _, code := problem(t, rec); code != "input_too_large" {
		t.Fatalf("oversize code = %q", code)
	}

	// PUT text over 1 MiB → 413 (the 8 MiB body cap lets it through)
	bigText := strings.Repeat("y", (1<<20)+1)
	body = fmt.Sprintf(`{"path":%q,"text":%q,"digest":"x"}`, p, bigText)
	rec = do(r, "PUT", "/api/fs/text", body)
	if rec.Code != 413 {
		t.Fatalf("oversize write status = %d", rec.Code)
	}
}

func TestBrowseWorkspaceFilesOptIn(t *testing.T) {
	r, root := newMux(t)
	if err := os.Mkdir(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "Team.CODE-WORKSPACE"), `{"folders":[]}`)
	write(t, filepath.Join(root, ".hidden.code-workspace"), `{"folders":[]}`)
	write(t, filepath.Join(root, "notes.txt"), "x")

	rec := do(r, "GET", "/api/fs/browse?path="+url.QueryEscape(root), "")
	if rec.Code != 200 {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var plain browseDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &plain); err != nil {
		t.Fatal(err)
	}
	if len(plain.Entries) != 1 || plain.Entries[0].Name != "adir" || plain.Entries[0].WorkspaceFile {
		t.Fatalf("default entries = %+v", plain.Entries)
	}

	rec = do(r, "GET", "/api/fs/browse?path="+url.QueryEscape(root)+"&workspaceFiles=true", "")
	if rec.Code != 200 {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var out browseDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Entries) != 3 {
		t.Fatalf("entries = %+v", out.Entries)
	}
	if out.Entries[0].Name != "adir" || out.Entries[0].WorkspaceFile {
		t.Fatalf("directory did not sort first: %+v", out.Entries)
	}
	if !out.Entries[1].WorkspaceFile || !out.Entries[1].Hidden || out.Entries[1].Name != ".hidden.code-workspace" {
		t.Fatalf("hidden workspace entry = %+v", out.Entries[1])
	}
	if !out.Entries[2].WorkspaceFile || out.Entries[2].Hidden || out.Entries[2].Name != "Team.CODE-WORKSPACE" {
		t.Fatalf("workspace entry = %+v", out.Entries[2])
	}
}

func TestBrowseWorkspaceFilesRejectsBadFlag(t *testing.T) {
	r, root := newMux(t)
	rec := do(r, "GET", "/api/fs/browse?path="+url.QueryEscape(root)+"&workspaceFiles=yes", "")
	if rec.Code != 400 {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	_, code := problem(t, rec)
	if code != "invalid_argument" {
		t.Fatalf("code = %q", code)
	}
}

func workspaceFileURI(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(p) >= 2 && p[1] == ':' {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func TestCodeWorkspaceHTTPImport(t *testing.T) {
	r, root := newMux(t)
	one := filepath.Join(root, "one")
	space := filepath.Join(root, "space dir")
	mkdirTest(t, one)
	mkdirTest(t, space)
	uri := workspaceFileURI(space)
	if !strings.Contains(uri, "%20") {
		t.Fatalf("test URI %q does not exercise percent encoding", uri)
	}
	ws := filepath.Join(root, "team.code-workspace")
	write(t, ws, `{
  // jsonc
  "folders":[{"path":"one"},{"uri":"`+uri+`"},{"path":"missing"},{"uri":"https://example.test/x"}],
  "nusashell":{"name":"","pinned":false,"memoryGlobalEnabled":false}
}`)
	rec := do(r, "GET", "/api/fs/code-workspace?path="+url.QueryEscape(ws), "")
	if rec.Code != 200 {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var out codeWorkspaceDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Folders) != 2 || out.Folders[0] != one || out.Folders[1] != space {
		t.Fatalf("folders = %+v want %q,%q", out.Folders, one, space)
	}
	if len(out.Skipped) != 2 || out.Skipped[0] != "missing" || out.Skipped[1] != "https://example.test/x" {
		t.Fatalf("skipped = %+v", out.Skipped)
	}
	if out.Nusashell == nil || out.Nusashell.Name == nil || *out.Nusashell.Name != "" || out.Nusashell.Pinned == nil || *out.Nusashell.Pinned != false || out.Nusashell.MemoryGlobalEnabled == nil || *out.Nusashell.MemoryGlobalEnabled != false {
		t.Fatalf("nusashell = %+v", out.Nusashell)
	}
}

func mkdirTest(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestCodeWorkspaceHTTPWriteConflictAndReplace(t *testing.T) {
	r, root := newMux(t)
	folder := filepath.Join(root, "folder")
	mkdirTest(t, folder)
	body := `{"dir":` + strconvQuote(root) + `,"name":"team.code-workspace","folders":[` + strconvQuote(folder) + `],"nusashell":{"name":"Team","instructions":"","pinned":false}}`
	rec := do(r, "PUT", "/api/fs/code-workspace", body)
	if rec.Code != 200 {
		t.Fatalf("create status = %d body = %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Path != filepath.Join(root, "team.code-workspace") {
		t.Fatalf("path = %q", created.Path)
	}

	rec = do(r, "PUT", "/api/fs/code-workspace", body)
	if rec.Code != 409 {
		t.Fatalf("conflict status = %d body = %s", rec.Code, rec.Body.String())
	}
	var problemDoc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &problemDoc); err != nil {
		t.Fatal(err)
	}
	if problemDoc["code"] != "name_exists" || problemDoc["digest"] == "" {
		t.Fatalf("problem = %+v", problemDoc)
	}

	// A confirmed replace preserves settings already in the target.
	existing := `{"folders":[{"path":"old"}],"settings":{"editor.tabSize":2},"nusashell":{"name":"old"}}`
	write(t, created.Path, existing)
	rec = do(r, "GET", "/api/fs/text?path="+url.QueryEscape(created.Path), "")
	var textDoc textFileDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &textDoc); err != nil {
		t.Fatal(err)
	}
	confirmed := `{"dir":` + strconvQuote(root) + `,"name":"team.code-workspace","folders":[` + strconvQuote(folder) + `],"nusashell":{"name":"Team","instructions":"","pinned":false},"digest":` + strconvQuote(textDoc.Digest) + `}`
	rec = do(r, "PUT", "/api/fs/code-workspace", confirmed)
	if rec.Code != 200 {
		t.Fatalf("replace status = %d body = %s", rec.Code, rec.Body.String())
	}
	data, err := os.ReadFile(created.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"editor.tabSize": 2`) || !strings.Contains(string(data), `"path": "folder"`) {
		t.Fatalf("replaced file = %s", data)
	}
}

func TestCodeWorkspaceHTTPConfirmedOverwriteOfMalformedFileLeavesBytes(t *testing.T) {
	for _, existing := range []string{"", `{"settings":`} {
		t.Run(fmt.Sprintf("existing-%d", len(existing)), func(t *testing.T) {
			r, root := newMux(t)
			folder := filepath.Join(root, "folder")
			mkdirTest(t, folder)
			target := filepath.Join(root, "team.code-workspace")
			write(t, target, existing)
			rec := do(r, "GET", "/api/fs/text?path="+url.QueryEscape(target), "")
			if rec.Code != 200 {
				t.Fatalf("read status = %d body = %s", rec.Code, rec.Body.String())
			}
			var textDoc textFileDTO
			if err := json.Unmarshal(rec.Body.Bytes(), &textDoc); err != nil {
				t.Fatal(err)
			}
			confirmed := `{"dir":` + strconvQuote(root) + `,"name":"team.code-workspace","folders":[` + strconvQuote(folder) + `],"nusashell":{"name":"Team"},"digest":` + strconvQuote(textDoc.Digest) + `}`
			rec = do(r, "PUT", "/api/fs/code-workspace", confirmed)
			if rec.Code != 400 {
				t.Fatalf("status = %d body = %s, want malformed existing refused", rec.Code, rec.Body.String())
			}
			data, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != existing {
				t.Fatalf("existing bytes changed: %q -> %q", existing, data)
			}
		})
	}
}

func strconvQuote(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

// A container named in the query is where the action happens, and this
// computer's own files are never the answer for one that is gone.
func TestContainerQueryNeverReachesThisComputer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	here, there := t.TempDir(), t.TempDir()
	write(t, filepath.Join(here, "mine.txt"), "mine")
	write(t, filepath.Join(there, "theirs.txt"), "theirs")
	local := repofiletree.NewLocal()
	inside := func(_ context.Context, id string) (*filemanager.App, drepo.FileTree, error) {
		if id != "dkr_1" {
			return nil, nil, apperror.NewCoded(404, "docker_container_missing", "no such container", nil)
		}
		return filemanager.New(local, nil, runtime.GOOS, nil), local, nil
	}
	r := gin.New()
	Register(r.Group("/api"), local, filemanager.New(local, nil, runtime.GOOS, nil), inside, nil)
	mine, folder := filepath.Join(here, "mine.txt"), strconv.Quote(here)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/fs/list?path=" + url.QueryEscape(here), ""},
		{"POST", "/api/fs/entries?", `{"parent":` + folder + `,"name":"a","kind":"file"}`},
		{"POST", "/api/fs/rename?", `{"path":` + strconv.Quote(mine) + `,"name":"b"}`},
		{"POST", "/api/fs/transfer?", `{"paths":[` + strconv.Quote(mine) + `],"to":` + folder + `,"op":"copy"}`},
		{"POST", "/api/fs/delete?", `{"paths":[` + strconv.Quote(mine) + `],"permanent":true}`},
		{"PUT", "/api/fs/upload?name=up.txt&parent=" + url.QueryEscape(here), "x"},
		{"GET", "/api/fs/text?path=" + url.QueryEscape(mine), ""},
		{"PUT", "/api/fs/text?path=" + url.QueryEscape(mine), "x"},
	} {
		if status, code := problem(t, do(r, tc.method, tc.path+"&container=dkr_gone", tc.body)); status != 404 || code != "docker_container_missing" {
			t.Errorf("%s %s = %d %s", tc.method, tc.path, status, code)
		}
	}
	if data, err := os.ReadFile(mine); err != nil || string(data) != "mine" {
		t.Errorf("mine.txt = %q, %v", data, err)
	}
	if left, _ := os.ReadDir(here); len(left) != 1 {
		t.Errorf("this computer's folder = %v", left)
	}
	if w := do(r, "GET", "/api/fs/list?container=dkr_1&path="+url.QueryEscape(there), ""); w.Code != 200 || !strings.Contains(w.Body.String(), "theirs.txt") {
		t.Errorf("list = %d %s", w.Code, w.Body)
	}
}
