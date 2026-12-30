package skill

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// fakeCatalog is the Skills port double: a fixed catalog, one body per
// name, and a fixed diagnostic list.
type fakeCatalog struct {
	skills      []drepo.Skill
	bodies      map[string]string
	diagnostics []string
}

func (f fakeCatalog) List(context.Context, string) (drepo.SkillCatalog, error) {
	return drepo.SkillCatalog{Skills: f.skills, Diagnostics: f.diagnostics}, nil
}

func (f fakeCatalog) Read(_ context.Context, _, name string) (drepo.Skill, string, error) {
	for _, s := range f.skills {
		if s.Name == name {
			return s, f.bodies[name], nil
		}
	}
	return drepo.Skill{}, "", apperror.NewNotFoundError("skill "+name, nil)
}

// fakeLearned is the LearnedSkills port double: a real directory for Dir
// and count, recorded calls for Delete and Reset.
type fakeLearned struct {
	dir      string
	deleted  []drepo.Skill
	resetN   int
	deleteFn func(drepo.Skill, string) error
}

func (f *fakeLearned) Dir() string { return f.dir }

func (f *fakeLearned) Delete(_ context.Context, skill drepo.Skill, digest string) error {
	if f.deleteFn != nil {
		return f.deleteFn(skill, digest)
	}
	f.deleted = append(f.deleted, skill)
	return nil
}

func (f *fakeLearned) Reset(context.Context) (int, error) { return f.resetN, nil }

func (f *fakeLearned) Count(context.Context) (int, error) {
	entries, err := os.ReadDir(f.dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			n++
		}
	}
	return n, nil
}

// fakeResources is the SkillResources port double: a fixed tree and a
// fixed file map.
type fakeResources struct {
	tree  drepo.SkillResourceList
	files map[string]string
}

func (f fakeResources) ReadResource(_ context.Context, _, _, path string) (string, error) {
	if text, ok := f.files[path]; ok {
		return text, nil
	}
	return "", apperror.NewNotFoundError("skill file "+path, nil)
}

func (f fakeResources) ListResources(context.Context, string, string) (drepo.SkillResourceList, error) {
	return f.tree, nil
}

func testSkill(name, source, digest string) drepo.Skill {
	return drepo.Skill{
		Name:        name,
		Description: "does " + name,
		Path:        "/skills/" + name + "/SKILL.md",
		Source:      source,
		Digest:      digest,
	}
}

// serve mounts Register on a throwaway engine and answers one request.
func serve(t *testing.T, d Deps, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	Register(r.Group("/api"), d)
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not an object: %v (%s)", err, rec.Body)
	}
	return body
}

// learnedDirFixture is a real directory with two visible folders and one
// hidden one, so learned.count answers 2.
func learnedDirFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"alpha", "beta", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func fullDeps(t *testing.T) (Deps, *fakeLearned) {
	t.Helper()
	learned := &fakeLearned{dir: learnedDirFixture(t), resetN: 3}
	return Deps{
		Catalog: fakeCatalog{
			skills: []drepo.Skill{
				testSkill("zed", "nusashell", "dg-zed"),
				testSkill("alpha", "nusashell", "dg-alpha"),
				testSkill("builtin-one", "builtin", "dg-builtin"),
				testSkill("owner-one", "global", "dg-owner"),
			},
			diagnostics: []string{"/skills/bad/SKILL.md: invalid frontmatter"},
			bodies: map[string]string{
				"alpha":       "---\nname: alpha\n---\n\nalpha body\n",
				"builtin-one": "builtin body\n",
			},
		},
		Learned: learned,
		Resources: fakeResources{
			tree: drepo.SkillResourceList{Resources: []drepo.SkillResource{
				{Path: "references/guide.md", Kind: drepo.SkillResourceFile, Preview: drepo.SkillPreviewMarkdown},
				{Path: "assets/logo.png", Kind: drepo.SkillResourceFile, Preview: drepo.SkillPreviewBinary},
				{Path: "refs", Kind: drepo.SkillResourceDir},
			}},
			files: map[string]string{"references/guide.md": "# guide\n"},
		},
	}, learned
}

