// Package apphooks is the lifecycle-hooks settings use case (ADR-0023): reads
// the owner's hook file, saves the owner's text, lists every hook with its
// last run, and answers the hook set one turn runs — the owner's file with
// the plugins the owner allowed. Running hooks during a turn belongs to the
// turn jobs; this package only decides what the Settings page sees and what
// a turn starts from.
package apphooks

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Problem is why the owner's file runs no hook at all.
type Problem struct {
	Message string `json:"message"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
}

// Ignored is one part of the file NusaShell keeps but does not use.
type Ignored struct {
	Where string `json:"where"`
	Why   string `json:"why"`
}

// Last is the last run of one hook.
type Last struct {
	At         time.Time `json:"at"`
	DurationMs int64     `json:"durationMs"`
	Outcome    string    `json:"outcome"`
	Detail     string    `json:"detail,omitempty"`
}

// Hook is one command the file lists, with the last run Settings shows beside
// it.
type Hook struct {
	Event   string `json:"event"`
	Matcher string `json:"matcher"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
	Last    *Last  `json:"last,omitempty"`
}

// PluginHooks is one plugin whose hooks run now, with its commands in the
// same rows the owner's hooks are listed in (ADR-0023 §9).
type PluginHooks struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Hooks []Hook `json:"hooks"`
}

// Status is the whole Settings view of the hook file: where it lives, its
// exact text and revision for editing, the problem or the parsed hooks, the
// parts kept but not used, and the plugins whose hooks run now.
type Status struct {
	Path     string        `json:"path"`
	Exists   bool          `json:"exists"`
	Text     string        `json:"text"`
	Revision string        `json:"revision"`
	Problem  *Problem      `json:"problem,omitempty"`
	Disabled bool          `json:"disabled"`
	Hooks    []Hook        `json:"hooks"`
	Ignored  []Ignored     `json:"ignored"`
	Plugins  []PluginHooks `json:"plugins"`
}

// App is the hooks settings use case.
type App struct {
	hooks   drepo.Hooks
	runs    dservice.HookRunner
	plugins drepo.PluginHookSets
}

// New wires the use case. runs may be nil: hooks then read as never run.
// plugins may be nil: no plugin's hooks join the owner's.
func New(hooks drepo.Hooks, runs dservice.HookRunner, plugins drepo.PluginHookSets) *App {
	return &App{hooks: hooks, runs: runs, plugins: plugins}
}

// TurnSet answers the hooks a turn starting now runs (ADR-0023 §2, §9): the
// owner's file, then the plugins whose hooks the owner allowed, in id order.
// A file that cannot be read is an error; a file with a problem runs nothing
// at all — so no plugin's hooks either — and a disabled file runs nothing;
// both answer a set that matches nothing.
func (a *App) TurnSet(ctx context.Context) (valueobject.HookSet, error) {
	file, err := a.hooks.Load(ctx)
	if err != nil {
		return valueobject.HookSet{}, err
	}
	if file.Problem != nil {
		return valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{}}, nil
	}
	if file.Set.Disabled {
		return valueobject.HookSet{Disabled: true, Events: map[enum.HookEvent][]valueobject.HookGroup{}}, nil
	}
	if a.plugins == nil {
		return file.Set, nil
	}
	plugins, err := a.plugins.HookSets(ctx)
	if err != nil {
		// A plugin projection that cannot be read never stops the owner's
		// hooks: this turn runs those alone.
		slog.Warn("plugin hooks could not be read; this turn runs the owner's hooks only", "error", err)
		return file.Set, nil
	}
	return file.Set.With(plugins), nil
}

// Status reads the file and lists its hooks in turn order, each with its last
// run, and the plugins whose hooks run now.
func (a *App) Status(ctx context.Context) (Status, error) {
	file, err := a.hooks.Load(ctx)
	if err != nil {
		return Status{}, err
	}
	return a.status(ctx, file), nil
}

