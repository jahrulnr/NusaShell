package skill

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// The preview read goes through the same real wiring as the page: a real
// catalog over real files, real stores over the real migration.

func previewRouter(t *testing.T, home, nusashell, builtin string, plugins func(context.Context) ([]drepo.PluginSkillDir, error)) (*gin.Engine, *sql.DB) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "n.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	r := gin.New()
	catalog := reposkill.NewLocal(home, nusashell, builtin, plugins)
	Register(r.Group("/api"), Deps{
		Catalog:   catalog,
		Ownership: reposkill.NewOwnership(db),
		Proposals: reposkill.NewProposals(db),
		Decisions: reposkill.NewDecisions(db),
		Deletions: reposkill.NewDeletions(db, catalog),
		Resets:    reposkill.NewDeletionsAt(db, catalog, nusashell),
		Writer:    catalog,
		Resources: catalog,
		Budget:    func() int { return 32768 },
		Folders:   oneWorkspace{},
	})
	return r, db
}

func readSkillDoc(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("the read answered %d: %s", rec.Code, rec.Body)
	}
	var doc struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("the read is not JSON: %v — %s", err, rec.Body)
	}
	return doc.Data
}

func treePaths(t *testing.T, data map[string]any) map[string]map[string]any {
	t.Helper()
	tree, ok := data["tree"].([]any)
	if !ok {
		t.Fatalf("the read has no tree array: %v", data)
	}
	out := map[string]map[string]any{}
	for _, n := range tree {
		node := n.(map[string]any)
		out[node["path"].(string)] = node
	}
	return out
}

func TestReadSkillReturnsThePreviewShape(t *testing.T) {
	home := t.TempDir()
	nusashell := t.TempDir()
	builtin := t.TempDir()
	r, _ := previewRouter(t, home, nusashell, builtin, nil)

	// A learned skill with a manifest: SKILL.md plus supporting files in
	// the writable classes and one folder the owner added.
	dir := filepath.Join(nusashell, "release-notes")
	if err := os.MkdirAll(filepath.Join(dir, "references", "deep"), 0755); err != nil {
		t.Fatal(err)
	}
	skillMD := "---\nname: release-notes\ndescription: Use when writing release notes\nmetadata:\n  owner: jahrul\n  tags: [a, b]\nallowed-tools: Bash, Read\nnullable-key:\n---\n\n## Steps\n1. read the log\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skillMD), 0644); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"references/guide.md":       "# Guide\n\ntext\n",
		"references/deep/notes.txt": "plain notes\n",
		"scripts/run.sh":            "#!/bin/sh\necho hi\n",
		"templates/report.md":       "# Report\n",
		"notes/owner-file.txt":      "not a manifest class\n",
	}
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// A binary file and an oversize file: metadata rows only.
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "logo.png"), append([]byte{0x89, 'P', 'N', 'G', 0, 1, 2}, []byte(strings.Repeat("x", 64))...), 0644); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("a", 256<<10+1)
	if err := os.WriteFile(filepath.Join(dir, "assets", "big.txt"), []byte(big), 0644); err != nil {
		t.Fatal(err)
	}
	// A symlink escaping the skill directory is never listed.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escape.txt")); err != nil {
		t.Fatal(err)
	}

	data := readSkillDoc(t, get(t, r, "/api/skills/release-notes"))
	if data["name"] != "release-notes" || data["source"] != "nusashell" || data["level"] != "user" {
		t.Fatalf("identity fields wrong: %v", data)
	}
	if data["command"] != nil {
		t.Errorf("a directory skill must not claim command: %v", data["command"])
	}
	if !strings.Contains(data["body"].(string), "## Steps") || !strings.Contains(data["body"].(string), "name: release-notes") {
		t.Errorf("body is not the expanded source: %q", data["body"])
	}
	// Frontmatter: every declared key but name and description, values
	// rendered readable — nested as compact JSON, null as empty.
	fm, ok := data["frontmatter"].([]any)
	if !ok {
		t.Fatalf("frontmatter is not a list: %v", data["frontmatter"])
	}
	got := map[string]string{}
	for _, f := range fm {
		field := f.(map[string]any)
		got[field["key"].(string)] = field["value"].(string)
	}
	want := map[string]string{
		"metadata":      `{"owner":"jahrul","tags":["a","b"]}`,
		"allowed-tools": "Bash, Read",
		"nullable-key":  "",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("frontmatter[%q] = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("frontmatter carries %d keys, want %d: %v", len(got), len(want), got)
	}

	nodes := treePaths(t, data)
	for _, p := range []string{"SKILL.md", "references", "references/guide.md", "references/deep", "references/deep/notes.txt", "scripts", "scripts/run.sh", "templates", "templates/report.md", "notes", "notes/owner-file.txt", "assets", "assets/logo.png", "assets/big.txt"} {
		if _, ok := nodes[p]; !ok {
			t.Errorf("the tree lacks %q: %v", p, nodes)
		}
	}
	if _, ok := nodes["escape.txt"]; ok {
		t.Error("a symlink escaping the skill directory was listed")
	}
	if nodes["SKILL.md"]["kind"] != "file" || nodes["SKILL.md"]["preview"] != "markdown" {
		t.Errorf("SKILL.md node wrong: %v", nodes["SKILL.md"])
	}
	if nodes["references"]["kind"] != "dir" {
		t.Errorf("a directory must be kind dir: %v", nodes["references"])
	}
	if nodes["assets/logo.png"]["preview"] != "binary" {
		t.Errorf("logo.png preview = %v, want binary", nodes["assets/logo.png"]["preview"])
	}
	if nodes["assets/big.txt"]["preview"] != "oversize" {
		t.Errorf("big.txt preview = %v, want oversize", nodes["assets/big.txt"]["preview"])
	}
	if nodes["assets/big.txt"]["size"].(float64) != float64(len(big)) {
		t.Errorf("big.txt size = %v, want %d", nodes["assets/big.txt"]["size"], len(big))
	}
	if data["truncated"] != false {
		t.Errorf("truncated = %v on a small tree", data["truncated"])
	}
}