// GET /api/skills answers the page contract: rows in group-then-name
// order, the filtered and catalog counts, diagnostics, and the learned
// root's report.
func TestListSkillsPage(t *testing.T) {
	d, learned := fullDeps(t)
	rec := serve(t, d, "GET", "/api/skills", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", rec.Code, rec.Body)
	}
	body := decode(t, rec)
	for _, key := range []string{"data", "total", "catalog", "counts", "offset", "limit", "diagnostics", "learned"} {
		if _, ok := body[key]; !ok {
			t.Fatalf("page missing %q: %v", key, body)
		}
	}
	rows, _ := body["data"].([]any)
	if len(rows) != 4 {
		t.Fatalf("rows = %v, want 4", rows)
	}
	// learned group first, then owner, then builtin; name inside a group.
	first := rows[0].(map[string]any)
	if first["name"] != "alpha" || first["group"] != "learned" || first["source"] != "nusashell" {
		t.Fatalf("first row = %v, want learned alpha", first)
	}
	if first["digest"] != "dg-alpha" || first["path"] != "/skills/alpha/SKILL.md" {
		t.Fatalf("row missing wire fields: %v", first)
	}
	if body["total"].(float64) != 4 || body["catalog"].(float64) != 4 {
		t.Fatalf("total/catalog = %v/%v, want 4/4", body["total"], body["catalog"])
	}
	counts := body["counts"].(map[string]any)
	if counts["learned"].(float64) != 2 || counts["builtin"].(float64) != 1 || counts["owner"].(float64) != 1 {
		t.Fatalf("counts = %v", counts)
	}
	diags := body["diagnostics"].([]any)
	if len(diags) != 1 {
		t.Fatalf("diagnostics = %v", diags)
	}
	learnedBlock := body["learned"].(map[string]any)
	if learnedBlock["dir"] != learned.dir || learnedBlock["count"].(float64) != 2 {
		t.Fatalf("learned = %v, want dir %s count 2", learnedBlock, learned.dir)
	}
}

// ?q filters name, description, and path as one case-insensitive
// substring; ?group keeps the listed display groups; paging slices the
// matched rows.
func TestListSkillsFiltersAndPaging(t *testing.T) {
	d, _ := fullDeps(t)

	rec := serve(t, d, "GET", "/api/skills?q=DOES+zed", "")
	body := decode(t, rec)
	rows := body["data"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["name"] != "zed" {
		t.Fatalf("q filter rows = %v, want zed", rows)
	}
	if body["total"].(float64) != 1 {
		t.Fatalf("filtered total = %v, want 1", body["total"])
	}
	// counts describe the text-matched rows, not the group filter.
	counts := body["counts"].(map[string]any)
	if counts["learned"].(float64) != 1 {
		t.Fatalf("counts after q = %v, want learned 1", counts)
	}

	rec = serve(t, d, "GET", "/api/skills?group=builtin,owner", "")
	body = decode(t, rec)
	rows = body["data"].([]any)
	if len(rows) != 2 || body["total"].(float64) != 2 {
		t.Fatalf("group filter rows = %v total %v, want 2", rows, body["total"])
	}
	// The catalog count ignores every filter.
	if body["catalog"].(float64) != 4 {
		t.Fatalf("catalog = %v under filters, want 4", body["catalog"])
	}

	rec = serve(t, d, "GET", "/api/skills?group=bogus", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad group = %d, want 400", rec.Code)
	}

	rec = serve(t, d, "GET", "/api/skills?limit=2&offset=1", "")
	body = decode(t, rec)
	rows = body["data"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["name"] != "zed" {
		t.Fatalf("page rows = %v, want zed+owner-one", rows)
	}
	if body["offset"].(float64) != 1 || body["limit"].(float64) != 2 {
		t.Fatalf("page window = %v/%v", body["offset"], body["limit"])
	}
}

// GET /api/skills/{name} answers the preview row: identity fields with
// the digest a delete sends back, the expanded body, the declared
// frontmatter, and the resolved tree.
func TestReadSkill(t *testing.T) {
	d, _ := fullDeps(t)
	rec := serve(t, d, "GET", "/api/skills/alpha", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("read = %d: %s", rec.Code, rec.Body)
	}
	data := decode(t, rec)["data"].(map[string]any)
	if data["name"] != "alpha" || data["digest"] != "dg-alpha" || data["source"] != "nusashell" {
		t.Fatalf("data = %v", data)
	}
	if data["body"] != "---\nname: alpha\n---\n\nalpha body\n" {
		t.Fatalf("body = %q", data["body"])
	}
	tree := data["tree"].([]any)
	if len(tree) != 3 {
		t.Fatalf("tree = %v", tree)
	}

	if rec := serve(t, d, "GET", "/api/skills/nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown skill = %d, want 404", rec.Code)
	}
}

// GET /api/skills/{name}/files/{path} serves a tree-listed text file;
// a path the tree does not list is 404 and a non-text node is 400.
func TestReadSkillFile(t *testing.T) {
	d, _ := fullDeps(t)
	rec := serve(t, d, "GET", "/api/skills/alpha/files/references/guide.md", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("file = %d: %s", rec.Code, rec.Body)
	}
	data := decode(t, rec)["data"].(map[string]any)
	if data["path"] != "references/guide.md" || data["content"] != "# guide\n" {
		t.Fatalf("file data = %v", data)
	}

	for path, want := range map[string]int{
		"/api/skills/alpha/files/references/missing.md": http.StatusNotFound,
		"/api/skills/alpha/files/assets/logo.png":       http.StatusBadRequest,
		"/api/skills/alpha/files/refs":                  http.StatusBadRequest,
		"/api/skills/alpha/files/../../etc/passwd":      http.StatusNotFound,
	} {
		if rec := serve(t, d, "GET", path, ""); rec.Code != want {
			t.Fatalf("%s = %d, want %d", path, rec.Code, want)
		}
	}
}

// DELETE /api/skills/{name} removes a learned skill by the digest the
// page showed: unknown name 404, another root's skill 400, a moved file
// 409, and a learned row 204.
func TestDeleteSkill(t *testing.T) {
	d, learned := fullDeps(t)

	rec := serve(t, d, "DELETE", "/api/skills/zed", `{"digest":"dg-zed"}`)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body)
	}
	if len(learned.deleted) != 1 || learned.deleted[0].Name != "zed" {
		t.Fatalf("learned.Delete calls = %+v", learned.deleted)
	}

	if rec := serve(t, d, "DELETE", "/api/skills/nope", `{"digest":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown = %d, want 404", rec.Code)
	}
	if rec := serve(t, d, "DELETE", "/api/skills/builtin-one", `{"digest":"dg-builtin"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("builtin = %d, want 400: %s", rec.Code, rec.Body)
	}
	if rec := serve(t, d, "DELETE", "/api/skills/alpha", `{"digest":"stale"}`); rec.Code != http.StatusConflict {
		t.Fatalf("stale digest = %d, want 409", rec.Code)
	}
	if rec := serve(t, d, "DELETE", "/api/skills/alpha", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing digest = %d, want 400", rec.Code)
	}
	if len(learned.deleted) != 1 {
		t.Fatalf("refused deletes reached the learned root: %+v", learned.deleted)
	}
}

