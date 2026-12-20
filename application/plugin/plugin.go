// Package appplugin coordinates plugin installation, state, and removal. It
// does not wire plugin components into turns; stage one owns acquisition and inventory.
package appplugin

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type Deps struct {
	Plugins      drepo.Plugin
	Marketplaces drepo.PluginMarketplace
	Files        drepo.PluginFiles
	Fetcher      dservice.PluginFetcher
	Secrets      drepo.SecretStore
	Now          func() time.Time
	Log          *slog.Logger
}

type App struct {
	plugins      drepo.Plugin
	marketplaces drepo.PluginMarketplace
	files        drepo.PluginFiles
	fetcher      dservice.PluginFetcher
	secrets      drepo.SecretStore
	now          func() time.Time
	log          *slog.Logger
}

func New(d Deps) *App {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	return &App{plugins: d.Plugins, marketplaces: d.Marketplaces, files: d.Files, fetcher: d.Fetcher, secrets: d.Secrets, now: now, log: log.With("component", "plugins")}
}

type MCPCommand struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
}

type ComponentView struct {
	Skills      []string        `json:"skills"`
	Commands    []string        `json:"commands"`
	Agents      []string        `json:"agents"`
	Hooks       []string        `json:"hooks"`
	MCPServers  []MCPServerView `json:"mcpServers"`
	UserConfig  []string        `json:"userConfig"`
	Unsupported []string        `json:"unsupported,omitempty"`
	Missing     []string        `json:"missing"`
}

type MCPServerView struct {
	Name        string   `json:"name"`
	RuntimeName string   `json:"runtimeName"`
	Type        string   `json:"type"`
	Command     string   `json:"command,omitempty"`
	Args        []string `json:"args,omitempty"`
	URL         string   `json:"url,omitempty"`
}

type MarketplaceEntryView struct {
	Name             string                   `json:"name"`
	Description      string                   `json:"description,omitempty"`
	Version          string                   `json:"version,omitempty"`
	Category         string                   `json:"category,omitempty"`
	Source           valueobject.PluginSource `json:"source"`
	Installable      bool                     `json:"installable"`
	Reason           string                   `json:"reason,omitempty"`
	Installed        bool                     `json:"installed"`
	InstalledVersion string                   `json:"installedVersion,omitempty"`
	Enabled          bool                     `json:"enabled"`
}

type MarketplaceView struct {
	Name      string                   `json:"name"`
	Source    valueobject.PluginSource `json:"source"`
	Revision  string                   `json:"revision,omitempty"`
	Problem   string                   `json:"problem,omitempty"`
	Entries   []MarketplaceEntryView   `json:"entries"`
	AddedAt   string                   `json:"addedAt"`
	UpdatedAt string                   `json:"updatedAt"`
}

type ConfigView struct {
	Key         string `json:"key"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"`
	Sensitive   bool   `json:"sensitive"`
	Required    bool   `json:"required"`
	Set         bool   `json:"set"`
	Value       string `json:"value,omitempty"`
	Default     string `json:"default,omitempty"`
	Missing     bool   `json:"missing"`
}

type View struct {
	ID          string                   `json:"id"`
	Name        string                   `json:"name"`
	Marketplace string                   `json:"marketplace"`
	Version     string                   `json:"version"`
	Format      string                   `json:"format"`
	Description string                   `json:"description,omitempty"`
	Source      valueobject.PluginSource `json:"source"`
	Enabled     bool                     `json:"enabled"`
	Problem     string                   `json:"problem,omitempty"`
	Components  ComponentView            `json:"components"`
	Config      []ConfigView             `json:"config,omitempty"`
	InstalledAt string                   `json:"installedAt"`
	UpdatedAt   string                   `json:"updatedAt"`
}

type EnableResult struct {
	View        View         `json:"view"`
	MCPCommands []MCPCommand `json:"mcpCommands"`
}