func TestReadSkillFileServesListedTextOnly(t *testing.T) {
	home := t.TempDir()
	nusashell := t.TempDir()
	r, _ := previewRouter(t, home, nusashell, t.TempDir(), nil)
	dir := filepath.Join(nusashell, "release-notes")
	writeSkillFile(t, nusashell, "release-notes", "Use when writing release notes", "## Steps")
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "references", "guide.md"), []byte("# Guide\n\nbody text\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "references", "blob.bin"), []byte{'a', 0, 'b'}, 0644); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("z", 256<<10+1)
	if err := os.WriteFile(filepath.Join(dir, "references", "big.txt"), []byte(big), 0644); err != nil {
		t.Fatal(err)
	}

	// A listed markdown file reads back whole.
	rec := get(t, r, "/api/skills/release-notes/files/references/guide.md")
	data := readSkillDoc(t, rec)
	if data["path"] != "references/guide.md" || data["content"] != "# Guide\n\nbody text\n" || data["truncated"] != false {
		t.Fatalf("the file read answered %v", data)
	}

	cases := []struct {
		name string
		path string
		code int
	}{
		{"binary", "/api/skills/release-notes/files/references/blob.bin", 400},
		{"oversize", "/api/skills/release-notes/files/references/big.txt", 400},
		{"a directory", "/api/skills/release-notes/files/references", 400},
		{"not in the tree", "/api/skills/release-notes/files/references/missing.md", 404},
		{"traversal", "/api/skills/release-notes/files/references/../../SKILL.md", 404},
		{"absolute", "/api/skills/release-notes/files//etc/passwd", 404},
	}
	for _, c := range cases {
		rec := get(t, r, c.path)
		if rec.Code != c.code {
			t.Errorf("%s: answered %d, want %d — %s", c.name, rec.Code, c.code, rec.Body)
		}
	}
	// An unknown skill is not found before any file is considered.
	if rec := get(t, r, "/api/skills/ghost/files/references/guide.md"); rec.Code != 404 {
		t.Errorf("a file of an unknown skill answered %d, want 404", rec.Code)
	}
}

