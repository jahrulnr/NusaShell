package apphooks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repohook "github.com/jahrulnr/nusashell/infrastructure/repository/hook"
)

type fakeRuns struct {
	last map[dservice.HookRunKey]dservice.HookRunRecord
}

func (f fakeRuns) Run(context.Context, dservice.HookRunRequest) dservice.HookRunResult {
	return dservice.HookRunResult{}
}
func (f fakeRuns) LastRuns() map[dservice.HookRunKey]dservice.HookRunRecord { return f.last }

const hooksText = `{
  "hooks": {
    "Stop": [{"hooks": [{"type": "command", "command": "keep-going.sh", "timeout": 30}]}],
    "PreToolUse": [
      {"matcher": "exec", "hooks": [{"type": "command", "command": "guard.sh"}]},
      {"matcher": "*", "hooks": [{"type": "command", "command": "log.sh"}]}
    ],
    "PostToolUse": [{"matcher": "*", "hooks": [{"type": "prompt", "prompt": "not used"}]}]
  }
}`

func TestStatusListsHooksInTurnOrderWithLastRun(t *testing.T) {
	store := repohook.New(t.TempDir())
	ctx := context.Background()
	loaded, err := store.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(ctx, hooksText, loaded.Revision); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	app := New(store, fakeRuns{last: map[dservice.HookRunKey]dservice.HookRunRecord{
		{Event: "PreToolUse", Matcher: "exec", Command: "guard.sh"}: {
			At: at, DurationMs: 120, Outcome: valueobject.HookOutcomeBlocked, Detail: "rm -rf is not allowed",
		},
	}}, nil)
	st, err := app.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Exists || st.Text != hooksText || st.Revision == "" || st.Problem != nil || st.Disabled {
		t.Fatalf("status: %+v", st)
	}
	if len(st.Hooks) != 3 {
		t.Fatalf("hooks: %+v", st.Hooks)
	}
	if st.Hooks[0].Event != "PreToolUse" || st.Hooks[0].Matcher != "exec" || st.Hooks[0].Command != "guard.sh" || st.Hooks[0].Timeout != 60 {
		t.Fatalf("first hook: %+v", st.Hooks[0])
	}
	if st.Hooks[0].Last == nil || st.Hooks[0].Last.Outcome != "blocked" || st.Hooks[0].Last.DurationMs != 120 || st.Hooks[0].Last.Detail != "rm -rf is not allowed" {
		t.Fatalf("last run: %+v", st.Hooks[0].Last)
	}
	if st.Hooks[1].Matcher != "*" || st.Hooks[1].Command != "log.sh" || st.Hooks[1].Last != nil {
		t.Fatalf("second hook: %+v", st.Hooks[1])
	}
	if st.Hooks[2].Event != "Stop" || st.Hooks[2].Command != "keep-going.sh" || st.Hooks[2].Timeout != 30 {
		t.Fatalf("third hook: %+v", st.Hooks[2])
	}
	if len(st.Ignored) != 1 || st.Ignored[0].Where != "hooks.PostToolUse[0].hooks[0].type" {
		t.Fatalf("ignored: %+v", st.Ignored)
	}
}

