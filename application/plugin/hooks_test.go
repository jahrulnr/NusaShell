package appplugin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repoplugin "github.com/jahrulnr/nusashell/infrastructure/repository/plugin"
	reposecret "github.com/jahrulnr/nusashell/infrastructure/repository/secret"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

const hookPackageManifest = `{"name":"hooky","version":"1","description":"ships hooks"}`

const hookPackageHooks = `{"hooks":{"PreToolUse":[{"matcher":"exec","hooks":[{"type":"command","command":"\"${CLAUDE_PLUGIN_ROOT}/hooks/check.sh\""}]}]}}`

// writeHookPackage writes a package that ships hooks/hooks.json, the default
// hook file a package may carry without declaring it.
func writeHookPackage(t *testing.T, hooksText string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude-plugin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(hookPackageManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks", "hooks.json"), []byte(hooksText), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func installHookPlugin(t *testing.T, app *App, src string) valueobject.PluginID {
	t.Helper()
	view, err := app.Install(context.Background(), valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: src}, "")
	if err != nil {
		t.Fatal(err)
	}
	id, err := valueobject.ParsePluginID(view.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestPluginHooksProjectionAndApproval pins ADR-0023 §9 end to end in the
// plugin use case: the view shows the digest and the commands, the answer
// holds for the files the owner saw, and only an enabled, allowed, parsing
// plugin joins the turn's hook set with its source and variables stamped.
func TestPluginHooksProjectionAndApproval(t *testing.T) {
	ctx := context.Background()
	src := writeHookPackage(t, hookPackageHooks)
	app, _, _, _ := openApp(t, fakeFetcher{dir: src})
	id := installHookPlugin(t, app, src)
	view, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Hooks == nil {
		t.Fatal("a package shipping hooks has no hooks view")
	}
	if view.Hooks.State != "off" || view.Hooks.Digest == "" || len(view.Hooks.Items) != 1 || view.Hooks.Problem != "" {
		t.Fatalf("hooks view = %+v", view.Hooks)
	}
	if view.Hooks.Items[0].Event != "PreToolUse" || view.Hooks.Items[0].Matcher != "exec" || !strings.Contains(view.Hooks.Items[0].Command, "hooks/check.sh") {
		t.Fatalf("items = %+v", view.Hooks.Items)
	}
	if set, err := app.HookSets(ctx); err != nil || len(set.Match(enum.HookEventPreToolUse, "exec")) != 0 {
		t.Fatalf("hooks ran before any answer: %v %+v", err, set)
	}
	// Allowing works while the plugin is off; the hooks still wait for the
	// plugin to be enabled.
	view, err = app.AllowHooks(ctx, id, view.Hooks.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if view.Hooks.State != "allowed" {
		t.Fatalf("state after allow = %q", view.Hooks.State)
	}
	if set, _ := app.HookSets(ctx); len(set.Match(enum.HookEventPreToolUse, "exec")) != 0 {
		t.Fatal("a disabled plugin's hooks ran")
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	set, err := app.HookSets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	matches := set.Match(enum.HookEventPreToolUse, "exec")
	if len(matches) != 1 {
		t.Fatalf("matches = %+v", matches)
	}
	if matches[0].Source != id.String() {
		t.Fatalf("source = %q, want %q", matches[0].Source, id.String())
	}
	p, err := app.plugins.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got := matches[0].Env["CLAUDE_PLUGIN_ROOT"]; got != p.Dir() {
		t.Fatalf("CLAUDE_PLUGIN_ROOT = %q, want %q", got, p.Dir())
	}
	// Editing an installed hook file turns the answer into "changed" and the
	// plugin's hooks stop running until the owner allows again.
	edited := strings.Replace(hookPackageHooks, "hooks/check.sh", "hooks/check2.sh", 1)
	if err := os.WriteFile(filepath.Join(p.Dir(), "hooks", "hooks.json"), []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err = app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Hooks.State != "changed" || view.Hooks.Digest == "" {
		t.Fatalf("state after edit = %+v", view.Hooks)
	}
	if set, _ := app.HookSets(ctx); len(set.Match(enum.HookEventPreToolUse, "exec")) != 0 {
		t.Fatal("a changed plugin's hooks ran")
	}
	view, err = app.AllowHooks(ctx, id, view.Hooks.Digest)
	if err != nil {
		t.Fatal(err)
	}
	if view.Hooks.State != "allowed" {
		t.Fatalf("state after re-allow = %q", view.Hooks.State)
	}
	if set, _ := app.HookSets(ctx); len(set.Match(enum.HookEventPreToolUse, "exec")) != 1 {
		t.Fatal("re-allowed hooks did not run")
	}
	// A hook document that no longer parses is a problem: no hooks, and no
	// answer can be given.
	if err := os.WriteFile(filepath.Join(p.Dir(), "hooks", "hooks.json"), []byte(`{"hooks":{"PreToolUse":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	view, err = app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Hooks.Problem == "" || view.Hooks.State != "off" || !strings.HasPrefix(view.Hooks.Problem, "hooks/hooks.json: ") {
		t.Fatalf("broken hooks view = %+v", view.Hooks)
	}
	if set, _ := app.HookSets(ctx); len(set.Match(enum.HookEventPreToolUse, "exec")) != 0 {
		t.Fatal("a broken plugin's hooks ran")
	}
	if _, err := app.AllowHooks(ctx, id, view.Hooks.Digest); err == nil {
		t.Fatal("allowing a broken hook document succeeded")
	} else if ae := apperror.As(err); ae.StatusCode() != 409 || ae.Code() != "plugin_hooks_none" {
		t.Fatalf("allow on a broken document = %d %s: %v", ae.StatusCode(), ae.Code(), err)
	}
}

func TestPluginViewOmitsHooksWithoutAny(t *testing.T) {
	src := writeAppPackage(t, `{"name":"plain","version":"1"}`)
	app, _, _, _ := openApp(t, fakeFetcher{dir: src})
	id := installHookPlugin(t, app, src)
	view, err := app.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Hooks != nil {
		t.Fatalf("a package without hooks has a hooks view: %+v", view.Hooks)
	}
	// Asking to allow them refuses with the "no hooks" code.
	_, err = app.AllowHooks(context.Background(), id, "digest")
	if err == nil {
		t.Fatal("AllowHooks succeeded on a plugin with no hooks")
	}
	if ae := apperror.As(err); ae.StatusCode() != 409 || ae.Code() != "plugin_hooks_none" || ae.Error() != pluginHooksNoneDetail {
		t.Fatalf("allow without hooks = %d %s %q", ae.StatusCode(), ae.Code(), ae.Error())
	}
}

func TestAllowHooksRefusesBadDigestAndUnknownPlugin(t *testing.T) {
	ctx := context.Background()
	src := writeHookPackage(t, hookPackageHooks)
	app, _, _, _ := openApp(t, fakeFetcher{dir: src})
	id := installHookPlugin(t, app, src)
	if _, err := app.AllowHooks(ctx, id, ""); err == nil {
		t.Fatal("an empty digest was accepted")
	} else if ae := apperror.As(err); ae.StatusCode() != 400 {
		t.Fatalf("empty digest = %d: %v", ae.StatusCode(), err)
	}
	_, err := app.AllowHooks(ctx, id, "not-the-digest")
	if err == nil {
		t.Fatal("a stale digest was accepted")
	}
	ae := apperror.As(err)
	if ae.StatusCode() != 409 || ae.Code() != "plugin_hooks_changed" || ae.Error() != pluginHooksChangedDetail {
		t.Fatalf("stale digest = %d %s %q", ae.StatusCode(), ae.Code(), ae.Error())
	}
	unknown, _ := valueobject.ParsePluginID("missing@direct")
	if _, err := app.AllowHooks(ctx, unknown, "digest"); apperror.As(err).StatusCode() != 404 {
		t.Fatalf("unknown plugin = %v", err)
	}
}

func TestStopHooksIsIdempotent(t *testing.T) {
	ctx := context.Background()
	src := writeHookPackage(t, hookPackageHooks)
	app, _, _, _ := openApp(t, fakeFetcher{dir: src})
	id := installHookPlugin(t, app, src)
	view, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.AllowHooks(ctx, id, view.Hooks.Digest); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		view, err = app.StopHooks(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if view.Hooks.State != "off" {
			t.Fatalf("state after block = %q", view.Hooks.State)
		}
	}
	p, err := app.plugins.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if p.HooksApproved() != "" {
		t.Fatalf("block left the answer: %q", p.HooksApproved())
	}
}

// TestReinstallKeepsTheHooksAnswerForTheSameContent pins ADR-0023 §9: an
// update whose files came back identical keeps the answer, and one that
// changed them asks the owner again.
func TestReinstallKeepsTheHooksAnswerForTheSameContent(t *testing.T) {
	ctx := context.Background()
	src := writeHookPackage(t, hookPackageHooks)
	app, _, _, _ := openApp(t, fakeFetcher{dir: src})
	id := installHookPlugin(t, app, src)
	view, err := app.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.AllowHooks(ctx, id, view.Hooks.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	view, _, err = app.Update(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Hooks == nil || view.Hooks.State != "allowed" {
		t.Fatalf("same content lost the answer: %+v", view.Hooks)
	}
	if set, _ := app.HookSets(ctx); len(set.Match(enum.HookEventPreToolUse, "exec")) != 1 {
		t.Fatal("hooks stopped running after an identical update")
	}
	// The package's hook file changes at the source and is re-fetched.
	if err := os.WriteFile(filepath.Join(src, "hooks", "hooks.json"), []byte(strings.Replace(hookPackageHooks, "hooks/check.sh", "hooks/other.sh", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	view, _, err = app.Update(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if view.Hooks == nil || view.Hooks.State != "changed" {
		t.Fatalf("changed content kept the answer: %+v", view.Hooks)
	}
	if set, _ := app.HookSets(ctx); len(set.Match(enum.HookEventPreToolUse, "exec")) != 0 {
		t.Fatal("hooks ran after the update changed them")
	}
}

// TestHooksAnswerWrittenByAnotherInstanceIsSeenOnTheNextTurn pins the CLI
// check from ADR-0023 §9: the CLI opens the store itself and writes the
// answer, and the server reads the row on its next turn — two App instances
// over one storage, the second seeing the answer without any reload.
func TestHooksAnswerWrittenByAnotherInstanceIsSeenOnTheNextTurn(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(root, "app.db"), migration.Files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	secrets, err := reposecret.New(filepath.Join(root, "secrets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secrets.Close() })
	src := writeHookPackage(t, hookPackageHooks)
	newApp := func() *App {
		files := repoplugin.New(db, filepath.Join(root, "plugins"))
		return New(Deps{Plugins: files, Marketplaces: repoplugin.NewMarketplaceRepository(files), Files: files,
			Fetcher: fakeFetcher{dir: src}, Secrets: secrets, Now: func() time.Time { return time.Unix(1000, 0) }})
	}
	server, cli := newApp(), newApp()
	id := installHookPlugin(t, server, src)
	if _, err := server.Enable(ctx, id); err != nil {
		t.Fatal(err)
	}
	if set, _ := server.HookSets(ctx); len(set.Match(enum.HookEventPreToolUse, "exec")) != 0 {
		t.Fatal("hooks ran before any answer")
	}
	view, err := cli.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.AllowHooks(ctx, id, view.Hooks.Digest); err != nil {
		t.Fatal(err)
	}
	if set, _ := server.HookSets(ctx); len(set.Match(enum.HookEventPreToolUse, "exec")) != 1 {
		t.Fatal("the server's next turn did not see the answer another instance wrote")
	}
}
