package admin

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

type gitRecordedRequest struct {
	method string
	path   string
	query  url.Values
	body   string
}

type gitFakeServer struct {
	requests []gitRecordedRequest
	// roots is the raw array GET /api/git answers inside {"roots": ...}.
	roots string
	// truncated adds "truncated":true to the GET /api/git answer.
	truncated bool
	// messageCode is the status POST /api/git/message answers; 0 means 200.
	messageCode int
	// commitCode is the status POST /api/git/commit answers; 0 means 200.
	commitCode int
}

const gitFakeStatus = `{"root":"/repo","repoRoot":"/repo","branch":"main","upstream":"origin/main","ahead":1,"behind":0,"changes":[{"path":"a.txt","index":"M"},{"path":"b.txt","worktree":"M"},{"path":"c.txt","untracked":true},{"path":"d.txt","conflict":true}]}`

func (f *gitFakeServer) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		_, _ = io.WriteString(w, `{"required":false}`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	f.requests = append(f.requests, gitRecordedRequest{method: r.Method, path: r.URL.Path, query: r.URL.Query(), body: string(raw)})
	writeJSON := func(status int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
	roots := f.roots
	if roots == "" {
		roots = `[{"path":"/repo","available":true,"repoRoot":"/repo"}]`
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/git":
		answer := `{"roots":` + roots + `}`
		if f.truncated {
			answer = `{"roots":` + roots + `,"truncated":true}`
		}
		writeJSON(200, answer)
	case r.Method == http.MethodGet && r.URL.Path == "/api/git/status":
		writeJSON(200, gitFakeStatus)
	case r.Method == http.MethodGet && r.URL.Path == "/api/git/diff":
		staged := "false"
		if r.URL.Query().Get("staged") == "1" {
			staged = "true"
		}
		writeJSON(200, `{"path":"a.txt","staged":`+staged+`,"before":{"text":"old\n"},"after":{"text":"new\n"}}`)
	case r.Method == http.MethodPost && (r.URL.Path == "/api/git/stage" || r.URL.Path == "/api/git/unstage" || r.URL.Path == "/api/git/discard"):
		writeJSON(200, gitFakeStatus)
	case r.Method == http.MethodPost && r.URL.Path == "/api/git/message":
		if f.messageCode != 0 {
			writeJSON(f.messageCode, `{"detail":"the utility model is not assigned"}`)
			return
		}
		writeJSON(200, `{"message":"second commit"}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/git/commit":
		if f.commitCode != 0 {
			writeJSON(f.commitCode, `{"detail":"nothing staged to commit"}`)
			return
		}
		writeJSON(200, `{"hash":"abc1234","subject":"second","status":`+gitFakeStatus+`}`)
	case r.Method == http.MethodPost && (r.URL.Path == "/api/git/pull" || r.URL.Path == "/api/git/push"):
		writeJSON(200, `{"output":"Everything up-to-date\n","status":`+gitFakeStatus+`}`)
	default:
		writeJSON(404, `{"detail":"no such route"}`)
	}
}

func newGitFakeServer(t *testing.T) (*httptest.Server, *gitFakeServer) {
	t.Helper()
	f := &gitFakeServer{}
	return httptest.NewServer(http.HandlerFunc(f.serve)), f
}

func runGit(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	var out, errb bytes.Buffer
	code := Git(args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

func lastGitRequest(f *gitFakeServer) gitRecordedRequest {
	return f.requests[len(f.requests)-1]
}

func TestGitUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Git(nil, nil, &out, &errb); code != 2 || !strings.Contains(errb.String(), "usage:") {
		t.Fatalf("no args = %d err %q", code, errb.String())
	}
	if code := Git([]string{"bogus"}, nil, &out, &errb); code != 2 || !strings.Contains(errb.String(), `unknown git command "bogus"`) {
		t.Fatalf("bogus = %d err %q", code, errb.String())
	}
	if code := Git([]string{"--help"}, nil, &out, &errb); code != 0 || !strings.Contains(out.String(), "git <command>") {
		t.Fatalf("help = %d out %q", code, out.String())
	}
	if code := Git([]string{"status", "extra"}, nil, &out, &errb); code != 2 {
		t.Fatalf("positional = %d, want 2", code)
	}
}

func TestGitReposPrintsRoots(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	code, out, errOut := runGit(t, srv, "repos", "--workspace", "/ws")
	if code != 0 || errOut != "" {
		t.Fatalf("repos = %d out %q err %q", code, out, errOut)
	}
	req := lastGitRequest(f)
	if req.method != http.MethodGet || req.path != "/api/git" || req.query.Get("workspace") != "/ws" {
		t.Fatalf("repos request = %s %s ?%v", req.method, req.path, req.query)
	}
	if !strings.Contains(out, "/repo") || !strings.Contains(out, "PATH") {
		t.Fatalf("repos out = %q", out)
	}

	code, out, _ = runGit(t, srv, "repos", "--workspace", "/ws", "--json")
	if code != 0 || !strings.Contains(out, `"roots"`) || !strings.Contains(out, `"path": "/repo"`) {
		t.Fatalf("repos --json = %d out %q, want the whole answer object", code, out)
	}
}

func TestGitReposTruncatedNotesAndPrintsTheFlag(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()
	f.truncated = true

	code, out, errOut := runGit(t, srv, "repos", "--workspace", "/ws")
	if code != 0 || !strings.Contains(out, "/repo") {
		t.Fatalf("repos = %d out %q", code, out)
	}
	if !strings.Contains(errOut, "note: the scan stopped at its time budget") {
		t.Fatalf("repos stderr = %q, want the truncated note", errOut)
	}

	code, out, _ = runGit(t, srv, "repos", "--workspace", "/ws", "--json")
	if code != 0 || !strings.Contains(out, `"truncated": true`) || !strings.Contains(out, `"roots"`) {
		t.Fatalf("repos --json = %d out %q, want the whole answer with truncated", code, out)
	}
}

func TestGitStatusResolvesWorkspaceRoot(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	// A workspace-only place's folder is its own root — no repos probe.
	code, out, errOut := runGit(t, srv, "status", "--workspace", "/repo")
	if code != 0 || errOut != "" {
		t.Fatalf("status = %d out %q err %q", code, out, errOut)
	}
	if len(f.requests) != 1 {
		t.Fatalf("requests = %d, want 1 (no repos probe for a workspace place)", len(f.requests))
	}
	req := lastGitRequest(f)
	if req.method != http.MethodGet || req.path != "/api/git/status" ||
		req.query.Get("workspace") != "/repo" || req.query.Get("root") != "/repo" {
		t.Fatalf("status request = %s %s ?%v", req.method, req.path, req.query)
	}
	for _, want := range []string{"branch: main", "upstream: origin/main", "ahead: 1", "staged: 1", "changed: 1", "untracked: 1", "a.txt", "??"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status out missing %q:\n%s", want, out)
		}
	}

	// --json prints the server's answer indented.
	code, out, _ = runGit(t, srv, "status", "--workspace", "/repo", "--json")
	if code != 0 || !strings.Contains(out, "\"branch\": \"main\"") || !strings.Contains(out, "\n  ") {
		t.Fatalf("status --json = %d out %q", code, out)
	}
}

func TestGitStatusDefaultsToTheCurrentDirectory(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	code, _, _ := runGit(t, srv, "status")
	if code != 0 {
		t.Fatalf("status = %d", code)
	}
	cwd, _ := os.Getwd()
	if got := lastGitRequest(f).query.Get("workspace"); got != cwd {
		t.Fatalf("workspace = %q, want cwd %q", got, cwd)
	}
}

func TestGitStatusProjectPlaceResolvesTheOnlyFolder(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	code, _, _ := runGit(t, srv, "status", "--project", "proj_1")
	if code != 0 {
		t.Fatalf("status = %d", code)
	}
	if len(f.requests) != 2 {
		t.Fatalf("requests = %d, want repos probe + status", len(f.requests))
	}
	probe, status := f.requests[0], f.requests[1]
	if probe.method != http.MethodGet || probe.path != "/api/git" || probe.query.Get("projectId") != "proj_1" {
		t.Fatalf("probe = %s %s ?%v", probe.method, probe.path, probe.query)
	}
	if status.path != "/api/git/status" || status.query.Get("projectId") != "proj_1" || status.query.Get("root") != "/repo" {
		t.Fatalf("status = %s %s ?%v", status.method, status.path, status.query)
	}
}

func TestGitAmbiguousPlaceNeedsRoot(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()
	f.roots = `[{"path":"/one","available":true},{"path":"/two","available":true}]`

	code, _, errOut := runGit(t, srv, "status", "--project", "proj_1")
	if code != 2 || !strings.Contains(errOut, "--root") || !strings.Contains(errOut, "/one") {
		t.Fatalf("ambiguous = %d err %q", code, errOut)
	}
	if len(f.requests) != 1 || f.requests[0].path != "/api/git" {
		t.Fatalf("requests = %+v, want only the repos probe", f.requests)
	}

	// An explicit --root skips the probe entirely.
	code, _, _ = runGit(t, srv, "status", "--project", "proj_1", "--root", "/two")
	if code != 0 || lastGitRequest(f).query.Get("root") != "/two" {
		t.Fatalf("explicit root = %d query %v", code, lastGitRequest(f).query)
	}
}

func TestGitDiffSendsPathAndStaged(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	code, out, _ := runGit(t, srv, "diff", "--workspace", "/repo", "--path", "a.txt", "--staged")
	if code != 0 {
		t.Fatalf("diff = %d", code)
	}
	req := lastGitRequest(f)
	if req.method != http.MethodGet || req.path != "/api/git/diff" ||
		req.query.Get("root") != "/repo" || req.query.Get("path") != "a.txt" || req.query.Get("staged") != "1" {
		t.Fatalf("diff request = %s %s ?%v", req.method, req.path, req.query)
	}
	if !strings.Contains(out, "old") || !strings.Contains(out, "new") || !strings.Contains(out, "staged: index") {
		t.Fatalf("diff out = %q", out)
	}
}

func TestGitStageUnstageDiscardBodies(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	code, _, _ := runGit(t, srv, "stage", "--workspace", "/repo", "--path", "a.txt", "--path", "b.txt")
	if code != 0 {
		t.Fatalf("stage = %d", code)
	}
	req := lastGitRequest(f)
	if req.method != http.MethodPost || req.path != "/api/git/stage" || req.body != `{"root":"/repo","paths":["a.txt","b.txt"],"all":false}` {
		t.Fatalf("stage request = %s %s body %s", req.method, req.path, req.body)
	}

	code, _, _ = runGit(t, srv, "unstage", "--workspace", "/repo", "--all")
	if code != 0 {
		t.Fatalf("unstage = %d", code)
	}
	req = lastGitRequest(f)
	if req.path != "/api/git/unstage" || req.body != `{"root":"/repo","all":true}` {
		t.Fatalf("unstage request = %s body %s", req.path, req.body)
	}

	code, _, _ = runGit(t, srv, "discard", "--workspace", "/repo", "--path", "c.txt", "--untracked", "--yes")
	if code != 0 {
		t.Fatalf("discard = %d", code)
	}
	req = lastGitRequest(f)
	if req.path != "/api/git/discard" || req.body != `{"root":"/repo","paths":["c.txt"],"untracked":true}` {
		t.Fatalf("discard request = %s body %s", req.path, req.body)
	}
}

func TestGitStageFlagConflicts(t *testing.T) {
	srv, _ := newGitFakeServer(t)
	defer srv.Close()
	for _, args := range [][]string{
		{"stage", "--workspace", "/repo"},
		{"stage", "--workspace", "/repo", "--all", "--path", "a.txt"},
		{"unstage", "--workspace", "/repo"},
		{"discard", "--workspace", "/repo", "--path", "a.txt"},
		{"discard", "--workspace", "/repo", "--yes"},
	} {
		if code, _, _ := runGit(t, srv, args...); code != 2 {
			t.Fatalf("%v = %d, want usage exit 2", args, code)
		}
	}
}

func TestGitDiscardWithoutYesSendsNothing(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	code, _, errOut := runGit(t, srv, "discard", "--workspace", "/repo", "--path", "a.txt")
	if code != 2 || !strings.Contains(errOut, "--yes") {
		t.Fatalf("discard = %d err %q", code, errOut)
	}
	for _, req := range f.requests {
		if req.path == "/api/git/discard" {
			t.Fatalf("discard without --yes sent %s %s", req.method, req.path)
		}
	}
}

func TestGitCommitWithMessageSkipsGeneration(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	code, out, _ := runGit(t, srv, "commit", "--workspace", "/repo", "-m", "second")
	if code != 0 {
		t.Fatalf("commit = %d", code)
	}
	if len(f.requests) != 1 || lastGitRequest(f).path != "/api/git/commit" {
		t.Fatalf("requests = %+v, want only /git/commit", f.requests)
	}
	if body := lastGitRequest(f).body; body != `{"root":"/repo","message":"second"}` {
		t.Fatalf("commit body = %s", body)
	}
	if !strings.Contains(out, "commit abc1234 second") || !strings.Contains(out, "branch: main") {
		t.Fatalf("commit out = %q", out)
	}
}

func TestGitCommitGeneratesThenCommits(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	code, out, _ := runGit(t, srv, "commit", "--workspace", "/repo")
	if code != 0 {
		t.Fatalf("commit = %d", code)
	}
	if len(f.requests) != 2 || f.requests[0].path != "/api/git/message" || f.requests[1].path != "/api/git/commit" {
		t.Fatalf("requests = %+v, want message then commit", f.requests)
	}
	if f.requests[1].body != `{"root":"/repo","message":"second commit"}` {
		t.Fatalf("commit body = %s", f.requests[1].body)
	}
	if !strings.Contains(out, "second commit") {
		t.Fatalf("commit out = %q, want the generated message printed", out)
	}
}

func TestGitCommitMessageFailureSendsNoCommit(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()
	f.messageCode = 500

	code, _, errOut := runGit(t, srv, "commit", "--workspace", "/repo")
	if code != 1 || !strings.Contains(errOut, "the utility model is not assigned") {
		t.Fatalf("commit = %d err %q", code, errOut)
	}
	for _, req := range f.requests {
		if req.path == "/api/git/commit" {
			t.Fatalf("a failed /message still sent %s %s", req.method, req.path)
		}
	}
}

func TestGitPullPushAndMessage(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()

	code, out, _ := runGit(t, srv, "pull", "--workspace", "/repo")
	if code != 0 || !strings.Contains(out, "pull: branch main") || !strings.Contains(out, "upstream origin/main") {
		t.Fatalf("pull = %d out %q", code, out)
	}
	if req := lastGitRequest(f); req.method != http.MethodPost || req.path != "/api/git/pull" || req.body != `{"root":"/repo"}` {
		t.Fatalf("pull request = %s %s %s", req.method, req.path, req.body)
	}

	code, out, _ = runGit(t, srv, "push", "--workspace", "/repo")
	if code != 0 || !strings.Contains(out, "push: branch main") {
		t.Fatalf("push = %d out %q", code, out)
	}
	if req := lastGitRequest(f); req.path != "/api/git/push" {
		t.Fatalf("push request = %s", req.path)
	}

	code, out, _ = runGit(t, srv, "message", "--workspace", "/repo")
	if code != 0 || out != "second commit\n" {
		t.Fatalf("message = %d out %q", code, out)
	}
	if req := lastGitRequest(f); req.path != "/api/git/message" {
		t.Fatalf("message request = %s", req.path)
	}

	code, out, _ = runGit(t, srv, "message", "--workspace", "/repo", "--json")
	if code != 0 || !strings.Contains(out, `"message": "second commit"`) {
		t.Fatalf("message --json = %d out %q", code, out)
	}
}

func TestGitServerProblemDetailReachesStderr(t *testing.T) {
	srv, f := newGitFakeServer(t)
	defer srv.Close()
	f.commitCode = 409

	code, _, errOut := runGit(t, srv, "commit", "--workspace", "/repo", "-m", "x")
	if code != 1 || !strings.Contains(errOut, "nothing staged to commit") {
		t.Fatalf("commit = %d err %q, want the problem detail", code, errOut)
	}
}
