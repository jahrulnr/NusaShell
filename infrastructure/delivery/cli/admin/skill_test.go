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
	t      *testing.T
	method string
	path   string
	query  string
	body   map[string]string
	// budget is the raw budget object the skills stub answers; empty means
	// the stub's default, a set budget.
	budget string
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
		budget := f.budget
		if budget == "" {
			budget = `{"limit":4096,"used":120,"remaining":3976}`
		}
		writeJSON(200, `{"data":[{"name":"release-notes","description":"Use when writing release notes","source":"nusashell","path":"/x/SKILL.md","digest":"digest-1","level":"agent","tracked":true},{"name":"coding-workflow","source":"builtin","digest":"digest-2","level":""}],"diagnostics":[],"budget":`+budget+`}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/skills/release-notes/level":
		if f.body["digest"] == "stale" {
			writeJSON(409, `{"detail":"the skill file changed since you read it"}`)
			return
		}
		w.WriteHeader(204)
	case r.Method == http.MethodDelete && r.URL.Path == "/api/skills/release-notes":
		w.WriteHeader(204)
	case r.Method == http.MethodGet && r.URL.Path == "/api/skill-changes":
		writeJSON(200, `{"data":[{"id":"sprop_one","op":"create","skill":"release-notes","status":"applied","appliedAt":"2026-12-09T10:00:00Z","revertedAt":null,"revertable":true,"revertBlock":""},{"id":"sprop_two","op":"patch","skill":"deploy-day","status":"applied","appliedAt":"2026-12-09T09:00:00Z","revertedAt":null,"revertable":false,"revertBlock":"the skill changed since this change was applied"}]}`)
	case r.Method == http.MethodGet && r.URL.Path == "/api/skill-changes/sprop_one":
		writeJSON(200, `{"id":"sprop_one","op":"create","skill":"release-notes","status":"applied","reason":"the owner described it","file":"---\nname: release-notes\n---\n\nbody\n","previousFile":""}`)
	case r.Method == http.MethodPost && r.URL.Path == "/api/skill-changes/sprop_one/revert":
		w.WriteHeader(204)
	default:
		writeJSON(404, `{"detail":"no such skill change"}`)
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
	if code != 0 || !strings.Contains(out, `"digest": "digest-1"`) || strings.Contains(out, "pending") {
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

func TestSkillListPrintsTheCatalogBudget(t *testing.T) {
	srv, f := newSkillFakeServer(t)
	defer srv.Close()

	code, out, errOut := runSkill(t, srv, "list")
	if code != 0 || !strings.Contains(out, "catalog: 120 of 4096 bytes used, 3976 left\n") || errOut != "" {
		t.Fatalf("list = %d out %q err %q, want the catalog budget line", code, out, errOut)
	}
	f.budget = `{"limit":0,"used":0,"remaining":0}`
	code, out, errOut = runSkill(t, srv, "list")
	if code != 0 || !strings.Contains(out, "catalog budget: none set (skills.catalog_max_bytes), so the loop cannot learn a skill\n") || errOut != "" {
		t.Fatalf("list = %d out %q err %q, want the none-set sentence", code, out, errOut)
	}
}

func TestSkillChangeCommands(t *testing.T) {
	srv, f := newSkillFakeServer(t)
	defer srv.Close()

	code, out, _ := runSkill(t, srv, "change", "list", "--limit", "5")
	if code != 0 || !strings.Contains(out, "sprop_one") || !strings.Contains(out, "applied") || !strings.Contains(out, "yes") ||
		!strings.Contains(out, "the skill changed since this change was applied") || f.query != "limit=5" {
		t.Fatalf("change list = %d out %q query %q", code, out, f.query)
	}
	code, out, _ = runSkill(t, srv, "change", "show", "sprop_one")
	if code != 0 || !strings.Contains(out, "skill: release-notes") || !strings.Contains(out, "status: applied") || !strings.Contains(out, "body\n") {
		t.Fatalf("change show = %d out %q", code, out)
	}
	code, out, _ = runSkill(t, srv, "change", "revert", "sprop_one", "--reason", "wrong steps")
	if code != 0 || out != "change sprop_one reverted\n" || f.method != http.MethodPost || f.path != "/api/skill-changes/sprop_one/revert" || f.body["reason"] != "wrong steps" {
		t.Fatalf("revert = %d out %q request %s %s %v", code, out, f.method, f.path, f.body)
	}
	code, _, errOut := runSkill(t, srv, "change", "revert", "sprop_missing")
	if code != 1 || !strings.Contains(errOut, "no such skill change") {
		t.Fatalf("a missing change = %d err %q, want exit 1", code, errOut)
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
		{"proposal", "list"},
		{"change"},
		{"change", "accept", "sprop_one"},
		{"change", "revert"},
		{"change", "show"},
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
