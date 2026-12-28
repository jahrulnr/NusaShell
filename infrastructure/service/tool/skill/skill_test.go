package skill

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appskill "github.com/jahrulnr/nusashell/application/skill"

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
		"computer-use/SKILL.md",
		"morning-brief/SKILL.md",
		"quick-capture/SKILL.md",
		"weekly-review/SKILL.md",
		"data-analysis/SKILL.md",
		"data-analysis/references/recipes.md",
		"data-analysis/scripts/profile_table.py",
		"office-files/SKILL.md",
		"office-files/references/excel.md",
		"office-files/references/slides.md",
		"office-files/references/word-pdf.md",
		"office-files/scripts/check_office.py",
		"office-files/scripts/render.py",
		"office-writing/SKILL.md",
		"office-writing/references/minutes.md",
		"office-writing/references/reports.md",
		"office-writing/references/sop.md",
		"office-writing/references/surat-resmi.md",
		"server-ops/SKILL.md",
		"server-ops/references/containers.md",
		"server-ops/references/database.md",
		"server-ops/references/host.md",
		"server-ops/references/incident.md",
		"server-ops/references/web.md",
		"ui-design/SKILL.md",
		"ui-design/references/audit.md",
		"ui-design/references/layout-and-access.md",
		"ui-design/references/states-and-copy.md",
		"ui-design/scripts/ui-probe.js",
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
	catalog, err := store.List(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Skills) != 20 || len(catalog.Diagnostics) != 0 {
		t.Fatalf("builtins = %+v", catalog)
	}
	// The tool answers the same compact render the head carries: the
	// header, then one "- name [source]: description" line per skill.
	lines := strings.Split(result.Text, "\n")
	if len(lines) != len(catalog.Skills)+1 || lines[0] != "Skills you can use. Read a skill's full instructions with read_skill before acting on it." {
		t.Fatalf("catalog render = %q", result.Text)
	}
	for _, skill := range catalog.Skills {
		if !strings.Contains(result.Text, "- "+skill.Name+" ["+skill.Source+"]") {
			t.Fatalf("catalog render lacks %s [%s]:\n%s", skill.Name, skill.Source, result.Text)
		}
	}
	readTool, err := NewReadSkillTool(store, "/data/runtimes/bin/nusashell-python")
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
	tool, _ := NewReadSkillTool(reposkill.NewLocal(home, "", "", nil), "python")
	ctx := dservice.WithWorkspaceDir(t.Context(), workspace)
	call, _ := entity.NewToolCall("read_1", "read_skill", `{"name":"local"}`, enum.TooltypeOrigin)
	res, err := tool.Execute(ctx, call, nil)
	if err != nil || !strings.Contains(res.Text, "workspace body") || !strings.Contains(res.Text, "\nPython: python\n") {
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
	if _, err := NewReadSkillTool(nil, "python"); err == nil {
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
	if !strings.Contains(catalogResult.Text, "- demo:helper [plugin]:") {
		t.Fatalf("plugin catalog rendering = %s", catalogResult.Text)
	}
	readTool, _ := NewReadSkillTool(store, "/data/runtimes/bin/nusashell-python")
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
	tool, err := NewReadSkillTool(store, "/data/runtimes/bin/nusashell-python")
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

// deltaFixture builds catalog renders the way Execute produces them —
// through the shared application renderer — and a SkillsTool for
// HydrationDelta calls.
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
		return appskill.RenderCatalog(drepo.SkillCatalog{Skills: skills})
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
// as line groups sorted by name, and compares the rendered lines whole:
// a digest-only edit leaves the render identical and reports nothing.
func TestSkillsHydrationDeltaNoticesChanges(t *testing.T) {
	tool, render := deltaFixture(t)
	baseline := render(
		deltaSkill("alpha", "does alpha", "/skills/alpha/SKILL.md", "builtin", "d1"),
		deltaSkill("beta", "does beta", "/skills/beta/SKILL.md", "builtin", "d1"),
		deltaSkill("gamma", "does gamma", "/skills/gamma/SKILL.md", "plugin", "d1"),
	)
	current := render(
		deltaSkill("alpha", "does alpha v2", "/skills/alpha/SKILL.md", "builtin", "d2"), // line changed
		deltaSkill("beta", "does beta", "/skills/beta/SKILL.md", "builtin", "d9"),       // digest only — invisible
		deltaSkill("zed", "does zed", "/skills/zed/SKILL.md", "workspace", "d1"),        // added, sorts last
		deltaSkill("abc", "does abc", "/skills/abc/SKILL.md", "global", "d1"),           // added, sorts first
		// gamma removed
	)
	notice, changed, comparable := tool.HydrationDelta(baseline, current)
	if !comparable || !changed {
		t.Fatalf("delta = changed %v comparable %v, want true/true", changed, comparable)
	}
	want := "The skills list changed. Skills not named below are unchanged.\n" +
		"Added:\n- abc [global]: does abc\n- zed [workspace]: does zed\n" +
		"Changed:\n- alpha [builtin]: does alpha v2\n" +
		"Removed:\n- gamma"
	if notice != want {
		t.Fatalf("notice =\n%s\nwant:\n%s", notice, want)
	}
}

// Identical readable lines — even across a digest change — report
// changed=false and an empty notice: there are no empty groups to send.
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
	notice, changed, comparable := tool.HydrationDelta(baseline, redigested)
	if !comparable || changed || notice != "" {
		t.Fatalf("digest-only delta = notice %q changed %v comparable %v, want quiet", notice, changed, comparable)
	}
}

// A baseline or render that is not a catalog — the old JSON shape, an
// error text, an empty side — cannot be compared: comparable=false sends
// the full render down the new-baseline path instead of guessing a diff.
func TestSkillsHydrationDeltaUnparseable(t *testing.T) {
	tool, render := deltaFixture(t)
	catalog := render(deltaSkill("alpha", "does alpha", "/skills/alpha/SKILL.md", "builtin", "d1"))
	oldJSON := `{"skills":[{"name":"alpha","description":"does alpha","path":"/skills/alpha/SKILL.md","source":"builtin","digest":"d1"}]}`
	for _, pair := range [][2]string{
		{"error: discovery failed", catalog},
		{oldJSON, catalog},
		{catalog, "not a catalog"},
		{"", catalog},
		{catalog, ""},
	} {
		if _, _, comparable := tool.HydrationDelta(pair[0], pair[1]); comparable {
			t.Fatalf("HydrationDelta(%q, %q) reported comparable", pair[0], pair[1])
		}
	}
}

// The skills' Python lives on NusaShell's own machine, outside any sandbox: a
// room whose commands run elsewhere must not be sent to a path it cannot open.
func TestReadSkillNamesPythonOnlyWhereCommandsReachIt(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".agents", "skills", "local")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte("---\nname: local\ndescription: Local only\n---\nbody"), 0644); err != nil {
		t.Fatal(err)
	}
	tool, err := NewReadSkillTool(reposkill.NewLocal(home, "", "", nil), "/data/nusashell-python")
	if err != nil {
		t.Fatal(err)
	}
	call, _ := entity.NewToolCall("read_1", "read_skill", `{"name":"local"}`, enum.TooltypeOrigin)
	for name, test := range map[string]struct {
		ctx  context.Context
		want bool
	}{
		"this machine": {t.Context(), true},
		"ssh":          {dservice.WithMachine(t.Context(), "box"), false},
		"sandbox":      {dservice.WithSandbox(t.Context(), dservice.SandboxScope{}), false},
	} {
		res, err := tool.Execute(test.ctx, call, nil)
		if err != nil || strings.Contains(res.Text, "/data/nusashell-python") != test.want {
			t.Errorf("%s: %q %v", name, res.Text, err)
		}
	}
}
