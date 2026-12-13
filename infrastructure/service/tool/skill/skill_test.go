package skill

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	reposkill "github.com/jahrulnr/nusashell/infrastructure/repository/skill"
)

func TestBuiltinSupportFilesEmbedAndInstall(t *testing.T) {
	paths := []string{
		"skill-creator/SKILL.md",
		"skill-creator/agents/openai.yaml",
		"skill-creator/assets/skill-creator.png",
		"skill-creator/references/openai_yaml.md",
		"skill-creator/scripts/init_skill.py",
		"skill-creator/scripts/generate_openai_yaml.py",
		"skill-creator/scripts/quick_validate.py",
		"skill-creator/scripts/vendor/PyYAML-LICENSE",
		"skill-creator/scripts/vendor/yaml/__init__.py",
		"skill-creator/scripts/vendor/yaml/parser.py",
		"nusashell/SKILL.md",
		"coding-workflow/SKILL.md",
		"board/SKILL.md",
		"playrole/SKILL.md",
		"playrole/references/project/project-manager.md",
		"playrole/references/content/content-creator.md",
		"playrole/references/research/researcher.md",
		"playrole/references/business/business.md",
		"playrole/references/content/content-ops.md",
		"playrole/references/content/demo-tutorial.md",
		"playrole/references/general.md",
		"playrole/references/team.md",
		"playrole/references/engineering/README.md",
		"playrole/references/engineering/backend.md",
		"playrole/references/content/README.md",
		"mcp-creator/SKILL.md",
		"mcp-creator/references/languages.md",
		"mcp-creator/scripts/detect_runtimes.sh",
		"mcp-creator/scripts/smoke_mcp_stdio.py",
	}
	builtin := Builtins()
	installed := t.TempDir()
	if err := reposkill.InstallBuiltins(installed, builtin); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		want, err := fs.ReadFile(builtin, path)
		if err != nil {
			t.Fatalf("embedded %s: %v", path, err)
		}
		got, err := os.ReadFile(filepath.Join(installed, filepath.FromSlash(path)))
		if err != nil {
			t.Fatalf("installed %s: %v", path, err)
		}
		if string(got) != string(want) {
			t.Errorf("installed %s differs from embedded source", path)
		}
	}
	if err := fs.WalkDir(builtin, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case strings.Contains(path, "__pycache__"), strings.HasSuffix(path, ".pyc"):
			t.Errorf("Python bytecode must not be embedded: %s", path)
		case strings.HasPrefix(path, "skill-creator/scripts/vendor/yaml/") &&
			(strings.HasSuffix(path, ".so") || strings.HasSuffix(path, ".pyd")):
			t.Errorf("native PyYAML extension must not be embedded: %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestBuiltinCatalogAndReadThroughTools(t *testing.T) {
	builtin := t.TempDir()
	if err := reposkill.InstallBuiltins(builtin, Builtins()); err != nil {
		t.Fatal(err)
	}
	store := reposkill.NewLocal(t.TempDir(), "", builtin, nil)
	catalogTool, err := NewSkillsTool(store)
	if err != nil {
		t.Fatal(err)
	}
	if !catalogTool.Schema().CallableByAgent() || !catalogTool.Schema().CallableBySystem() {
		t.Fatal("catalog must be callable by both the agent and hydration")
	}
	result, err := catalogTool.Execute(t.Context(), entity.ToolCall{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var catalog drepo.SkillCatalog
	if err := json.Unmarshal([]byte(result.Text), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Skills) != 10 || len(catalog.Diagnostics) != 0 {
		t.Fatalf("builtins = %+v", catalog)
	}
	readTool, err := NewReadSkillTool(store)
	if err != nil {
		t.Fatal(err)
	}
	if !readTool.Schema().CallableByAgent() || readTool.Schema().CallableBySystem() {
		t.Fatal("read_skill must be agent-only")
	}
	for _, skill := range catalog.Skills {
		call, _ := entity.NewToolCall("read_1", "read_skill", `{"name":"`+skill.Name+`"}`, enum.TooltypeOrigin)
		result, err := readTool.Execute(t.Context(), call, nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(skill.Path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(result.Text, string(raw)) || !strings.Contains(result.Text, filepath.Dir(skill.Path)) {
			t.Fatalf("source incomplete: %q", result.Text)
		}
	}
}

func TestReadSkillBindsWorkspaceAndValidatesInput(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	root := filepath.Join(workspace, ".agents", "skills", "local")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte("---\nname: local\ndescription: Local only\n---\nworkspace body"), 0644); err != nil {
		t.Fatal(err)
	}
	tool, _ := NewReadSkillTool(reposkill.NewLocal(home, "", "", nil))
	ctx := dservice.WithWorkspaceDir(t.Context(), workspace)
	call, _ := entity.NewToolCall("read_1", "read_skill", `{"name":"local"}`, enum.TooltypeOrigin)
	res, err := tool.Execute(ctx, call, nil)
	if err != nil || !strings.Contains(res.Text, "workspace body") {
		t.Fatalf("bound read = %+v %v", res, err)
	}
	if _, err := tool.Execute(t.Context(), call, nil); err == nil {
		t.Fatal("workspace skill leaked into unbound context")
	}
	for _, raw := range []string{`{`, `{}`, `null`, `{"name":" "}`, `{"name":"missing"}`, `{"name":false}`} {
		bad, _ := entity.NewToolCall("read_2", "read_skill", raw, enum.TooltypeOrigin)
		if _, err := tool.Execute(ctx, bad, nil); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := tool.Execute(ctx, call, nil); err != context.Canceled {
		t.Fatalf("cancel = %v", err)
	}
	if _, err := NewSkillsTool(nil); err == nil {
		t.Fatal("nil discovery repository accepted")
	}
	if _, err := NewReadSkillTool(nil); err == nil {
		t.Fatal("nil read repository accepted")
	}
}

func TestPluginSkillColonNameWorksThroughTools(t *testing.T) {
	pluginRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(pluginRoot, "skills", "helper"), 0755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: helper\ndescription: Plugin helper\n---\n\nUse ${CLAUDE_PLUGIN_ROOT}/bin/help.\n"
	if err := os.WriteFile(filepath.Join(pluginRoot, "skills", "helper", "SKILL.md"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	store := reposkill.NewLocal(t.TempDir(), "", "", func(context.Context) ([]drepo.PluginSkillDir, error) {
		return []drepo.PluginSkillDir{{Plugin: "demo", Dir: filepath.Join(pluginRoot, "skills"), Vars: valueobject.PluginVars{Root: pluginRoot, Data: "/data"}}}, nil
	})
	catalogTool, _ := NewSkillsTool(store)
	catalogResult, err := catalogTool.Execute(t.Context(), entity.ToolCall{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(catalogResult.Text, `"name": "demo:helper"`) || !strings.Contains(catalogResult.Text, `"source": "plugin"`) {
		t.Fatalf("plugin catalog rendering = %s", catalogResult.Text)
	}
	readTool, _ := NewReadSkillTool(store)
	call, _ := entity.NewToolCall("read_plugin", "read_skill", `{"name":"demo:helper"}`, enum.TooltypeOrigin)
	result, err := readTool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "Skill: demo:helper") || !strings.Contains(result.Text, "Use "+pluginRoot+"/bin/help.") {
		t.Fatalf("plugin read result = %q", result.Text)
	}
}

func TestPluginCommandReadsThroughSkillTool(t *testing.T) {
	command := filepath.Join(t.TempDir(), "deploy.md")
	if err := os.WriteFile(command, []byte("Deploy with ${CLAUDE_PLUGIN_ROOT}.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	store := reposkill.NewLocal(t.TempDir(), "", "", func(context.Context) ([]drepo.PluginSkillDir, error) {
		return []drepo.PluginSkillDir{{Plugin: "demo", Commands: []string{command}, Vars: valueobject.PluginVars{Root: "/expanded/root"}}}, nil
	})
	tool, err := NewReadSkillTool(store)
	if err != nil {
		t.Fatal(err)
	}
	call, _ := entity.NewToolCall("read_cmd", "read_skill", `{"name":"demo:deploy"}`, enum.TooltypeOrigin)
	result, err := tool.Execute(t.Context(), call, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "This is the plugin command /demo:deploy.") || !strings.Contains(result.Text, "Deploy with /expanded/root.") {
		t.Fatalf("command through skill tool = %q", result.Text)
	}
}

// skillsDeltaEntry/skillsDeltaNotice mirror the delta notice's JSON
// contract — the shape the tests decode, independent of where the
// renderer lives.
type skillsDeltaEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Source      string `json:"source"`
}

type skillsDeltaNotice struct {
	Note    string             `json:"note"`
	Added   []skillsDeltaEntry `json:"added"`
	Changed []skillsDeltaEntry `json:"changed"`
	Removed []string           `json:"removed"`
}

// deltaFixture builds catalog JSON the way Execute renders it, and a
// SkillsTool for HydrationDelta calls.
func deltaFixture(t *testing.T) (*SkillsTool, func(...drepo.Skill) string) {
	t.Helper()
	catalogTool, err := NewSkillsTool(reposkill.NewLocal(t.TempDir(), "", "", nil))
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := catalogTool.(*SkillsTool)
	if !ok {
		t.Fatalf("NewSkillsTool returned %T, want *SkillsTool", catalogTool)
	}
	render := func(skills ...drepo.Skill) string {
		t.Helper()
		raw, err := json.MarshalIndent(drepo.SkillCatalog{Skills: skills}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	return tool, render
}

func deltaSkill(name, description, path, source, digest string) drepo.Skill {
	return drepo.Skill{Name: name, Description: description, Path: path, Source: source, Digest: digest}
}

// The delta record name is a name no callable tool owns.
func TestSkillsDeltaRecordName(t *testing.T) {
	tool, _ := deltaFixture(t)
	if got := tool.DeltaRecordName(); got != "skills_changed" {
		t.Fatalf("DeltaRecordName = %q, want skills_changed", got)
	}
}

// A catalog delta names what the model reads — added, changed, removed —
// sorted by name with all three lists always present, and compares only
// description, path, and source: a digest-only edit reports nothing.
func TestSkillsHydrationDeltaNoticesChanges(t *testing.T) {
	tool, render := deltaFixture(t)
	baseline := render(
		deltaSkill("alpha", "does alpha", "/skills/alpha/SKILL.md", "builtin", "d1"),
		deltaSkill("beta", "does beta", "/skills/beta/SKILL.md", "builtin", "d1"),
		deltaSkill("gamma", "does gamma", "/skills/gamma/SKILL.md", "plugin", "d1"),
	)
	current := render(
		deltaSkill("alpha", "does alpha v2", "/skills/alpha/SKILL.md", "builtin", "d2"), // description changed
		deltaSkill("beta", "does beta", "/skills/beta/SKILL.md", "builtin", "d9"),       // digest only — invisible
		deltaSkill("zed", "does zed", "/skills/zed/SKILL.md", "workspace", "d1"),        // added, sorts last
		deltaSkill("abc", "does abc", "/skills/abc/SKILL.md", "global", "d1"),           // added, sorts first
		// gamma removed
	)
	notice, changed, ok := tool.HydrationDelta(baseline, current)
	if !ok || !changed {
		t.Fatalf("delta = changed %v ok %v, want true/true", changed, ok)
	}
	var got skillsDeltaNotice
	if err := json.Unmarshal([]byte(notice), &got); err != nil {
		t.Fatal(err)
	}
	if got.Added == nil || got.Changed == nil || got.Removed == nil {
		t.Fatalf("lists must never be null: %+v", got)
	}
	if len(got.Added) != 2 || got.Added[0].Name != "abc" || got.Added[1].Name != "zed" {
		t.Fatalf("added = %+v, want abc+zed sorted by name", got.Added)
	}
	if got.Added[0].Description != "does abc" || got.Added[0].Path != "/skills/abc/SKILL.md" || got.Added[0].Source != "global" {
		t.Fatalf("added entry must carry current values: %+v", got.Added[0])
	}
	if len(got.Changed) != 1 || got.Changed[0].Name != "alpha" || got.Changed[0].Description != "does alpha v2" {
		t.Fatalf("changed = %+v, want alpha at its current values", got.Changed)
	}
	if len(got.Removed) != 1 || got.Removed[0] != "gamma" {
		t.Fatalf("removed = %v, want [gamma]", got.Removed)
	}
	if !strings.Contains(got.Note, "skills catalog") {
		t.Fatalf("note = %q", got.Note)
	}
}

// Identical readable fields — even across a digest change — report
// changed=false, and the rendered notice still carries all three lists so
// a revert can announce itself with empty ones.
func TestSkillsHydrationDeltaDigestOnlyAndRevert(t *testing.T) {
	tool, render := deltaFixture(t)
	baseline := render(
		deltaSkill("alpha", "does alpha", "/skills/alpha/SKILL.md", "builtin", "d1"),
		deltaSkill("beta", "does beta", "/skills/beta/SKILL.md", "builtin", "d1"),
	)
	redigested := render(
		deltaSkill("alpha", "does alpha", "/skills/alpha/SKILL.md", "builtin", "d7"),
		deltaSkill("beta", "does beta", "/skills/beta/SKILL.md", "builtin", "d8"),
	)
	notice, changed, ok := tool.HydrationDelta(baseline, redigested)
	if !ok || changed {
		t.Fatalf("digest-only delta = changed %v ok %v, want false/true", changed, ok)
	}
	var got skillsDeltaNotice
	if err := json.Unmarshal([]byte(notice), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Added) != 0 || len(got.Changed) != 0 || len(got.Removed) != 0 {
		t.Fatalf("digest-only notice = %+v, want empty lists", got)
	}
	if !strings.Contains(notice, `"added": []`) {
		t.Fatalf("empty lists must render as [], not null:\n%s", notice)
	}
}

// Fields the delta does not read — unknown top-level keys, extra keys on a
// skill entry — cannot perturb the comparison.
func TestSkillsHydrationDeltaIgnoresUnknownFields(t *testing.T) {
	tool, render := deltaFixture(t)
	baseline := render(
		deltaSkill("alpha", "does alpha", "/skills/alpha/SKILL.md", "builtin", "d1"),
	)
	current := render(
		deltaSkill("alpha", "does alpha v2", "/skills/alpha/SKILL.md", "builtin", "d1"),
		deltaSkill("beta", "does beta", "/skills/beta/SKILL.md", "builtin", "d1"),
	)
	want, _, _ := tool.HydrationDelta(baseline, current)

	var doc map[string]any
	if err := json.Unmarshal([]byte(current), &doc); err != nil {
		t.Fatal(err)
	}
	doc["future_catalog_field"] = map[string]any{"x": 1}
	doc["skills"].([]any)[0].(map[string]any)["unexpected"] = "ignored"
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got, changed, ok := tool.HydrationDelta(baseline, string(raw))
	if !ok || !changed || got != want {
		t.Fatalf("unknown fields perturbed the delta: changed %v ok %v\nwant:\n%s\ngot:\n%s", changed, ok, want, got)
	}
}

// A baseline or render that is not a catalog — an error text, a truncated
// write — cannot be compared: ok=false sends the full render down the
// new-baseline path instead of guessing a diff.
func TestSkillsHydrationDeltaUnparseable(t *testing.T) {
	tool, render := deltaFixture(t)
	catalog := render(deltaSkill("alpha", "does alpha", "/skills/alpha/SKILL.md", "builtin", "d1"))
	for _, pair := range [][2]string{
		{"error: discovery failed", catalog},
		{catalog, "not json at all"},
		{"", catalog},
		{catalog, ""},
	} {
		if _, _, ok := tool.HydrationDelta(pair[0], pair[1]); ok {
			t.Fatalf("HydrationDelta(%q, %q) reported comparable", pair[0], pair[1])
		}
	}
}