// A learned name a workspace or global skill shadows answers as that
// root's row — the delete refuses it rather than removing bytes the page
// did not show.
func TestDeleteSkillShadowedNameRefuses(t *testing.T) {
	d, learned := fullDeps(t)
	// The catalog's effective row for "alpha" is the learned one; make a
	// variant where the same name resolves to the owner's file instead.
	d.Catalog = fakeCatalog{skills: []drepo.Skill{testSkill("alpha", "workspace", "dg-ws")}}
	rec := serve(t, d, "DELETE", "/api/skills/alpha", `{"digest":"dg-ws"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("shadowed delete = %d, want 400: %s", rec.Code, rec.Body)
	}
	if len(learned.deleted) != 0 {
		t.Fatal("a shadowed name reached the learned root")
	}
}

// DELETE /api/skills wipes the learned library and answers the count; an
// empty one answers 200 and 0.
func TestResetSkills(t *testing.T) {
	d, learned := fullDeps(t)
	rec := serve(t, d, "DELETE", "/api/skills", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reset = %d: %s", rec.Code, rec.Body)
	}
	if got := decode(t, rec)["removedSkills"].(float64); got != 3 {
		t.Fatalf("removedSkills = %v, want 3", got)
	}

	learned.resetN = 0
	rec = serve(t, d, "DELETE", "/api/skills", "")
	if rec.Code != http.StatusOK || decode(t, rec)["removedSkills"].(float64) != 0 {
		t.Fatalf("empty reset = %d %s, want 200 and 0", rec.Code, rec.Body)
	}
}

// The routes the skill loop owned are gone for good.
func TestRemovedSkillLoopRoutes404(t *testing.T) {
	d, _ := fullDeps(t)
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/skills/alpha/level"},
		{"GET", "/api/skill-changes"},
		{"GET", "/api/skill-changes/sprop_1"},
		{"POST", "/api/skill-changes/sprop_1/revert"},
		{"POST", "/api/skill-builds"},
		{"POST", "/api/skill-builds/bld_1/submit"},
	} {
		if rec := serve(t, d, tc.method, tc.path, `{}`); rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}
}

// Register is all-or-nothing on the surviving ports: a missing Learned or
// Resources leaves every route unmounted.
func TestRegisterRequiresEveryPort(t *testing.T) {
	d, _ := fullDeps(t)
	for name, mutate := range map[string]func(*Deps){
		"catalog":   func(d *Deps) { d.Catalog = nil },
		"learned":   func(d *Deps) { d.Learned = nil },
		"resources": func(d *Deps) { d.Resources = nil },
	} {
		partial := d
		mutate(&partial)
		if rec := serve(t, partial, "GET", "/api/skills", ""); rec.Code != http.StatusNotFound {
			t.Fatalf("without %s the list answered %d, want no route", name, rec.Code)
		}
		if rec := serve(t, partial, "DELETE", "/api/skills", ""); rec.Code != http.StatusNotFound {
			t.Fatalf("without %s the reset answered %d, want no route", name, rec.Code)
		}
	}
}
