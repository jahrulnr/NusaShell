package appplugin

import (
	"context"
	"strings"

	apphooks "github.com/jahrulnr/nusashell/application/hooks"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// The states a plugin's hooks show in (ADR-0023 §9): off when the owner
// allowed none, allowed when the answer is for the files the package has
// now, and changed when an answer exists but the files moved since.
const (
	hooksStateOff     = "off"
	hooksStateAllowed = "allowed"
	hooksStateChanged = "changed"
)

// What the owner is told when a plugin's hooks cannot be allowed as asked.
const (
	pluginHooksNoneDetail    = "This plugin has no hooks NusaShell can run."
	pluginHooksChangedDetail = "The plugin's files changed since you opened this. Read the commands again."
)

// HooksView is a plugin's hook documents as the owner sees them (ADR-0023
// §9): the approval state, the content digest the answer holds for, the
// commands in the rows Settings lists hooks in, and the parts kept but not
// used. Items and Ignored are always arrays.
type HooksView struct {
	State   string             `json:"state"`
	Digest  string             `json:"digest"`
	Items   []apphooks.Hook    `json:"items"`
	Ignored []apphooks.Ignored `json:"ignored"`
	Problem string             `json:"problem,omitempty"`
}

// hooksView projects a package's hooks when it ships any hook file or inline
// hooks: what would run, under which state, and what the documents declare
// that NusaShell does not use. Nil when the package declares no hooks at all.
func (a *App) hooksView(ctx context.Context, p *aggregate.Plugin) *HooksView {
	components := p.Manifest().Components
	if len(components.Hooks) == 0 && len(components.HooksInline) == 0 {
		return nil
	}
	v := &HooksView{State: hooksStateOff, Items: []apphooks.Hook{}, Ignored: []apphooks.Ignored{}}
	// The view reads the digest before the commands on purpose: a file that
	// changes in between leaves the view holding the older digest beside the
	// newer commands, so an allow with what the owner read ends in 409
	// plugin_hooks_changed instead of granting what they never saw. The turn
	// composition reads them the other way round — see PluginHookSets.
	digest, err := a.files.Digest(ctx, p.Dir())
	if err != nil {
		v.Problem = "the plugin's files could not be read for a digest: " + err.Error()
		return v
	}
	v.Digest = digest
	parsed, err := a.files.ReadHooks(ctx, p.Dir(), components)
	if err != nil {
		v.Problem = "the plugin's hooks could not be read: " + err.Error()
		return v
	}
	for _, ig := range parsed.Ignored {
		v.Ignored = append(v.Ignored, apphooks.Ignored{Where: ig.Where, Why: ig.Why})
	}
	if parsed.Problem != nil {
		v.Problem = parsed.Problem.Message
		return v
	}
	items := apphooks.Rows(stampPluginSet(parsed.Set, p.ID().String(), nil), a.lastRuns(), p.ID().String())
	if len(items) == 0 {
		v.Problem = pluginHooksNoneDetail
		return v
	}
	v.Items = items
	switch {
	case p.HooksApproved() == "":
		v.State = hooksStateOff
	case p.HooksAllowed(digest):
		v.State = hooksStateAllowed
	default:
		v.State = hooksStateChanged
	}
	return v
}

// AllowHooks records the owner's answer for a plugin's hooks (ADR-0023 §9):
// digest is the content digest the owner read the commands for. It works
// while the plugin is off — the hooks run when it is on. A plugin with a
// problem or no runnable hook refuses with 409 plugin_hooks_none, a digest
// that is no longer the package's with 409 plugin_hooks_changed, and an empty
// digest with 400.
func (a *App) AllowHooks(ctx context.Context, id valueobject.PluginID, digest string) (View, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	if p.Problem() != "" {
		return View{}, apperror.New(409, p.Problem()+" — reinstall or update it first", nil)
	}
	parsed, herr := a.files.ReadHooks(ctx, p.Dir(), p.Manifest().Components)
	if herr != nil || parsed.Problem != nil || !hasHookCommands(parsed.Set) {
		return View{}, apperror.NewCoded(409, "plugin_hooks_none", pluginHooksNoneDetail, herr)
	}
	current, err := a.files.Digest(ctx, p.Dir())
	if err != nil {
		return View{}, apperror.New(500, "the plugin's files could not be read for a digest", err)
	}
	if strings.TrimSpace(digest) == "" {
		return View{}, apperror.New(400, "a digest is required to allow a plugin's hooks", nil)
	}
	if digest != current {
		return View{}, apperror.NewCoded(409, "plugin_hooks_changed", pluginHooksChangedDetail, nil)
	}
	p.AllowHooks(current)
	p.Touch(a.now())
	if err := a.plugins.Save(ctx, p); err != nil {
		return View{}, err
	}
	return a.view(p), nil
}

// StopHooks withdraws the answer: the plugin's hooks run no more until the
// owner allows them again. It is idempotent.
func (a *App) StopHooks(ctx context.Context, id valueobject.PluginID) (View, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	p.StopHooks()
	p.Touch(a.now())
	if err := a.plugins.Save(ctx, p); err != nil {
		return View{}, err
	}
	return a.view(p), nil
}

// PluginHookSets projects the plugins whose hooks may run now (ADR-0023 §9):
// enabled, healthy, allowed for the digest their files hash to today, and
// parsing clean. A plugin with no answer is skipped before any digest or
// parse — most installs have none — and one plugin that cannot be read is
// logged and skipped rather than failing the rest.
func (a *App) PluginHookSets(ctx context.Context) ([]drepo.PluginHookSet, error) {
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []drepo.PluginHookSet
	for _, p := range plugins {
		if !p.Enabled() || p.Problem() != "" || p.HooksApproved() == "" {
			continue
		}
		// The commands are read before the digest on purpose: a file that
		// changes in between moves the digest off the approved one, so the
		// new commands cannot run under the owner's old answer. (hooksView
		// reads them the other way round, where a change must end in 409 on
		// allow.)
		parsed, err := a.files.ReadHooks(ctx, p.Dir(), p.Manifest().Components)
		if err != nil {
			a.log.Warn("plugin hooks skipped: the hook documents could not be read", "plugin", p.ID().String(), "error", err)
			continue
		}
		if parsed.Problem != nil {
			a.log.Warn("plugin hooks skipped: a hook document has a problem", "plugin", p.ID().String(), "problem", parsed.Problem.Message)
			continue
		}
		if !hasHookCommands(parsed.Set) {
			continue
		}
		digest, err := a.files.Digest(ctx, p.Dir())
		if err != nil {
			a.log.Warn("plugin hooks skipped: the package digest could not be read", "plugin", p.ID().String(), "error", err)
			continue
		}
		if !p.HooksAllowed(digest) {
			continue
		}
		vars, err := a.pluginVars(ctx, p)
		if err != nil {
			a.log.Warn("plugin hooks skipped: the plugin's variables could not be read", "plugin", p.ID().String(), "error", err)
			continue
		}
		out = append(out, drepo.PluginHookSet{
			ID:   p.ID().String(),
			Name: p.Manifest().Name,
			Set:  stampPluginSet(parsed.Set, p.ID().String(), vars.Env()),
		})
	}
	return out, nil
}

// HookSets is every plugin whose hooks run now as one set for the turn
// composition (ADR-0023 §9), in id order: the owner's hooks come before it.
func (a *App) HookSets(ctx context.Context) (valueobject.HookSet, error) {
	list, err := a.PluginHookSets(ctx)
	if err != nil {
		return valueobject.HookSet{}, err
	}
	out := valueobject.HookSet{Events: map[enum.HookEvent][]valueobject.HookGroup{}}
	for _, p := range list {
		out = out.With(p.Set)
	}
	return out, nil
}

// lastRuns answers the runner's remembered runs; nil without a runner.
func (a *App) lastRuns() map[dservice.HookRunKey]dservice.HookRunRecord {
	if a.runs == nil {
		return nil
	}
	return a.runs.LastRuns()
}

// stampPluginSet marks every command of a parsed plugin set with the plugin
// that owns it and the environment it runs with (ADR-0023 §9). The set is the
// parser's own fresh copy, so stamping it in place changes nothing shared.
func stampPluginSet(set valueobject.HookSet, source string, env map[string]string) valueobject.HookSet {
	for _, groups := range set.Events {
		for gi := range groups {
			for ci := range groups[gi].Commands {
				groups[gi].Commands[ci].Source = source
				groups[gi].Commands[ci].Env = env
			}
		}
	}
	return set
}

// hasHookCommands reports whether a parsed set runs anything at all.
func hasHookCommands(set valueobject.HookSet) bool {
	if set.Disabled {
		return false
	}
	for _, groups := range set.Events {
		for _, group := range groups {
			if len(group.Commands) > 0 {
				return true
			}
		}
	}
	return false
}
