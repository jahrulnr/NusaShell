package repoplugin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func marketplaceReader(t *testing.T) *Repository {
	t.Helper()
	root := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(root, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db, filepath.Join(root, "plugins"))
}

func writeMarketplace(t *testing.T, rel, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReadMarketplaceClaudeEntriesResolveEverySourceKind(t *testing.T) {
	dir := writeMarketplace(t, ".claude-plugin/marketplace.json", `{
		"name":"official","metadata":{"pluginRoot":"plugins"},"plugins":[
			{"name":"path-explicit","source":"./plugins/explicit"},
			{"name":"path-bare","source":"bare"},
			{"name":"hub","source":{"source":"github","repo":"owner/repo","ref":"main"}},
			{"name":"web","source":{"source":"url","url":"https://example.test/repo.git","sha":"0123456789abcdef0123456789abcdef01234567"}},
			{"name":"sub","source":{"source":"git-subdir","url":"https://example.test/mono.git","path":"packages/sub","ref":"v1"}},
			{"name":"npm-one","source":{"source":"npm","package":"x","version":"1.2.3"}},
			{"name":"npm-unpinned","source":{"source":"npm","package":"y"}},
			{"name":"escape","source":"../outside"},
			{"name":"Bad Name","source":"./plugins/bad"}
		]}`)
	market := valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: "file:///repo.git", Ref: "main", Subdir: "catalog"}
	name, entries, diags, err := marketplaceReader(t).ReadMarketplace(context.Background(), dir, market)
	if err != nil {
		t.Fatal(err)
	}
	if name != "official" || len(entries) != 8 || len(diags) != 1 || !strings.Contains(diags[0], "Bad Name") {
		t.Fatalf("name/entries/diags = %q/%d/%+v", name, len(entries), diags)
	}
	by := map[string]valueobject.PluginMarketplaceEntry{}
	for _, entry := range entries {
		by[entry.Name] = entry
	}
	if got := by["path-explicit"].Source; got.Kind != enum.PluginSourceGit || got.URL != market.URL || got.Subdir != "catalog/plugins/explicit" || got.Ref != "main" {
		t.Fatalf("explicit source = %+v", got)
	}
	if got := by["path-bare"].Source; got.Subdir != "catalog/plugins/bare" {
		t.Fatalf("pluginRoot bare source = %+v", got)
	}
	if got := by["hub"].Source; got.URL != "https://github.com/owner/repo.git" || got.Ref != "main" {
		t.Fatalf("github source = %+v", got)
	}
	if got := by["web"].Source; got.URL != "https://example.test/repo.git" || got.SHA == "" {
		t.Fatalf("url source = %+v", got)
	}
	if got := by["sub"].Source; got.URL != "https://example.test/mono.git" || got.Subdir != "packages/sub" || got.Ref != "v1" {
		t.Fatalf("git-subdir source = %+v", got)
	}
	if got := by["npm-one"]; !got.Installable || got.Source.Kind != enum.PluginSourceNPM || got.Source.Package != "x" || got.Source.Version != "1.2.3" {
		t.Fatalf("npm entry = %+v", got)
	}
	if got := by["npm-unpinned"]; got.Installable || got.Reason != "an npm plugin source needs an exact version" {
		t.Fatalf("unpinned npm entry = %+v", got)
	}
	if by["escape"].Installable || !strings.Contains(by["escape"].Reason, "escapes") {
		t.Fatalf("escape entry = %+v", by["escape"])
	}
}

func TestReadMarketplaceCodexCursorAndPathSources(t *testing.T) {
	dir := writeMarketplace(t, ".agents/plugins/marketplace.json", `{"name":"codex","plugins":[
		{"name":"local","source":{"source":"local","path":"plugins/local"},"policy":{"installation":"AVAILABLE"}},
		{"name":"blocked","source":"plugins/blocked","policy":{"installation":"NOT_AVAILABLE"}}
	]}`)
	market := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir}
	name, entries, _, err := marketplaceReader(t).ReadMarketplace(context.Background(), dir, market)
	if err != nil || name != "codex" || len(entries) != 2 {
		t.Fatalf("codex = %q %+v %v", name, entries, err)
	}
	if entries[0].Source.Kind != enum.PluginSourcePath || entries[0].Source.Path != filepath.Join(dir, "plugins", "local") {
		t.Fatalf("codex local = %+v", entries[0].Source)
	}
	if entries[1].Installable || entries[1].Reason != "the marketplace marks it unavailable" {
		t.Fatalf("codex unavailable = %+v", entries[1])
	}

	dir = writeMarketplace(t, ".cursor-plugin/marketplace.json", `{"name":"cursor","metadata":{"pluginRoot":"plugins"},"plugins":[{"name":"one","source":"one","description":"Cursor"}]}`)
	name, entries, _, err = marketplaceReader(t).ReadMarketplace(context.Background(), dir, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir})
	if err != nil || name != "cursor" || len(entries) != 1 || entries[0].Source.Path != filepath.Join(dir, "plugins", "one") {
		t.Fatalf("cursor = %q %+v %v", name, entries, err)
	}

	bad := writeMarketplace(t, ".claude-plugin/marketplace.json", `{"name":"direct","plugins":[]}`)
	if _, _, _, err := marketplaceReader(t).ReadMarketplace(context.Background(), bad, market); err == nil {
		t.Fatal("reserved marketplace name accepted")
	}
}
