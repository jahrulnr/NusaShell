package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func runSkill(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	args = append(args, "--addr", strings.TrimPrefix(srv.URL, "http://"))
	var out, errb bytes.Buffer
	code := Skill(args, &out, &errb)
	return code, out.String(), errb.String()
}

type skillFakeServer struct {
	t       *testing.T
	method  string
	path    string
	query   string
	body    map[string]string
	fail406 bool
}

func (f *skillFakeServer) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		_, _ = io.WriteString(w, `{"required":false}`)
		return
	}
	f.method, f.path, f.query = r.Method, r.URL.Path, r.URL.RawQuery
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &f.body)
	}
	writeJSON := func(status int, raw string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, raw)
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/skills":
		writeJSON(200, `{"data":[{"name":"release-notes","description":"Use when writing release notes","source":"nusashell","path":"/x/SKILL.md","digest":"digest-1","level":"agent","tracked":true,"pending":1,"pendingStale":0},{"name":"coding-workflow","source":"builtin","digest":"digest-2","level":"","pending":0}],"diagnostics":[],"pending":1,"pendingStale":0}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/skills/release-notes/level":
		if f.body["digest"] == "stale" {
			writeJSON(409, `{"detail":"the skill file changed since you read it"}`)
			return
		}
		w.WriteHeader(204)
	case r.Method == http.MethodDelete && r.URL.Path == "/api/skills/release-notes":
		w.WriteHeader(204)
	case r.Method == http.MethodGet && r.URL.Path == "/api/skill-proposals":
		writeJSON(200, `{"data":[{"id":"sprop_one","op":"create","name":"release-notes","open":true,"staleCause":""}]}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/skill-proposals/sprop_one":
		writeJSON(200, `{"id":"sprop_one","op":"create","name":"release-notes","description":"Use when writing release notes","file":"---\nname: release-notes\n---\n\nbody\n","digest":"digest-1","open":true}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/skill-proposals/sprop_one/decide":
		w.WriteHeader(204)
	default:
		writeJSON(404, `{"detail":"no such skill proposal"}`)
	}
}

func newSkillFakeServer(t *testing.T) (*httptest.Server, *skillFakeServer) {
	t.Helper()
	f := &skillFakeServer{t: t}
	return httptest.NewServer(http.HandlerFunc(f.serve)), f
}

func TestSkillListShowLevelAndDelete(t *testing.T) {
	srv, f := newSkillFakeServer(t)
	defer srv.Close()

	code, out, errOut := runSkill(t, srv, "list")
	if code != 0 || !strings.Contains(out, "release-notes") || !strings.Contains(out, "agent") || !strings.Contains(out, "coding-workflow") || errOut != "" {
		t.Fatalf("list = %d out %q err %q", code, out, errOut)
	}
	code, out, _ = runSkill(t, srv, "show", "release-notes")
	if code != 0 || !strings.Contains(out, `"digest": "digest-1"`) || !strings.Contains(out, `"pending": 1`) {
		t.Fatalf("show = %d out %q", code, out)
	}
	code, out, errOut = runSkill(t, srv, "show", "missing")
	if code != 1 || out != "" || !strings.Contains(errOut, `no such skill "missing"`) {
		t.Fatalf("missing show = %d out %q err %q, want exit 1 without a row", code, out, errOut)
	}

	code, out, errOut = runSkill(t, srv, "level", "release-notes", "user", "--digest", "digest-1", "--workspace", "/ws")
	if code != 0 || out != "skill release-notes level set to user\n" || errOut != "" {
		t.Fatalf("level = %d out %q err %q", code, out, errOut)
	}
	if f.method != http.MethodPost || f.path != "/api/skills/release-notes/level" || f.body["level"] != "user" || f.body["digest"] != "digest-1" || !strings.Contains(f.query, "workspace=%2Fws") {
		t.Fatalf("level request = %s %s ?%s body %v", f.method, f.path, f.query, f.body)
	}
	code, out, _ = runSkill(t, srv, "delete", "release-notes", "--digest", "digest-1")
	if code != 0 || out != "skill release-notes deleted\n" || f.method != http.MethodDelete || f.body["digest"] != "digest-1" {
		t.Fatalf("delete = %d out %q request %s %v", code, out, f.method, f.body)
	}
}

func TestSkillProposalCommands(t *testing.T) {
	srv, f := newSkillFakeServer(t)
	defer srv.Close()

	code, out, _ := runSkill(t, srv, "proposal", "list")
	if code != 0 || !strings.Contains(out, "sprop_one") || !strings.Contains(out, "create") || !strings.Contains(out, "true") {
		t.Fatalf("proposal list = %d out %q", code, out)
	}
	code, out, _ = runSkill(t, srv, "proposal", "show", "sprop_one")
	if code != 0 || !strings.Contains(out, "digest: digest-1") || !strings.Contains(out, "name: release-notes") || !strings.Contains(out, "body\n") {
		t.Fatalf("proposal show = %d out %q", code, out)
	}
	code, out, _ = runSkill(t, srv, "proposal", "accept", "sprop_one", "--digest", "digest-1", "--level", "user")
	if code != 0 || out != "proposal sprop_one accepted\n" || f.body["action"] != "accept" || f.body["digest"] != "digest-1" || f.body["level"] != "user" {
		t.Fatalf("accept = %d out %q body %v", code, out, f.body)
	}
	code, out, _ = runSkill(t, srv, "proposal", "dismiss", "sprop_one", "--reason", "not useful")
	if code != 0 || out != "proposal sprop_one dismissed\n" || f.body["action"] != "dismiss" || f.body["reason"] != "not useful" {
		t.Fatalf("dismiss = %d out %q body %v", code, out, f.body)
	}
}

func TestSkillUsageAndServerFailuresKeepExitCodes(t *testing.T) {
	srv, _ := newSkillFakeServer(t)
	defer srv.Close()
	for _, args := range [][]string{
		{"frobnicate"},
		{"level", "release-notes", "owner", "--digest", "d"},
		{"level", "release-notes", "user"},
		{"delete", "release-notes"},
		{"proposal", "accept", "sprop_one"},
		{"proposal", "accept", "sprop_one", "--digest", "d", "--level", "owner"},
		{"proposal", "dismiss", "sprop_one"},
	} {
		if code, _, _ := runSkill(t, srv, args...); code != 2 {
			t.Fatalf("%v = %d, want usage exit 2", args, code)
		}
	}
	code, _, errOut := runSkill(t, srv, "level", "release-notes", "user", "--digest", "stale")
	if code != 1 || !strings.Contains(errOut, "the skill file changed since you read it") {
		t.Fatalf("server failure = %d err %q, want the public detail", code, errOut)
	}
}