func (a *App) view(p *aggregate.Plugin) View {
	m := p.Manifest()
	v := View{ID: p.ID().String(), Name: m.Name, Marketplace: p.ID().Marketplace(), Version: p.Version(), Format: m.Format.String(),
		Description: m.Description, Source: p.Source(), Enabled: p.Enabled(), Problem: p.Problem(),
		InstalledAt: p.InstalledAt().UTC().Format(time.RFC3339Nano), UpdatedAt: p.UpdatedAt().UTC().Format(time.RFC3339Nano)}
	c := m.Components
	v.Components = ComponentView{Skills: append([]string(nil), c.Skills...), Commands: append([]string(nil), c.Commands...),
		Agents: append([]string(nil), c.Agents...), Hooks: append([]string(nil), c.Hooks...), Unsupported: append([]string(nil), c.Unsupported...),
		Missing: append([]string{}, c.Missing...)}
	for _, entry := range c.UserConfig {
		v.Components.UserConfig = append(v.Components.UserConfig, entry.Key)
	}
	names := make([]string, 0, len(c.MCPServers))
	for name := range c.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		server := c.MCPServers[name]
		v.Components.MCPServers = append(v.Components.MCPServers, MCPServerView{Name: name, RuntimeName: sanitizeMCPName(p.ID().Name() + "_" + name), Type: server.NormalizedType(), Command: server.Command, Args: append([]string(nil), server.Args...), URL: server.URL})
	}
	stored := valueobject.PluginConfigValues{}
	rows := []ConfigView{}
	for _, entry := range c.UserConfig {
		row := ConfigView{Key: entry.Key, Title: entry.Title, Description: entry.Description, Type: entry.NormalizedType(), Sensitive: entry.Sensitive, Required: entry.Required}
		if entry.Sensitive {
			if a.secrets != nil {
				if value, err := a.secrets.Get(context.Background(), drepo.PluginSecretKey(p.ID(), entry.Key)); err == nil {
					row.Set = true
					stored[entry.Key] = value
				} else if apperror.As(err).StatusCode() != 404 {
					a.log.Warn("plugin config secret unreadable", "plugin", p.ID().String(), "key", entry.Key, "error", err)
				}
			}
		} else {
			row.Default = entry.Default
			if value, ok := p.Config()[entry.Key]; ok {
				row.Set = true
				row.Value = value
				stored[entry.Key] = value
			}
		}
		rows = append(rows, row)
	}
	missing := map[string]bool{}
	for _, key := range m.MissingConfig(stored) {
		missing[key] = true
	}
	for i := range rows {
		rows[i].Missing = missing[rows[i].Key]
	}
	v.Config = append(v.Config, rows...)
	return v
}

func (a *App) marketplaceView(ctx context.Context, m *aggregate.PluginMarketplace) (MarketplaceView, error) {
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return MarketplaceView{}, err
	}
	installed := map[string]*aggregate.Plugin{}
	for _, p := range plugins {
		installed[p.ID().String()] = p
	}
	v := MarketplaceView{Name: m.Name(), Source: m.Source(), Revision: m.Revision(), Problem: m.Problem(),
		AddedAt: m.AddedAt().UTC().Format(time.RFC3339Nano), UpdatedAt: m.UpdatedAt().UTC().Format(time.RFC3339Nano), Entries: []MarketplaceEntryView{}}
	for _, entry := range m.Entries() {
		row := MarketplaceEntryView{Name: entry.Name, Description: entry.Description, Version: entry.Version, Category: entry.Category,
			Source: entry.Source, Installable: entry.Installable, Reason: entry.Reason}
		if p := installed[entry.Name+"@"+m.Name()]; p != nil {
			row.Installed, row.InstalledVersion, row.Enabled = true, p.Version(), p.Enabled()
		}
		v.Entries = append(v.Entries, row)
	}
	return v, nil
}

func (a *App) storeMarketplace(ctx context.Context, m *aggregate.PluginMarketplace, fetched string, revision string) error {
	dir, err := a.files.StoreMarketplace(ctx, fetched, m.Name())
	if err != nil {
		return err
	}
	name, entries, diags, err := a.files.ReadMarketplace(ctx, dir, m.Source())
	if err != nil {
		_ = a.files.RemoveMarketplace(ctx, m.Name())
		return err
	}
	if name != m.Name() {
		_ = a.files.RemoveMarketplace(ctx, m.Name())
		return apperror.New(409, "the marketplace manifest now names "+name+" — remove "+m.Name()+" first", nil)
	}
	for _, diag := range diags {
		a.log.Warn("plugin marketplace entry skipped", "marketplace", m.Name(), "diagnostic", diag)
	}
	m.Hydrate(dir, entries, "")
	m.SetRevision(revision, a.now())
	return a.marketplaces.Save(ctx, m)
}

