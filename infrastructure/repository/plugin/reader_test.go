package repoplugin

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

func TestReadNormalizesEverySupportedFormat(t *testing.T) {
	r := New(nil, t.TempDir())
	tests := []struct {
		fixture        string
		format         enum.PluginFormat
		name           string
		skills         []string
		skillRoots     []string
		singleRoot     bool
		commands       []string
		agents         []string
		hooks          []string
		mcpNames       []string
		userConfig     []string
		unsupportedHas []string
		inlineHooks    int
	}{
		{"claude", enum.PluginFormatClaude, "claude-demo", []string{"extra-skill", "skills/default-skill"}, []string{"extra-skill", "skills"}, false, []string{"custom-commands/custom.md"}, []string{"custom-agents/custom.md"}, []string{"extra-hooks.json", "hooks/hooks.json"}, []string{"both", "fileserver", "inlineonly", "other"}, []string{"api_mode"}, []string{"experimental", "lspServers"}, 0},
		{"codex", enum.PluginFormatCodex, "codex-demo", []string{"skills/codexskill"}, []string{"skills"}, false, []string{"commands/c.md"}, []string{"agents/a.md"}, []string{"codex-hooks.json"}, []string{"declaredserver", "defaultserver"}, nil, []string{"monitors"}, 0},
		{"cursor", enum.PluginFormatCursor, "cursor-demo", []string{"only-skill"}, []string{"only-skill"}, false, []string{"cursor-commands/c.txt"}, []string{"cursor-agents/a.txt"}, nil, nil, nil, []string{"rules"}, 0},
		{"agentplugins", enum.PluginFormatAgentPlugins, "agent-demo", []string{"skills/s"}, []string{"skills"}, false, []string{"commands/c.md"}, nil, nil, []string{"plain"}, nil, nil, 1},
		{"bare", enum.PluginFormatBare, "bare", []string{"skills/one"}, []string{"skills"}, false, []string{"commands/run.md"}, []string{"agents/help.md"}, []string{"hooks/hooks.json"}, []string{"baremap"}, nil, nil, 0},
		{"rootskill", enum.PluginFormatBare, "rootskill", []string{"."}, []string{"."}, true, nil, nil, nil, nil, nil, nil, 0},
	}
	for _, tc := range tests {
		t.Run(tc.fixture, func(t *testing.T) {
			m, err := r.Read(context.Background(), filepath.Join("testdata", tc.fixture), tc.fixture, "")
			if err != nil {
				t.Fatal(err)
			}
			if m.Format != tc.format || m.Name != tc.name {
				t.Fatalf("format/name = %s/%s", m.Format, m.Name)
			}
			assertStrings(t, "skills", m.Components.Skills, tc.skills)
			var skillRoots []string
			singleRoot := false
			for _, root := range m.Components.SkillRoots {
				skillRoots = append(skillRoots, root.Dir)
				singleRoot = singleRoot || root.Single
			}
			assertStrings(t, "skillRoots", skillRoots, tc.skillRoots)
			if singleRoot != tc.singleRoot {
				t.Fatalf("single skill root = %v, want %v", singleRoot, tc.singleRoot)
			}
			assertStrings(t, "commands", m.Components.Commands, tc.commands)
			assertStrings(t, "agents", m.Components.Agents, tc.agents)
			assertStrings(t, "hooks", m.Components.Hooks, tc.hooks)
			var mcpNames []string
			for name := range m.Components.MCPServers {
				mcpNames = append(mcpNames, name)
			}
			sort.Strings(mcpNames)
			assertStrings(t, "mcp", mcpNames, tc.mcpNames)
			var configKeys []string
			for _, entry := range m.Components.UserConfig {
				configKeys = append(configKeys, entry.Key)
			}
			assertStrings(t, "userConfig", configKeys, tc.userConfig)
			for _, want := range tc.unsupportedHas {
				if !inStrings(m.Components.Unsupported, want) {
					t.Fatalf("unsupported %v misses %q", m.Components.Unsupported, want)
				}
			}
			if len(m.Components.HooksInline) != tc.inlineHooks {
				t.Fatalf("inline hooks = %d", len(m.Components.HooksInline))
			}
			if len(m.Components.Missing) != 0 {
				t.Fatalf("missing = %v, want none", m.Components.Missing)
			}
		})
	}
}

