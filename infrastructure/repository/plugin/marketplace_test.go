package repoplugin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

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
	name, entries, _, diags, err := marketplaceReader(t).ReadMarketplace(context.Background(), os.DirFS(dir), dir, market)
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
	name, entries, _, _, err := marketplaceReader(t).ReadMarketplace(context.Background(), os.DirFS(dir), dir, market)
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
	name, entries, _, _, err = marketplaceReader(t).ReadMarketplace(context.Background(), os.DirFS(dir), dir, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir})
	if err != nil || name != "cursor" || len(entries) != 1 || entries[0].Source.Path != filepath.Join(dir, "plugins", "one") {
		t.Fatalf("cursor = %q %+v %v", name, entries, err)
	}

	bad := writeMarketplace(t, ".claude-plugin/marketplace.json", `{"name":"bad name!","plugins":[]}`)
	if _, _, _, _, err := marketplaceReader(t).ReadMarketplace(context.Background(), os.DirFS(bad), bad, market); err == nil {
		t.Fatal("invalid marketplace name accepted")
	}
}

// builtinMarketFS is an in-memory marketplace shaped like the embedded one:
// the manifest at the root, plugin packages as sibling folders.
func builtinMarketFS(t *testing.T) fstest.MapFS {
	t.Helper()
	return fstest.MapFS{
		".claude-plugin/marketplace.json": {Data: []byte(`{
			"name":"nusashell-recommended","plugins":[
				{"name":"local-one","source":"./local-one","version":"1.0.0",
				 "author":{"name":"Publisher A","email":"a@example.test"},"homepage":"https://example.test/one",
				 "nusashell":{"title":"Local One","needs":[
					{"kind":"program","name":"Helper","command":"helper-bin","hint":"Install helper."},
					{"kind":"bogus","name":"Mystery"},
					{"kind":"key","name":"Token","command":"stray"}],
				 "systems":["linux","darwin"]}},
				{"name":"string-author","source":"./string-author","author":"Plain Author","homepage":"http://insecure.test"}
			],
			"nusashell":{"suggestedMarketplaces":[{"name":"other-market","title":"Other","url":"https://example.test/mkt","plugins":3,"downloadMB":1.5}]}
		}`)},
		"local-one/.claude-plugin/plugin.json":     {Data: []byte(`{"name":"local-one","version":"1.0.0"}`)},
		"string-author/.claude-plugin/plugin.json": {Data: []byte(`{"name":"string-author"}`)},
	}
}

func TestReadMarketplaceBuiltinSourceAndEntryFields(t *testing.T) {
	repo := marketplaceReader(t)
	name, entries, suggested, diags, err := repo.ReadMarketplace(context.Background(), builtinMarketFS(t), "", valueobject.PluginSource{Kind: enum.PluginSourceBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	if name != "nusashell-recommended" || len(entries) != 2 {
		t.Fatalf("name/entries = %q/%d", name, len(entries))
	}
	if len(suggested) != 1 || suggested[0].Name != "other-market" || suggested[0].URL != "https://example.test/mkt" || suggested[0].Plugins != 3 || suggested[0].DownloadMB != 1.5 {
		t.Fatalf("suggested = %+v", suggested)
	}
	if len(diags) != 2 {
		t.Fatalf("diags = %+v, want unknown-kind and stray-command notes", diags)
	}
	one := entries[0]
	if one.Source != (valueobject.PluginSource{Kind: enum.PluginSourceBuiltin, Path: "local-one"}) {
		t.Fatalf("builtin entry source = %+v", one.Source)
	}
	if one.Title != "Local One" || one.Publisher != "Publisher A" || one.Homepage != "https://example.test/one" {
		t.Fatalf("entry fields = %+v", one)
	}
	if len(one.Needs) != 2 || one.Needs[0].Kind != valueobject.PluginNeedProgram || one.Needs[0].Command != "helper-bin" || one.Needs[1].Kind != valueobject.PluginNeedKey {
		t.Fatalf("needs = %+v", one.Needs)
	}
	if one.Needs[1].Command != "" {
		t.Fatalf("non-program need kept a command: %+v", one.Needs[1])
	}
	if len(one.Systems) != 2 || one.Systems[0] != "linux" {
		t.Fatalf("systems = %+v", one.Systems)
	}
	two := entries[1]
	if two.Publisher != "Plain Author" || two.Homepage != "" {
		t.Fatalf("string author/insecure homepage = %+v", two)
	}

	// The same manifest read as a stored directory ignores suggestedMarketplaces
	// and resolves local entries to absolute paths.
	dir := writeMarketplace(t, ".claude-plugin/marketplace.json", `{"name":"dir-market","nusashell":{"suggestedMarketplaces":[{"name":"x","url":"https://example.test"}]},"plugins":[{"name":"p","source":"./p"}]}`)
	_, dirEntries, dirSuggested, _, err := repo.ReadMarketplace(context.Background(), os.DirFS(dir), dir, valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if len(dirSuggested) != 0 {
		t.Fatalf("non-builtin read suggested = %+v", dirSuggested)
	}
	if len(dirEntries) != 1 || dirEntries[0].Source.Kind != enum.PluginSourcePath || dirEntries[0].Source.Path != filepath.Join(dir, "p") {
		t.Fatalf("dir entries = %+v", dirEntries)
	}
}