func TestStatusProblemAndSaveErrors(t *testing.T) {
	store := repohook.New(t.TempDir())
	ctx := context.Background()
	app := New(store, nil, nil)
	loaded, err := app.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Invalid text: 400 hooks_invalid with the problem beside detail, and
	// nothing written.
	_, err = app.Save(ctx, "{\n \"hooks\": {\n  \"Stop\": [ }\n}", loaded.Revision)
	ae := apperror.As(err)
	if ae.StatusCode() != 400 || ae.Code() != "hooks_invalid" {
		t.Fatalf("invalid save: %v", err)
	}
	extra := apperror.ExtraFields(err)
	problem, ok := extra["problem"].(map[string]any)
	if !ok || problem["message"] == nil || problem["line"] == nil {
		t.Fatalf("problem extra: %+v", extra)
	}
	if after, _ := app.Status(ctx); after.Exists || after.Text != "" {
		t.Fatalf("an invalid save wrote the file: %+v", after)
	}
	// A valid save lands, and a stale revision answers 409 hooks_changed.
	st, err := app.Save(ctx, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x"}]}]}}`, loaded.Revision)
	if err != nil {
		t.Fatalf("valid save: %v", err)
	}
	_, err = app.Save(ctx, `{"hooks":{}}`, loaded.Revision)
	ae = apperror.As(err)
	if ae.StatusCode() != 409 || ae.Code() != "hooks_changed" || !errors.Is(err, err) {
		t.Fatalf("stale save: %v", err)
	}
	if len(st.Hooks) != 1 || st.Hooks[0].Event != "Stop" {
		t.Fatalf("saved status: %+v", st)
	}
	// A file with a problem reports it and lists no hooks.
	bad := repohook.New(t.TempDir())
	if err := writeRaw(bad, ctx, `{"hooks":{"PreToolUse":[{"matcher":"(","hooks":[{"type":"command","command":"x"}]}]}}`); err != nil {
		t.Fatal(err)
	}
	st, err = New(bad, nil, nil).Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Problem == nil || len(st.Hooks) != 0 {
		t.Fatalf("problem status: %+v", st)
	}
}

// writeRaw leaves text on disk as the owner's own editor would, past the
// store's parse check: the file a problem read finds.
func writeRaw(store *repohook.Store, ctx context.Context, text string) error {
	return os.WriteFile(store.Path(), []byte(text), 0o600)
}

// fakePlugins is the plugin projection the composition reads: a fixed list
// of plugin hook sets, or an error saying the projection failed.
type fakePlugins struct {
	sets []drepo.PluginHookSet
	err  error
}

func (f fakePlugins) HookSets(context.Context) (valueobject.HookSet, error) {
	if f.err != nil {
		return valueobject.HookSet{}, f.err
	}
	out := valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{}}
	for _, p := range f.sets {
		out = out.With(p.Set)
	}
	return out, nil
}

func (f fakePlugins) PluginHookSets(context.Context) ([]drepo.PluginHookSet, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.sets, nil
}

func savedHooks(t *testing.T, text string) *repohook.Store {
	t.Helper()
	store := repohook.New(t.TempDir())
	loaded, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(context.Background(), text, loaded.Revision); err != nil {
		t.Fatal(err)
	}
	return store
}

// TestTurnSetComposesOwnerAndPlugins pins ADR-0023 §9: a turn runs the
// owner's hooks first, then the plugins the owner allowed, in id order; an
// identical command text from both runs twice.
func TestTurnSetComposesOwnerAndPlugins(t *testing.T) {
	store := savedHooks(t, `{"hooks":{"PreToolUse":[{"matcher":"exec","hooks":[{"type":"command","command":"guard.sh"},{"type":"command","command":"log.sh"}]}]}}`)
	plugin := drepo.PluginHookSet{ID: "hooky@direct", Name: "hooky", Set: valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{
		enum.HookEventPreToolUse: {{Matcher: "exec", Commands: []valueobject.HookCommand{{
			Command: "guard.sh", Source: "hooky@direct", Env: map[string]string{"CLAUDE_PLUGIN_ROOT": "/plugins/hooky"},
		}}}},
	}}}
	app := New(store, nil, fakePlugins{sets: []drepo.PluginHookSet{plugin}})
	set, err := app.TurnSet(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := set.Match(enum.HookEventPreToolUse, "exec")
	if len(got) != 3 {
		t.Fatalf("match = %+v, want the owner's two then the plugin's", got)
	}
	if got[0].Command != "guard.sh" || got[0].Source != "" || got[1].Command != "log.sh" || got[2].Command != "guard.sh" || got[2].Source != "hooky@direct" {
		t.Fatalf("order = %+v", got)
	}
	if got[2].Env["CLAUDE_PLUGIN_ROOT"] != "/plugins/hooky" {
		t.Fatalf("plugin environment lost: %+v", got[2])
	}
}