func TestReadSkillTreeOfBuiltinAndCommandRows(t *testing.T) {
	home := t.TempDir()
	nusashell := t.TempDir()
	builtin := t.TempDir()

	// A builtin skill: a plain directory like any root's.
	bdir := filepath.Join(builtin, "coding-workflow")
	if err := os.MkdirAll(filepath.Join(bdir, "references"), 0755); err != nil {
		t.Fatal(err)
	}
	writeSkillFile(t, builtin, "coding-workflow", "Use when changing code", "## Steps")
	if err := os.WriteFile(filepath.Join(bdir, "references", "style.md"), []byte("# Style\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// A plugin command row: a file, not a directory — one tree node, and
	// command: true on the read.
	pluginDir := t.TempDir()
	cmdPath := filepath.Join(pluginDir, "deploy.md")
	if err := os.WriteFile(cmdPath, []byte("---\nname: deploy\ndescription: Ship the release\n---\n\nRun the deploy.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	plugins := func(context.Context) ([]drepo.PluginSkillDir, error) {
		return []drepo.PluginSkillDir{{Plugin: "demo", Dir: pluginDir, Commands: []string{cmdPath}}}, nil
	}
	r, _ := previewRouter(t, home, nusashell, builtin, plugins)

	data := readSkillDoc(t, get(t, r, "/api/skills/coding-workflow"))
	if data["source"] != "builtin" || data["level"] != "user" {
		t.Fatalf("builtin identity wrong: %v", data)
	}
	nodes := treePaths(t, data)
	// SKILL.md, the references dir, and its one file.
	if len(nodes) != 3 {
		t.Fatalf("the builtin tree has %d nodes, want 3: %v", len(nodes), nodes)
	}
	if _, ok := nodes["references/style.md"]; !ok {
		t.Errorf("the builtin tree lacks its supporting file: %v", nodes)
	}
	if _, ok := nodes["SKILL.md"]; !ok {
		t.Errorf("the builtin tree lacks SKILL.md: %v", nodes)
	}

	data = readSkillDoc(t, get(t, r, "/api/skills/demo:deploy"))
	if data["command"] != true {
		t.Fatalf("a plugin command row must say command: %v", data)
	}
	nodes = treePaths(t, data)
	if len(nodes) != 1 {
		t.Fatalf("a command row's tree must be exactly one file: %v", nodes)
	}
	for _, node := range nodes {
		if node["kind"] != "file" || node["path"] != "deploy.md" {
			t.Errorf("the command tree node is wrong: %v", node)
		}
	}
	// The command file's sub-read answers its served content.
	rec := get(t, r, "/api/skills/demo:deploy/files/deploy.md")
	fdata := readSkillDoc(t, rec)
	if !strings.Contains(fdata["content"].(string), "Run the deploy.") {
		t.Errorf("the command file read = %v", fdata)
	}
}

func TestReadSkillTreeFollowsTheResolvedSkill(t *testing.T) {
	home := t.TempDir()
	nusashell := t.TempDir()
	wsBase := t.TempDir()
	r, _ := skillsRouter(t, home, nusashell, t.TempDir())

	// The same name in the learned root and the workspace root: the
	// workspace root wins, so the tree must be the workspace file's.
	learned := filepath.Join(nusashell, "shared-skill")
	if err := os.MkdirAll(filepath.Join(learned, "references"), 0755); err != nil {
		t.Fatal(err)
	}
	writeSkillFile(t, nusashell, "shared-skill", "Use when learned", "## learned")
	if err := os.WriteFile(filepath.Join(learned, "references", "learned-only.md"), []byte("learned\n"), 0644); err != nil {
		t.Fatal(err)
	}
	wsSkill := filepath.Join(wsBase, ".agents", "skills")
	if err := os.MkdirAll(filepath.Join(wsSkill, "shared-skill", "scripts"), 0755); err != nil {
		t.Fatal(err)
	}
	writeSkillFile(t, wsSkill, "shared-skill", "Use when in this workspace", "## workspace")
	if err := os.WriteFile(filepath.Join(wsSkill, "shared-skill", "scripts", "ws-only.sh"), []byte("#!/bin/sh\n"), 0644); err != nil {
		t.Fatal(err)
	}

	data := readSkillDoc(t, get(t, r, "/api/skills/shared-skill?workspace="+wsBase))
	if data["source"] != "workspace" {
		t.Fatalf("the resolved skill is not the workspace one: %v", data["source"])
	}
	nodes := treePaths(t, data)
	if _, ok := nodes["scripts/ws-only.sh"]; !ok {
		t.Errorf("the tree is not the workspace skill's: %v", nodes)
	}
	if _, ok := nodes["references/learned-only.md"]; ok {
		t.Error("the shadowed learned skill's file leaked into the tree")
	}

	// Without the workspace the learned skill resolves and its own tree shows.
	data = readSkillDoc(t, get(t, r, "/api/skills/shared-skill"))
	if data["source"] != "nusashell" {
		t.Fatalf("without a workspace the learned skill must resolve: %v", data["source"])
	}
	nodes = treePaths(t, data)
	if _, ok := nodes["references/learned-only.md"]; !ok {
		t.Errorf("the learned tree lacks its file: %v", nodes)
	}
}
