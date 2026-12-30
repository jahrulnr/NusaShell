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
	method string
	path   string
	query  string
	// got records every request line so a test can see the whole exchange,
	// not only the last call.
	got  []string
	body map[string]string
}

func (f *skillFakeServer) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/auth/status" {
		_, _ = io.WriteString(w, `{"required":false}`)
		return
	}
	f.method, f.path, f.query = r.Method, r.URL.Path, r.URL.RawQuery
	f.got = append(f.got, r.Method+" "+r.URL.RequestURI())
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
		writeJSON(200, `{"data":[{"name":"release-notes","description":"Use when writing release notes","source":"nusashell","group":"learned","path":"/x/SKILL.md","digest":"digest-1"},{"name":"coding-workflow","description":"d","source":"builtin","group":"builtin","path":"","digest":""}],"total":2,"catalog":2,"counts":{"learned":1,"builtin":1},"offset":0,"limit":200,"diagnostics":[],"learned":{"dir":"/store/skills","count":1}}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/skills/release-notes":
		writeJSON(200, `{"data":{"name":"release-notes","description":"Use when writing release notes","source":"nusashell","digest":"digest-1","body":"## Steps\n","frontmatter":[],"tree":[]}}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/skills/a":
		writeJSON(200, `{"data":{"name":"a","description":"d","source":"nusashell","digest":"digest-a","body":"","frontmatter":[],"tree":[]}}`)
	case r.Method == http.MethodDelete && r.URL.Path == "/api/skills/release-notes":
		if f.body["digest"] == "stale" {
			writeJSON(409, `{"detail":"the skill moved since you read it — reload it and retry the delete"}`)
			return
		}
		w.WriteHeader(204)
	default:
		writeJSON(404, `{"detail":"no such skill"}`)
	}
}

func newSkillFakeServer(t *testing.T) (*httptest.Server, *skillFakeServer) {
	t.Helper()
	f := &skillFakeServer{}
	return httptest.NewServer(http.HandlerFunc(f.serve)), f
}

func TestSkillListShowReadAndDelete(t *testing.T) {
	srv, f := newSkillFakeServer(t)
	defer srv.Close()

	code, out, errOut := runSkill(t, srv, "list")
	if code != 0 || !strings.Contains(out, "release-notes") || !strings.Contains(out, "nusashell") || !strings.Contains(out, "coding-workflow") || !strings.Contains(out, "learned skills: 1 in /store/skills") || errOut != "" {
		t.Fatalf("list = %d out %q err %q", code, out, errOut)
	}

	code, out, errOut = runSkill(t, srv, "show", "release-notes")
	if code != 0 || !strings.Contains(out, `"digest": "digest-1"`) || !strings.Contains(out, `"body": "## Steps\n"`) || errOut != "" {
		t.Fatalf("show = %d out %q err %q", code, out, errOut)
	}
	if len(f.got) != 2 || f.got[1] != "GET /api/skills/release-notes" {
		t.Fatalf("show requests = %v, want one detail read", f.got)
	}
	code, out, errOut = runSkill(t, srv, "show", "missing")
	if code != 1 || out != "" || !strings.Contains(errOut, "no such skill") {
		t.Fatalf("missing show = %d out %q err %q, want exit 1", code, out, errOut)
	}

	code, out, errOut = runSkill(t, srv, "read", "release-notes")
	if code != 0 || out != "## Steps\n" || errOut != "" {
		t.Fatalf("read = %d out %q err %q", code, out, errOut)
	}

	code, out, errOut = runSkill(t, srv, "delete", "release-notes", "--digest", "digest-1", "--workspace", "/ws")
	if code != 0 || out != "skill release-notes deleted\n" || errOut != "" {
		t.Fatalf("delete = %d out %q err %q", code, out, errOut)
	}
	if f.method != http.MethodDelete || f.path != "/api/skills/release-notes" || f.body["digest"] != "digest-1" || !strings.Contains(f.query, "workspace=%2Fws") {
		t.Fatalf("delete request = %s %s ?%s body %v", f.method, f.path, f.query, f.body)
	}
}

func TestSkillUsageAndServerFailuresKeepExitCodes(t *testing.T) {
	srv, _ := newSkillFakeServer(t)
	defer srv.Close()
	for _, args := range [][]string{
		{"frobnicate"},
		{"level", "release-notes", "user"},
		{"change", "list"},
		{"delete", "release-notes"},
		{"show"},
		{"read"},
	} {
		if code, _, _ := runSkill(t, srv, args...); code != 2 {
			t.Fatalf("%v = %d, want usage exit 2", args, code)
		}
	}
	code, _, errOut := runSkill(t, srv, "delete", "release-notes", "--digest", "stale")
	if code != 1 || !strings.Contains(errOut, "the skill moved since you read it") {
		t.Fatalf("server failure = %d err %q, want the public detail", code, errOut)
	}
}