// AddMarketplace fetches and stores a marketplace. Adding the same source is a refresh;
// the same name from another source is refused before anything is replaced.
func (a *App) AddMarketplace(ctx context.Context, src valueobject.PluginSource) (MarketplaceView, error) {
	if a.marketplaces == nil {
		return MarketplaceView{}, apperror.New(500, "plugin marketplace store is unavailable", nil)
	}
	fetched, revision, cleanup, err := a.fetcher.Fetch(ctx, src)
	if err != nil {
		return MarketplaceView{}, err
	}
	defer cleanup()
	name, _, _, err := a.files.ReadMarketplace(ctx, fetched, src)
	if err != nil {
		return MarketplaceView{}, err
	}
	now := a.now()
	var m *aggregate.PluginMarketplace
	existing, err := a.marketplaces.Get(ctx, name)
	if err == nil {
		if existing.Source() != src {
			return MarketplaceView{}, apperror.New(409, "plugin marketplace "+name+" is already added from another source", nil)
		}
		m = existing
	} else {
		if apperror.As(err).StatusCode() != 404 {
			return MarketplaceView{}, err
		}
		m, err = aggregate.NewPluginMarketplace(name, src, revision, now)
		if err != nil {
			return MarketplaceView{}, err
		}
	}
	if err := a.storeMarketplace(ctx, m, fetched, revision); err != nil {
		return MarketplaceView{}, err
	}
	stored, err := a.marketplaces.Get(ctx, name)
	if err != nil {
		return MarketplaceView{}, err
	}
	return a.marketplaceView(ctx, stored)
}

func (a *App) Marketplaces(ctx context.Context) ([]MarketplaceView, error) {
	list, err := a.marketplaces.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]MarketplaceView, 0, len(list))
	for _, m := range list {
		v, err := a.marketplaceView(ctx, m)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (a *App) Marketplace(ctx context.Context, name string) (MarketplaceView, error) {
	m, err := a.marketplaces.Get(ctx, name)
	if err != nil {
		return MarketplaceView{}, err
	}
	return a.marketplaceView(ctx, m)
}

func (a *App) RefreshMarketplace(ctx context.Context, name string) (MarketplaceView, error) {
	m, err := a.marketplaces.Get(ctx, name)
	if err != nil {
		return MarketplaceView{}, err
	}
	fetched, revision, cleanup, err := a.fetcher.Fetch(ctx, m.Source())
	if err != nil {
		return MarketplaceView{}, err
	}
	defer cleanup()
	fetchedName, _, _, err := a.files.ReadMarketplace(ctx, fetched, m.Source())
	if err != nil {
		return MarketplaceView{}, err
	}
	if fetchedName != name {
		return MarketplaceView{}, apperror.New(409, "the marketplace manifest now names "+fetchedName+" — remove "+name+" first", nil)
	}
	if err := a.storeMarketplace(ctx, m, fetched, revision); err != nil {
		return MarketplaceView{}, err
	}
	stored, err := a.marketplaces.Get(ctx, name)
	if err != nil {
		return MarketplaceView{}, err
	}
	return a.marketplaceView(ctx, stored)
}

func (a *App) RemoveMarketplace(ctx context.Context, name string) error {
	if _, err := a.marketplaces.Get(ctx, name); err != nil {
		return err
	}
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return err
	}
	var used []string
	for _, p := range plugins {
		if p.ID().Marketplace() == name {
			used = append(used, p.ID().String())
		}
	}
	if len(used) > 0 {
		return apperror.New(409, "plugin marketplace "+name+" is used by "+strings.Join(used, ", ")+" — uninstall them first", nil)
	}
	if err := a.files.RemoveMarketplace(ctx, name); err != nil {
		return err
	}
	return a.marketplaces.Delete(ctx, name)
}

func (a *App) InstallFromMarketplace(ctx context.Context, market, plugin string) (View, error) {
	m, err := a.marketplaces.Get(ctx, market)
	if err != nil {
		return View{}, err
	}
	for _, entry := range m.Entries() {
		if entry.Name != plugin {
			continue
		}
		if !entry.Installable {
			reason := entry.Reason
			if reason == "" {
				reason = "the entry is not installable"
			}
			return View{}, apperror.New(409, reason, nil)
		}
		return a.Install(ctx, entry.Source, market)
	}
	return View{}, apperror.New(404, "plugin marketplace entry not found", nil)
}