// Save writes the owner's text exactly as sent. Text with a problem is
// refused with the problem and nothing written; a stale revision is refused
// with 409 hooks_changed.
func (a *App) Save(ctx context.Context, text, revision string) (Status, error) {
	file, err := a.hooks.Save(ctx, text, revision)
	switch {
	case errors.Is(err, drepo.ErrHooksChanged):
		return Status{}, apperror.NewCoded(409, "hooks_changed", "The file changed since you opened it.", err)
	case errors.Is(err, drepo.ErrHooksInvalid):
		extra := map[string]any{}
		if file.Problem != nil {
			problem := map[string]any{"message": file.Problem.Message}
			if file.Problem.Line > 0 {
				problem["line"] = file.Problem.Line
				problem["column"] = file.Problem.Column
			}
			extra["problem"] = problem
		}
		return Status{}, apperror.NewCodedExtra(400, "hooks_invalid", "The hooks file cannot run.", extra, err)
	case err != nil:
		return Status{}, err
	}
	return a.status(ctx, file), nil
}

func (a *App) status(ctx context.Context, file drepo.HooksFile) Status {
	out := Status{
		Path:     file.Path,
		Exists:   file.Exists,
		Text:     file.Text,
		Revision: file.Revision,
		Disabled: file.Set.Disabled,
		Hooks:    []Hook{},
		Ignored:  []Ignored{},
		Plugins:  []PluginHooks{},
	}
	if file.Problem != nil {
		out.Problem = &Problem{Message: file.Problem.Message, Line: file.Problem.Line, Column: file.Problem.Column}
	}
	out.Hooks = Rows(file.Set, a.lastRuns(), "")
	for _, ig := range file.Ignored {
		out.Ignored = append(out.Ignored, Ignored{Where: ig.Where, Why: ig.Why})
	}
	// The plugins' hooks run only while the owner's own file allows hooks at
	// all: a problem or the switch stops them too (ADR-0023 §9).
	if file.Problem == nil && !file.Set.Disabled {
		out.Plugins = a.pluginRows(ctx)
	}
	return out
}

// Rows maps one hook set to the rows Settings lists, in turn order, each with
// its last run looked up under the same source. source "" is the owner's
// file; a plugin id lists only the commands that plugin owns (ADR-0023 §9).
// Settings and the plugin view share this one mapping so they cannot drift.
func Rows(set valueobject.HookSet, last map[dservice.HookRunKey]dservice.HookRunRecord, source string) []Hook {
	out := []Hook{}
	for _, event := range enum.HookEvents() {
		for _, group := range set.Events[event] {
			for _, cmd := range group.Commands {
				if cmd.Source != source {
					continue
				}
				h := Hook{
					Event:   event.String(),
					Matcher: group.Matcher,
					Command: cmd.Command,
					Timeout: int(cmd.Timeout / time.Second),
				}
				if rec, ok := last[dservice.HookRunKey{Event: event, Matcher: group.Matcher, Command: cmd.Command, Source: cmd.Source}]; ok {
					h.Last = &Last{At: rec.At, DurationMs: rec.DurationMs, Outcome: string(rec.Outcome), Detail: rec.Detail}
				}
				out = append(out, h)
			}
		}
	}
	return out
}

// lastRuns answers the runner's remembered runs, nil without a runner.
func (a *App) lastRuns() map[dservice.HookRunKey]dservice.HookRunRecord {
	if a.runs == nil {
		return nil
	}
	return a.runs.LastRuns()
}

// pluginRows lists the plugins whose hooks run now, each with its rows.
func (a *App) pluginRows(ctx context.Context) []PluginHooks {
	rows := []PluginHooks{}
	if a.plugins == nil {
		return rows
	}
	list, err := a.plugins.PluginHookSets(ctx)
	if err != nil {
		slog.Warn("plugin hooks could not be listed for the hooks status", "error", err)
		return rows
	}
	last := a.lastRuns()
	for _, p := range list {
		rows = append(rows, PluginHooks{ID: p.ID, Name: p.Name, Hooks: Rows(p.Set, last, p.ID)})
	}
	return rows
}
