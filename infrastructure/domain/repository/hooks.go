package repository

import (
	"context"
	"errors"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrHooksChanged refuses a hook-file save whose revision is stale: someone
// wrote the file since it was read, and overwriting it would drop their edit.
var ErrHooksChanged = errors.New("the hooks file changed since it was read")

// ErrHooksInvalid refuses to write text that runs no hook: the problem rides
// the file Save answers beside it, and nothing is written.
var ErrHooksInvalid = errors.New("the hooks file has a problem")

// HookIgnored is one part of the owner's hook file NusaShell keeps but does
// not use (ADR-0023 §1): an unknown event, handler type, or field, with where
// it sits and why it does not run.
type HookIgnored struct {
	Where string
	Why   string
}

// HookProblem names why the owner's hook file runs no hook at all
// (ADR-0023 §2): text that is not JSON (with line and column), a matcher that
// is not a regular expression, or a command with nothing in it.
type HookProblem struct {
	Message string
	Line    int
	Column  int
}

// HooksFile is the owner's hook file as one read saw it: the exact text, the
// set parsed out of it, the parts kept but not used, and the problem that
// stops every hook from running. A missing file is an empty set with no
// problem.
type HooksFile struct {
	Path     string
	Exists   bool
	Text     string
	Revision string
	Set      valueobject.HookSet
	Ignored  []HookIgnored
	Problem  *HookProblem
}

// Hooks is the owner's hook file <storage>/hooks.json (ADR-0023 §1): one
// JSON document, read whole, saved atomically with the owner's text exactly
// as sent.
type Hooks interface {
	// Load reads and parses the file. A missing file answers an empty set
	// and no problem.
	Load(ctx context.Context) (HooksFile, error)
	// Save writes text exactly as sent and answers the parsed file it wrote.
	// revision is the one the caller read; a file that moved since is refused
	// with ErrHooksChanged, and text with a problem is refused with
	// ErrHooksInvalid and nothing written.
	Save(ctx context.Context, text, revision string) (HooksFile, error)
	// Parse parses text without touching storage: the preview Save validates
	// against.
	Parse(text string) HooksFile
}

// TurnHooks answers the hook set one turn runs from (ADR-0023 §2, §9): the
// owner's file composed with the plugins whose hooks the owner allowed. Nil
// in a composition runs no hook. *apphooks.App satisfies it.
type TurnHooks interface {
	// TurnSet reads the hooks a turn starting now runs. A file that cannot
	// be read is an error; a file with a problem and a disabled file answer
	// a set that matches nothing.
	TurnSet(ctx context.Context) (valueobject.HookSet, error)
}

// PluginHookSet is one plugin whose hooks run now (ADR-0023 §9): its id and
// display name, and the commands it contributes — each stamped with the
// plugin as its Source and its variables as its environment.
type PluginHookSet struct {
	ID   string
	Name string
	Set  valueobject.HookSet
}

// PluginHookSets is the plugin projection the hook composition reads
// (ADR-0023 §9). *appplugin.App satisfies it.
type PluginHookSets interface {
	// HookSets answers the hooks of every plugin that may run now — enabled,
	// healthy, and allowed for the files it has — as one set, owner-free.
	HookSets(ctx context.Context) (valueobject.HookSet, error)
	// PluginHookSets answers the same plugins one entry each, in id order,
	// for the Settings status. A plugin that cannot be read is skipped.
	PluginHookSets(ctx context.Context) ([]PluginHookSet, error)
}