func (a *App) List(ctx context.Context) ([]View, error) {
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(plugins))
	for _, p := range plugins {
		out = append(out, a.view(p))
	}
	return out, nil
}

func (a *App) Get(ctx context.Context, id valueobject.PluginID) (View, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	return a.view(p), nil
}

// Install fetches, reads, caches, and records one plugin. Existing rows keep
// their enabled state; a new install starts disabled. Reinstalling means the
// same retained source — a different origin for the same id is a conflict
// before anything enters the cache.
func (a *App) Install(ctx context.Context, src valueobject.PluginSource, marketplace string) (View, error) {
	ready, err := a.fetchInstall(ctx, src, marketplace)
	if err != nil {
		return View{}, err
	}
	defer ready.cleanup()
	var old *aggregate.Plugin
	existing, err := a.plugins.Get(ctx, ready.id)
	if err == nil {
		old = existing
		if existing.Source() != src {
			return View{}, apperror.New(409, "plugin "+ready.id.String()+" is already installed from "+sourceSummary(existing.Source())+" — uninstall it first", nil)
		}
	} else if apperror.As(err).StatusCode() != 404 {
		return View{}, err
	}
	return a.storeInstall(ctx, ready, old)
}

func sourceSummary(src valueobject.PluginSource) string {
	if src.Kind == enum.PluginSourcePath {
		return src.Path
	}
	if src.Kind == enum.PluginSourceNPM {
		return src.Package + "@" + src.Version
	}
	out := src.URL
	if src.Ref != "" {
		out += " ref " + src.Ref
	}
	if src.SHA != "" {
		out += " sha " + src.SHA
	}
	if src.Subdir != "" {
		out += " path " + src.Subdir
	}
	return out
}

type installReady struct {
	src        valueobject.PluginSource
	id         valueobject.PluginID
	dir        string
	revision   string
	cleanup    func()
	manifest   valueobject.PluginManifest
	version    string
	fallback   string
	revisionID bool
}

// fetchInstall performs only the parts before cache mutation: fetch, manifest
// normalization, identity, and the version decision. Install and Update share
// those decisions but apply different conflict and no-op rules after them.
func (a *App) fetchInstall(ctx context.Context, src valueobject.PluginSource, marketplace string) (installReady, error) {
	if marketplace == "" {
		marketplace = "direct"
	}
	if err := src.Validate(); err != nil {
		return installReady{}, apperror.New(400, "invalid plugin source", err)
	}
	dir, revision, cleanup, err := a.fetcher.Fetch(ctx, src)
	if err != nil {
		return installReady{}, apperror.New(502, "could not fetch plugin", err)
	}
	ready := installReady{src: src, dir: dir, revision: revision, cleanup: cleanup}
	ready.fallback = fallbackName(src, dir)
	manifest, err := a.files.Read(ctx, dir, ready.fallback)
	if err != nil {
		cleanup()
		return installReady{}, apperror.New(400, "could not read plugin", err)
	}
	// A direct install of a marketplace root would silently become a different
	// package (the root's stray skills, not the marketplace's plugins) — refuse
	// it so the owner adds the marketplace instead. Installs reached through a
	// marketplace entry name their market and skip this check.
	if manifest.Format == enum.PluginFormatBare && marketplace == "direct" {
		name, entries, _, marketErr := a.files.ReadMarketplace(ctx, dir, src)
		switch {
		case marketErr == nil:
			cleanup()
			return installReady{}, apperror.NewCoded(409, "plugin_source_is_marketplace",
				fmt.Sprintf("%s is a marketplace (%s) with %d plugin(s), not a plugin package — add it under Marketplaces instead", sourceSummary(src), name, len(entries)), nil)
		case !errors.Is(marketErr, drepo.ErrPluginMarketplaceNotFound):
			cleanup()
			return installReady{}, apperror.NewCoded(409, "plugin_source_is_marketplace",
				fmt.Sprintf("%s has a marketplace manifest that could not be read: %s", sourceSummary(src), marketErr), nil)
		}
	}
	id, err := valueobject.NewPluginID(manifest.Name, marketplace)
	if err != nil {
		cleanup()
		return installReady{}, apperror.New(400, "invalid plugin identity", err)
	}
	version := manifest.Version
	if version == "" && len(revision) >= 12 {
		version = revision[:12]
		ready.revisionID = true
	}
	if version == "" {
		version = "local"
	}
	ready.id, ready.manifest, ready.version = id, manifest, version
	return ready, nil
}

