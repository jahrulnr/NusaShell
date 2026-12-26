package repoplugin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

func openRepository(t *testing.T) (*Repository, string) {
	t.Helper()
	root := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(root, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(db, filepath.Join(root, "plugins")), filepath.Join(root, "plugins")
}

func testPlugin(t *testing.T, version string) *aggregate.Plugin {
	t.Helper()
	id, err := valueobject.NewPluginID("demo", "direct")
	if err != nil {
		t.Fatal(err)
	}
	source := valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: "/tmp/demo"}
	p, err := aggregate.NewPlugin(id, version, source, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func writePackage(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPluginRepositoryRoundTripAndHydrationProblem(t *testing.T) {
	r, root := openRepository(t)
	p := testPlugin(t, "1")
	if err := r.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(context.Background(), p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Version() != "1" || got.Problem() != "installed files are missing" {
		t.Fatalf("version/problem = %q/%q", got.Version(), got.Problem())
	}
	dir := filepath.Join(root, "cache", "direct", "demo", "1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"name":"demo","version":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = r.Get(context.Background(), p.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got.Problem() != "" || got.Manifest().Name != "demo" || got.Dir() != dir {
		t.Fatalf("hydrated problem/manifest/dir = %q/%q/%q", got.Problem(), got.Manifest().Name, got.Dir())
	}
	list, err := r.List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v %v", list, err)
	}
	if err := r.Delete(context.Background(), p.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get(context.Background(), p.ID()); apperror.As(err).StatusCode() != apperror.StatusNotFound {
		t.Fatalf("after delete err = %v", err)
	}
}

func TestStorePrunesOlderVersions(t *testing.T) {
	r, root := openRepository(t)
	id, _ := valueobject.NewPluginID("demo", "direct")
	src1 := writePackage(t, map[string]string{"plugin.json": `{"name":"demo","version":"1"}`})
	if _, err := r.Store(context.Background(), src1, id, "1"); err != nil {
		t.Fatal(err)
	}
	src2 := writePackage(t, map[string]string{"plugin.json": `{"name":"demo","version":"2"}`})
	final, err := r.Store(context.Background(), src2, id, "2")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(final) != "2" {
		t.Fatalf("final = %q", final)
	}
	if _, err := os.Stat(filepath.Join(root, "cache", "direct", "demo", "1")); !os.IsNotExist(err) {
		t.Fatalf("old version still exists or stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(final, "plugin.json")); err != nil {
		t.Fatal(err)
	}
}

func TestStoreFailureLeavesNoCacheVersion(t *testing.T) {
	r, root := openRepository(t)
	id, _ := valueobject.NewPluginID("demo", "direct")
	src := writePackage(t, map[string]string{"plugin.json": `{"name":"demo"}`, "blocked": "x"})
	if err := os.Chmod(filepath.Join(src, "blocked"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store(context.Background(), src, id, "bad"); err == nil {
		t.Fatal("Store succeeded with unreadable file")
	}
	entries, _ := os.ReadDir(filepath.Join(root, "cache", "direct", "demo"))
	if len(entries) != 0 {
		t.Fatalf("failed copy left entries: %v", entries)
	}
}

func TestStoreRefusesOversizeAndOutsideSymlink(t *testing.T) {
	r, _ := openRepository(t)
	id, _ := valueobject.NewPluginID("demo", "direct")
	large := writePackage(t, map[string]string{"plugin.json": `{"name":"demo"}`})
	f, err := os.Create(filepath.Join(large, "large.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxPluginBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store(context.Background(), large, id, "large"); err == nil || !strings.Contains(err.Error(), "200 MiB") {
		t.Fatalf("oversize err = %v", err)
	}

	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := writePackage(t, map[string]string{"plugin.json": `{"name":"demo"}`})
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store(context.Background(), src, id, "symlink"); err == nil || !strings.Contains(err.Error(), "leaves the plugin root") {
		t.Fatalf("outside symlink err = %v", err)
	}
}

func TestStoreMaterializesInsideSymlinkAndSkipsGit(t *testing.T) {
	r, _ := openRepository(t)
	id, _ := valueobject.NewPluginID("demo", "direct")
	src := writePackage(t, map[string]string{"plugin.json": `{"name":"demo"}`, "real/file.txt": "content", ".git/config": "git"})
	if err := os.Symlink(filepath.Join(src, "real", "file.txt"), filepath.Join(src, "linked.txt")); err != nil {
		t.Fatal(err)
	}
	final, err := r.Store(context.Background(), src, id, "one")
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(final, "linked.txt"))
	if err != nil || string(body) != "content" {
		t.Fatalf("linked body=%q err=%v", body, err)
	}
	if _, err := os.Stat(filepath.Join(final, ".git")); !os.IsNotExist(err) {
		t.Fatalf(".git copied or stat err = %v", err)
	}
}

func TestRemoveKeepDataAndDataDir(t *testing.T) {
	r, root := openRepository(t)
	id, _ := valueobject.NewPluginID("demo", "direct")
	data, err := r.DataDir(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "state"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := writePackage(t, map[string]string{"plugin.json": `{"name":"demo"}`})
	if _, err := r.Store(context.Background(), src, id, "one"); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(context.Background(), id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(data); err != nil {
		t.Fatalf("data missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "cache", "direct", "demo")); !os.IsNotExist(err) {
		t.Fatalf("cache remains or err = %v", err)
	}
}

func TestStoreRefusesRecursiveInsideSymlinkAndUnsafeVersion(t *testing.T) {
	r, _ := openRepository(t)
	id, _ := valueobject.NewPluginID("demo", "direct")
	src := writePackage(t, map[string]string{"plugin.json": `{"name":"demo"}`})
	if err := os.Symlink(src, filepath.Join(src, "self")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Store(context.Background(), src, id, "one"); err == nil || !strings.Contains(err.Error(), "recursively") {
		t.Fatalf("recursive symlink err = %v", err)
	}
	src = writePackage(t, map[string]string{"plugin.json": `{"name":"demo"}`})
	if _, err := r.Store(context.Background(), src, id, "../escape"); err == nil || !strings.Contains(err.Error(), "safe path segment") {
		t.Fatalf("unsafe version err = %v", err)
	}
}

// A committed write announces itself once — the plugin id for plugin and
// account writes (accounts carry their plugin's id), an empty id for
// marketplace writes — while a refused write announces nothing.
func TestChangeNotices(t *testing.T) {
	r, _ := openRepository(t)
	ctx := context.Background()
	type notice struct {
		id      string
		deleted bool
	}
	var got []notice
	r.OnChange(func(id string, deleted bool) { got = append(got, notice{id, deleted}) })

	p := testPlugin(t, "1.0.0")
	if err := r.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	id := p.ID()
	// A refused plugin delete announces nothing.
	missing, err := valueobject.NewPluginID("ghost", "direct")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(ctx, missing); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing delete = %v, want 404", err)
	}
	if len(got) != 1 || got[0] != (notice{id.String(), false}) {
		t.Fatalf("save notice = %+v", got)
	}

	// Accounts announce under their plugin's id; refused account writes
	// announce nothing.
	account := valueobject.PluginAccount{ID: "work", Config: valueobject.PluginConfigValues{"address": "me@example.com"}}
	if err := r.SaveAccount(ctx, id, account, true); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveAccount(ctx, id, account, true); apperror.As(err).StatusCode() != 409 {
		t.Fatalf("duplicate account = %v, want 409", err)
	}
	if err := r.SaveAccount(ctx, id, valueobject.PluginAccount{ID: "ghost", Config: valueobject.PluginConfigValues{}}, false); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("missing account update = %v, want 404", err)
	}
	if len(got) != 2 || got[1] != (notice{id.String(), false}) {
		t.Fatalf("account notices = %+v", got)
	}
	if err := r.DeleteAccount(ctx, id, "work"); err != nil {
		t.Fatal(err)
	}
	if err := r.DeleteAccount(ctx, id, "work"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("second account delete = %v, want 404", err)
	}
	if len(got) != 3 || got[2] != (notice{id.String(), false}) {
		t.Fatalf("account delete notice = %+v", got)
	}

	// Marketplace writes are collection writes: no id.
	mkt, err := aggregate.NewPluginMarketplace("test-mkt", valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: "/tmp/mkt"}, "rev1", time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.MarketplaceSave(ctx, mkt); err != nil {
		t.Fatal(err)
	}
	if err := r.MarketplaceDelete(ctx, "test-mkt"); err != nil {
		t.Fatal(err)
	}
	if err := r.MarketplaceDelete(ctx, "test-mkt"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("second marketplace delete = %v, want 404", err)
	}
	if len(got) != 5 || got[3] != (notice{"", false}) || got[4] != (notice{"", false}) {
		t.Fatalf("marketplace notices = %+v", got)
	}

	if err := r.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 || got[5] != (notice{id.String(), true}) {
		t.Fatalf("delete notice = %+v", got)
	}
}