// TestTurnSetOwnerProblemDisabledAndUnreadable pins the composition rules: a
// file with a problem runs nothing — the plugins' hooks neither — a disabled
// file runs nothing, and a file that cannot be read is an error.
func TestTurnSetOwnerProblemDisabledAndUnreadable(t *testing.T) {
	ctx := context.Background()
	plugin := drepo.PluginHookSet{ID: "hooky@direct", Name: "hooky", Set: valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{
		enum.HookEventPreToolUse: {{Matcher: "exec", Commands: []valueobject.HookCommand{{Command: "plugin.sh", Source: "hooky@direct"}}}},
	}}}
	plugins := fakePlugins{sets: []drepo.PluginHookSet{plugin}}
	// A problem in the owner's file stops the plugin hooks too.
	bad := repohook.New(t.TempDir())
	if err := writeRaw(bad, ctx, `{"hooks":{"PreToolUse":[{"matcher":"(","hooks":[{"type":"command","command":"x"}]}]}}`); err != nil {
		t.Fatal(err)
	}
	set, err := New(bad, nil, plugins).TurnSet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Match(enum.HookEventPreToolUse, "exec")) != 0 {
		t.Fatalf("a problem file ran hooks: %+v", set)
	}
	// Disabled runs nothing.
	disabled := savedHooks(t, `{"disableAllHooks":true,"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x.sh"}]}]}}`)
	set, err = New(disabled, nil, plugins).TurnSet(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !set.Disabled || len(set.Match(enum.HookEventPreToolUse, "exec")) != 0 || len(set.Match(enum.HookEventStop, "")) != 0 {
		t.Fatalf("a disabled file ran hooks: %+v", set)
	}
	// A file that cannot be read is an error.
	unreadable := t.TempDir()
	if err := os.Mkdir(filepath.Join(unreadable, "hooks.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := New(repohook.New(unreadable), nil, plugins).TurnSet(ctx); err == nil {
		t.Fatal("an unreadable hook file answered no error")
	}
	// A plugin projection that fails leaves the owner's hooks running.
	store := savedHooks(t, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"keep-going.sh"}]}]}}`)
	set, err = New(store, nil, fakePlugins{err: errors.New("projection failed")}).TurnSet(ctx)
	if err != nil {
		t.Fatalf("a plugin failure stopped the owner's hooks: %v", err)
	}
	if got := set.Match(enum.HookEventStop, ""); len(got) != 1 || got[0].Command != "keep-going.sh" {
		t.Fatalf("owner hooks after a plugin failure = %+v", got)
	}
}

// TestStatusListsThePluginsWhoseHooksRun pins ADR-0023 §9: the Settings
// status carries the plugins whose hooks run now, each with its commands and
// their last runs, keyed under the plugin as the source.
func TestStatusListsThePluginsWhoseHooksRun(t *testing.T) {
	ctx := context.Background()
	store := savedHooks(t, hooksText)
	at := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	plugin := drepo.PluginHookSet{ID: "hooky@direct", Name: "hooky", Set: valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{
		enum.HookEventPreToolUse: {{Matcher: "exec", Commands: []valueobject.HookCommand{{Command: "plugin.sh", Source: "hooky@direct"}}}},
	}}}
	last := map[dservice.HookRunKey]dservice.HookRunRecord{
		{Event: enum.HookEventPreToolUse, Matcher: "exec", Command: "plugin.sh", Source: "hooky@direct"}: {
			At: at, DurationMs: 33, Outcome: valueobject.HookOutcomeBlocked, Detail: "not now",
		},
		// The same command text from the owner's file must not answer for the plugin.
		{Event: enum.HookEventPreToolUse, Matcher: "exec", Command: "plugin.sh"}: {At: at.Add(-time.Minute), DurationMs: 1, Outcome: valueobject.HookOutcomeOK},
	}
	app := New(store, fakeRuns{last: last}, fakePlugins{sets: []drepo.PluginHookSet{plugin}})
	st, err := app.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Plugins) != 1 || st.Plugins[0].ID != "hooky@direct" || st.Plugins[0].Name != "hooky" {
		t.Fatalf("plugins = %+v", st.Plugins)
	}
	hooks := st.Plugins[0].Hooks
	if len(hooks) != 1 || hooks[0].Event != "PreToolUse" || hooks[0].Command != "plugin.sh" || hooks[0].Matcher != "exec" {
		t.Fatalf("plugin hooks = %+v", hooks)
	}
	if hooks[0].Last == nil || hooks[0].Last.Outcome != "blocked" || hooks[0].Last.Detail != "not now" {
		t.Fatalf("plugin last run = %+v", hooks[0].Last)
	}
	// The owner's own rows are untouched by the plugin rows.
	if len(st.Hooks) != 3 {
		t.Fatalf("owner hooks = %+v", st.Hooks)
	}
	for _, h := range st.Hooks {
		if h.Command == "plugin.sh" {
			t.Fatalf("a plugin row leaked into the owner's hooks: %+v", st.Hooks)
		}
	}
	// No plugins reads as an empty array, never null.
	plain := New(store, nil, nil)
	st, err = plain.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Plugins == nil || len(st.Plugins) != 0 {
		t.Fatalf("plugins without a port = %#v", st.Plugins)
	}
	// A switched-off owner file stops plugin hooks too, so status lists none.
	disabled := savedHooks(t, `{"disableAllHooks":true,"hooks":{}}`)
	st, err = New(disabled, nil, fakePlugins{sets: []drepo.PluginHookSet{plugin}}).Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Plugins) != 0 {
		t.Fatalf("plugins listed under a disabled file: %+v", st.Plugins)
	}
}