// storeInstall is the cache-and-record half of an install. old is nil for a
// new id; a reinstall carries the old row only so its enabled state and first
// install timestamp survive.
func (a *App) storeInstall(ctx context.Context, ready installReady, old *aggregate.Plugin) (View, error) {
	installDir, err := a.files.Store(ctx, ready.dir, ready.id, ready.version)
	if err != nil {
		return View{}, apperror.New(400, "could not store plugin", err)
	}
	now := a.now()
	p, err := aggregate.NewPlugin(ready.id, ready.version, ready.src, now)
	if err != nil {
		return View{}, apperror.New(400, "invalid plugin", err)
	}
	if old != nil {
		p.HydrateState(old.Enabled(), old.InstalledAt(), now)
		p.SetInstalled(ready.version, now)
		p.SetConfig(old.Config())
	}
	stored, err := a.files.Read(ctx, installDir, ready.fallback)
	if err != nil {
		return View{}, apperror.New(500, "stored plugin is unreadable", err)
	}
	p.Hydrate(installDir, stored, "")
	if err := a.plugins.Save(ctx, p); err != nil {
		return View{}, err
	}
	return a.view(p), nil
}

func fallbackName(src valueobject.PluginSource, dir string) string {
	base := filepath.Base(filepath.Clean(dir))
	if src.Subdir != "" && base != "." && base != string(filepath.Separator) {
		return strings.ToLower(base)
	}
	if src.URL != "" {
		base = filepath.Base(strings.TrimSuffix(src.URL, "/"))
		base = strings.TrimSuffix(base, ".git")
		return strings.ToLower(base)
	}
	return strings.ToLower(base)
}

// configValues resolves stored sensitive and non-sensitive values, then fills
// defaults for keys with no stored value. Missing secrets are empty with a
// warning; a vault failure is a projection failure, not a silent insecure launch.
func (a *App) configValues(ctx context.Context, p *aggregate.Plugin) (valueobject.PluginConfigValues, map[string]bool, error) {
	values := valueobject.PluginConfigValues{}
	secret := map[string]bool{}
	for _, entry := range p.Manifest().Components.UserConfig {
		secret[entry.Key] = entry.Sensitive
		stored := ""
		has := false
		if entry.Sensitive {
			if a.secrets == nil {
				return nil, nil, apperror.New(500, "plugin secret store is unavailable", nil)
			}
			value, err := a.secrets.Get(context.Background(), drepo.PluginSecretKey(p.ID(), entry.Key))
			if err == nil {
				stored, has = value, true
			} else if apperror.As(err).StatusCode() == 404 {
				a.log.Warn("plugin config secret missing", "plugin", p.ID().String(), "key", entry.Key)
			} else {
				return nil, nil, err
			}
		} else if value, ok := p.Config()[entry.Key]; ok {
			stored, has = value, true
		}
		if !has && entry.Default != "" {
			stored, has = entry.Default, true
		}
		if has {
			values[entry.Key] = stored
		}
	}
	return values, secret, nil
}

func (a *App) pluginVars(ctx context.Context, p *aggregate.Plugin) (valueobject.PluginVars, error) {
	data, err := a.files.DataDir(p.ID())
	if err != nil {
		return valueobject.PluginVars{}, err
	}
	config, secret, err := a.configValues(ctx, p)
	if err != nil {
		return valueobject.PluginVars{}, err
	}
	return valueobject.PluginVars{Root: p.Dir(), Data: data, Config: config, Secret: secret}, nil
}