func TestReadManifestInlineMCPOverridesFileServer(t *testing.T) {
	m, err := New(nil, t.TempDir()).Read(context.Background(), filepath.Join("testdata", "claude"), "claude", "")
	if err != nil {
		t.Fatal(err)
	}
	server := m.Components.MCPServers["fileserver"]
	if server.Command != "/bin/inline" || len(server.Args) != 1 || server.Args[0] != "--inline" {
		t.Fatalf("fileserver = %+v, want inline override", server)
	}
	if m.Author == "" || m.Version != "1.2.3" || len(m.Keywords) != 1 {
		t.Fatalf("metadata = %+v", m)
	}
}

func TestReadRefusesEscapingComponentPaths(t *testing.T) {
	for name, manifest := range map[string]string{
		"parent":   `{"name":"escape-demo","commands":"../x"}`,
		"absolute": `{"name":"escape-demo","commands":"/tmp/x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, "plugin")
			if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(base, "x"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := New(nil, t.TempDir()).Read(context.Background(), dir, "escape-demo", "")
			if err == nil || !inError(err, "commands") {
				t.Fatalf("err = %v, want commands escape refusal", err)
			}
		})
	}
}

func TestReadRefusesASymlinkLeavingThePackage(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "outside.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"escape-demo","commands":"link"}`
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	_, err := New(nil, t.TempDir()).Read(context.Background(), dir, "escape-demo", "")
	if err == nil || !inError(err, "symlink") {
		t.Fatalf("err = %v, want symlink refusal", err)
	}
}

func TestReadRefusesANestedSymlinkLeavingThePackage(t *testing.T) {
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "deep", "outside.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"escape-demo","commands":"link/deep/outside.md"}`
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	_, err := New(nil, t.TempDir()).Read(context.Background(), dir, "escape-demo", "")
	if err == nil || !inError(err, "symlink") {
		t.Fatalf("err = %v, want symlink refusal", err)
	}
}

func TestReadReportsMissingDeclaredSkillsAndKeepsInlineMCP(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"missing-demo","skills":"./skills","mcpServers":{"rea":{"command":"rea-mcp"}}}`
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(nil, t.TempDir()).Read(context.Background(), dir, "missing-demo", "")
	if err != nil {
		t.Fatal(err)
	}
	assertStrings(t, "missing", m.Components.Missing, []string{"skills: ./skills"})
	if _, ok := m.Components.MCPServers["rea"]; !ok {
		t.Fatalf("mcpServers = %v, want inline rea kept", m.Components.MCPServers)
	}
}

func TestReadReportsMissingDeclaredComponentsWithoutFailing(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "commands"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "commands", "ok.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"missing-demo","commands":["./commands/x.md","./commands/ok.md"],"agents":"./agents","hooks":"./extra-hooks.json","mcpServers":"./mcp.json"}`
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(nil, t.TempDir()).Read(context.Background(), dir, "missing-demo", "")
	if err != nil {
		t.Fatal(err)
	}
	assertStrings(t, "missing", m.Components.Missing, []string{
		"agents: ./agents",
		"commands: ./commands/x.md",
		"hooks: ./extra-hooks.json",
		"mcpServers: ./mcp.json",
	})
	assertStrings(t, "commands", m.Components.Commands, []string{"commands/ok.md"})
}

func assertStrings(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
}

func inStrings(list []string, want string) bool {
	return slices.Contains(list, want)
}

func inError(err error, text string) bool { return err != nil && strings.Contains(err.Error(), text) }

// userConfig rows keep the manifest's key order — the settings form shows
// them in that order, so a token field declared before the address stays
// before it instead of sorting alphabetically.
func TestReadKeepsUserConfigOrder(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "plugin")
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"order-demo","userConfig":{
		"token":{"type":"string","sensitive":true,"required":true},
		"address":{"type":"string","required":true},
		"region":{"type":"string","default":"auto"}
	}}`
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(nil, t.TempDir()).Read(context.Background(), dir, "order", "")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, entry := range m.Components.UserConfig {
		keys = append(keys, entry.Key)
	}
	assertStrings(t, "userConfig", keys, []string{"token", "address", "region"})
}