// Configure edits user-config values. Sensitive values live only in the
// secret store; the relational row carries the non-sensitive subset.
func (a *App) Configure(ctx context.Context, id valueobject.PluginID, set map[string]string, unset []string) (View, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	declared := map[string]valueobject.PluginUserConfig{}
	for _, entry := range p.Manifest().Components.UserConfig {
		declared[entry.Key] = entry
	}
	for key := range set {
		if _, ok := declared[key]; !ok {
			return View{}, apperror.New(400, "unknown plugin config key "+key, nil)
		}
	}
	for _, key := range unset {
		if _, ok := declared[key]; !ok {
			return View{}, apperror.New(400, "unknown plugin config key "+key, nil)
		}
	}
	merged := valueobject.PluginConfigValues{}
	maps.Copy(merged, p.Config())
	for _, entry := range p.Manifest().Components.UserConfig {
		if !entry.Sensitive {
			continue
		}
		if a.secrets == nil {
			return View{}, apperror.New(500, "plugin secret store is unavailable", nil)
		}
		value, err := a.secrets.Get(ctx, drepo.PluginSecretKey(id, entry.Key))
		if err == nil {
			merged[entry.Key] = value
		} else if apperror.As(err).StatusCode() != 404 {
			return View{}, err
		}
	}
	maps.Copy(merged, set)
	for _, key := range unset {
		delete(merged, key)
	}
	if err := p.Manifest().CheckConfig(merged); err != nil {
		return View{}, apperror.New(400, err.Error(), err)
	}
	rowConfig := valueobject.PluginConfigValues{}
	for key, value := range merged {
		entry := declared[key]
		if entry.Sensitive {
			if err := a.secrets.Set(ctx, drepo.PluginSecretKey(id, key), value); err != nil {
				return View{}, err
			}
			continue
		}
		rowConfig[key] = value
	}
	for _, entry := range p.Manifest().Components.UserConfig {
		if entry.Sensitive {
			if _, ok := merged[entry.Key]; !ok {
				if err := a.secrets.Delete(ctx, drepo.PluginSecretKey(id, entry.Key)); err != nil && apperror.As(err).StatusCode() != 404 {
					return View{}, err
				}
			}
		}
	}
	p.SetConfig(rowConfig)
	p.Touch(a.now())
	if err := a.plugins.Save(ctx, p); err != nil {
		return View{}, err
	}
	return a.view(p), nil
}

// SkillDirs projects every enabled, healthy plugin's skill scan roots. The
// manifest reader carries Single explicitly, so a container root can never be
// mistaken for the root-SKILL.md single-skill package.
func (a *App) SkillDirs(ctx context.Context) ([]drepo.PluginSkillDir, error) {
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []drepo.PluginSkillDir
	for _, p := range plugins {
		if !p.Enabled() || p.Problem() != "" {
			continue
		}
		vars, err := a.pluginVars(ctx, p)
		if err != nil {
			return nil, err
		}
		var commands []string
		for _, rel := range p.Manifest().Components.Commands {
			commands = append(commands, filepath.Join(p.Dir(), filepath.FromSlash(rel)))
		}
		for i, root := range p.Manifest().Components.SkillRoots {
			entry := drepo.PluginSkillDir{
				Plugin: p.ID().Name(),
				Dir:    filepath.Join(p.Dir(), filepath.FromSlash(root.Dir)),
				Single: root.Single,
				Vars:   vars.ForText(),
			}
			if i == 0 {
				entry.Commands = commands
			}
			out = append(out, entry)
		}
		if len(p.Manifest().Components.SkillRoots) == 0 && len(commands) > 0 {
			out = append(out, drepo.PluginSkillDir{Plugin: p.ID().Name(), Commands: commands, Vars: vars.ForText()})
		}
	}
	return out, nil
}

// MCPServers projects enabled, healthy plugin servers into the same aggregate
// the owner's servers use. IDs are deterministic projections of plugin id and
// server name so the runtime's diff does not flap across calls.
func (a *App) MCPServers(ctx context.Context) ([]aggregate.MCPServer, error) {
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []aggregate.MCPServer
	for _, p := range plugins {
		if !p.Enabled() || p.Problem() != "" {
			continue
		}
		vars, err := a.pluginVars(ctx, p)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(p.Manifest().Components.MCPServers))
		for name := range p.Manifest().Components.MCPServers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, serverName := range names {
			launched := p.Manifest().Components.MCPServers[serverName].Launch(vars, os.Environ())
			var transport enum.MCPTransport
			switch launched.NormalizedType() {
			case "stdio":
				transport = enum.MCPStdio
			case "http", "streamable-http":
				transport = enum.MCPHTTP
			case "sse":
				transport = enum.MCPSSE
			default:
				a.log.Warn("plugin MCP server skipped", "plugin", p.ID().String(), "server", serverName, "transport", launched.NormalizedType(), "reason", "unknown transport")
				continue
			}
			fullName := p.ID().Name() + "_" + serverName
			name := sanitizeMCPName(fullName)
			sum := sha1.Sum([]byte(p.ID().String() + "\x00" + serverName))
			id := "mcp_plg" + hex.EncodeToString(sum[:])[:20]
			server, err := aggregate.NewMCPServer(id, name, a.now())
			if err != nil {
				a.log.Warn("plugin MCP server skipped", "plugin", p.ID().String(), "server", serverName, "name", name, "error", err)
				continue
			}
			if transport == enum.MCPStdio {
				err = server.SetStdio(launched.Command, launched.Args, launched.Env)
			} else {
				err = server.SetRemote(transport, launched.URL, launched.Headers)
			}
			if err != nil {
				a.log.Warn("plugin MCP server skipped", "plugin", p.ID().String(), "server", serverName, "name", name, "error", err)
				continue
			}
			server.SetEnabled(true)
			server.Restore(p.UpdatedAt(), p.UpdatedAt())
			out = append(out, *server)
		}
	}
	return out, nil
}

func sanitizeMCPName(full string) string {
	full = strings.ToLower(full)
	var b strings.Builder
	for _, r := range full {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	name := b.String()
	if len(name) <= 32 {
		return name
	}
	sum := sha1.Sum([]byte(name))
	return name[:23] + "_" + hex.EncodeToString(sum[:])[:8]
}

func (a *App) Enable(ctx context.Context, id valueobject.PluginID) (EnableResult, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return EnableResult{}, err
	}
	if p.Problem() != "" {
		return EnableResult{}, apperror.New(409, p.Problem()+" — reinstall or update it first", nil)
	}
	values, _, err := a.configValues(ctx, p)
	if err != nil {
		return EnableResult{}, err
	}
	if missing := p.Manifest().MissingConfig(values); len(missing) > 0 {
		return EnableResult{}, apperror.New(409, "set "+strings.Join(missing, ", ")+" first — nusashell plugin config "+id.String()+" KEY=VALUE", nil)
	}
	p.Enable()
	p.Touch(a.now())
	if err := a.plugins.Save(ctx, p); err != nil {
		return EnableResult{}, err
	}
	result := EnableResult{View: a.view(p)}
	names := make([]string, 0, len(p.Manifest().Components.MCPServers))
	for name := range p.Manifest().Components.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		server := p.Manifest().Components.MCPServers[name]
		if server.NormalizedType() == "stdio" && server.Command != "" {
			result.MCPCommands = append(result.MCPCommands, MCPCommand{Name: name, Command: server.Command, Args: append([]string(nil), server.Args...)})
		}
	}
	return result, nil
}

func (a *App) Disable(ctx context.Context, id valueobject.PluginID) (View, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	p.Disable()
	p.Touch(a.now())
	if err := a.plugins.Save(ctx, p); err != nil {
		return View{}, err
	}
	return a.view(p), nil
}

func (a *App) Uninstall(ctx context.Context, id valueobject.PluginID, keepData bool) error {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := a.files.Remove(ctx, id, keepData); err != nil {
		return err
	}
	if err := a.plugins.Delete(ctx, id); err != nil {
		return err
	}
	if a.secrets != nil {
		for _, entry := range p.Manifest().Components.UserConfig {
			if !entry.Sensitive {
				continue
			}
			if err := a.secrets.Delete(ctx, drepo.PluginSecretKey(id, entry.Key)); err != nil && apperror.As(err).StatusCode() != 404 {
				return err
			}
		}
	}
	return nil
}

// Update reinstalls from the stored origin. The fetched package's identity is
// checked before the cache moves; a git install whose revision-derived version
// is unchanged is a no-op before Store as well.
func (a *App) Update(ctx context.Context, id valueobject.PluginID) (View, bool, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return View{}, false, err
	}
	ready, err := a.fetchInstall(ctx, p.Source(), id.Marketplace())
	if err != nil {
		return View{}, false, err
	}
	defer ready.cleanup()
	if ready.id != id {
		return View{}, false, apperror.New(409, "the source now names plugin "+ready.id.String()+" — uninstall "+id.String()+" and install it", nil)
	}
	if p.Source().Kind == enum.PluginSourceGit && ready.revisionID && ready.version == p.Version() {
		return a.view(p), true, nil
	}
	view, err := a.storeInstall(ctx, ready, p)
	return view, false, err
}
