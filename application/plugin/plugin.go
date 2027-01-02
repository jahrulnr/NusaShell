// Package appplugin coordinates plugin installation, state, and removal. It
// does not wire plugin components into turns; stage one owns acquisition and inventory.
package appplugin

import (
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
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
	// Registry asks the marketplaces that are services; nil offers none.
	Registry dservice.PluginRegistry
	Secrets  drepo.SecretStore
	// Accounts stores the named accounts of account-scoped plugins; nil
	// leaves account endpoints unavailable.
	Accounts drepo.PluginAccounts
	// Recommended is the marketplace embedded in the binary; nil means this
	// build ships none. LookPath and GOOS decide which entry requirements this
	// machine meets; tests inject both.
	Recommended fs.FS
	LookPath    func(string) (string, error)
	GOOS        string
	Now         func() time.Time
	Log         *slog.Logger
	// Programs installs the pinned program a builtin plugin's nusashell
	// block declares; nil disables program support (tests).
	Programs dservice.PluginProgramInstaller
	// Checker runs the manifest's settings check; nil disables checks.
	Checker dservice.PluginChecker
	// Environment resolves the host environment plugin launch templates
	// expand against; nil uses the process environment.
	Environment dservice.CommandEnvironment
	// Runs answers each hook's last run for the hooks view; nil reads as
	// never run.
	Runs dservice.HookRunner
	// Tools installs the runtimes plugin servers start with; nil offers none.
	Tools dservice.ToolInstaller
}

type App struct {
	plugins      drepo.Plugin
	marketplaces drepo.PluginMarketplace
	files        drepo.PluginFiles
	fetcher      dservice.PluginFetcher
	registry     dservice.PluginRegistry
	secrets      drepo.SecretStore
	accounts     drepo.PluginAccounts
	recommended  fs.FS
	lookPath     func(string) (string, error)
	goos         string
	now          func() time.Time
	log          *slog.Logger
	onChanged    func(context.Context)
	programs     dservice.PluginProgramInstaller
	checker      dservice.PluginChecker
	environment  dservice.CommandEnvironment
	runs         dservice.HookRunner
	tools        dservice.ToolInstaller
	jobsMu       sync.Mutex
	jobs         map[string]*programJob
	programWarn  map[string]bool
	// accountsMu serializes account mutations — merge, check, vault stage,
	// and row commit — so concurrent writes cannot lose each other's keys.
	// Read paths never take it; the runtime reload runs after it releases.
	accountsMu sync.Mutex
	// releasesMu serializes what is kept about the plugins of a registry.
	releasesMu sync.Mutex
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
	lookPath := d.LookPath
	if lookPath == nil {
		lookPath = func(string) (string, error) { return "", nil }
	}
	goos := d.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	return &App{plugins: d.Plugins, marketplaces: d.Marketplaces, files: d.Files, fetcher: d.Fetcher, registry: d.Registry, secrets: d.Secrets,
		accounts: d.Accounts, recommended: d.Recommended, lookPath: lookPath, goos: goos, now: now, log: log.With("component", "plugins"),
		programs: d.Programs, checker: d.Checker, environment: d.Environment, runs: d.Runs, tools: d.Tools, programWarn: map[string]bool{}}
}

// UseServersChanged registers the reload the MCP runtime needs after a
// plugin mutation that can change the contributed server set — the same
// shape as computer.UseReload. serve wires it to mcpServers.Reload.
func (a *App) UseServersChanged(reload func(context.Context)) {
	a.onChanged = reload
}

// serversChanged tells the runtime the contributed set may differ; it runs
// after the store write succeeded, so the reload reads the new state.
func (a *App) serversChanged(ctx context.Context) {
	if a.onChanged != nil {
		a.onChanged(ctx)
	}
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
	Address     string   `json:"address,omitempty"`
	ThreadEnv   string   `json:"threadEnv,omitempty"`
	// Needs is the program this machine lacks to start the server: what its
	// command, or the runner behind it, belongs to.
	Needs *MissingProgram `json:"needs,omitempty"`
}

// MissingProgram is a program a plugin's server starts with that is not on this
// machine. Tool names the runtime NusaShell can offer to install ("node" or
// "uv"); it is empty for a program only the owner can get.
type MissingProgram struct {
	Command string `json:"command"`
	Tool    string `json:"tool,omitempty"`
}

// MissingNeed is one requirement this machine does not meet, with the plain
// words for fixing it.
type MissingNeed struct {
	Name string `json:"name"`
	Hint string `json:"hint,omitempty"`
}

type MarketplaceEntryView struct {
	Name             string                   `json:"name"`
	Title            string                   `json:"title,omitempty"`
	Description      string                   `json:"description,omitempty"`
	Version          string                   `json:"version,omitempty"`
	Category         string                   `json:"category,omitempty"`
	Publisher        string                   `json:"publisher,omitempty"`
	Homepage         string                   `json:"homepage,omitempty"`
	Source           valueobject.PluginSource `json:"source"`
	Needs            []valueobject.PluginNeed `json:"needs,omitempty"`
	Installable      bool                     `json:"installable"`
	Reason           string                   `json:"reason,omitempty"`
	Unchecked        bool                     `json:"unchecked,omitempty"`
	Limit            string                   `json:"limit,omitempty"`
	Tier             string                   `json:"tier,omitempty"`
	Notes            []string                 `json:"notes,omitempty"`
	Ref              string                   `json:"ref,omitempty"`
	Downloads        int64                    `json:"downloads,omitempty"`
	Scan             *valueobject.PluginScan  `json:"scan,omitempty"`
	Missing          []MissingNeed            `json:"missing,omitempty"`
	Installed        bool                     `json:"installed"`
	InstalledVersion string                   `json:"installedVersion,omitempty"`
	Enabled          bool                     `json:"enabled"`
	UpdateAvailable  bool                     `json:"updateAvailable"`
	OtherInstalls    []string                 `json:"otherInstalls,omitempty"`
	// Program describes the pinned program a builtin entry needs; nil for
	// entries without a nusashell program block.
	Program *ProgramEntryView `json:"program,omitempty"`
}

// ProgramEntryView is the marketplace card's program summary: what the
// pinned program is and the size of this machine's build (0 when the
// manifest pins none for it — the entry is then not installable).
type ProgramEntryView struct {
	Title    string `json:"title,omitempty"`
	Version  string `json:"version"`
	License  string `json:"license,omitempty"`
	Homepage string `json:"homepage,omitempty"`
	Size     int64  `json:"size"`
}

// MarketplaceView is one marketplace. Entries are the embedded catalog's: an
// added one may hold thousands, so it answers how many there are, how many of them
// run here (Usable) and how many of those with a limit, and the rest is paged
// through EntryPage. Live marks a registry, which NusaShell asks and does not
// count.
type MarketplaceView struct {
	Name      string                   `json:"name"`
	Builtin   bool                     `json:"builtin,omitempty"`
	Live      bool                     `json:"live,omitempty"`
	Source    valueobject.PluginSource `json:"source"`
	Revision  string                   `json:"revision,omitempty"`
	Problem   string                   `json:"problem,omitempty"`
	Entries   []MarketplaceEntryView   `json:"entries,omitempty"`
	Total     int                      `json:"total"`
	Usable    int                      `json:"usable"`
	Limited   int                      `json:"limited,omitempty"`
	AddedAt   string                   `json:"addedAt,omitempty"`
	UpdatedAt string                   `json:"updatedAt,omitempty"`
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
	ID   string `json:"id"`
	Name string `json:"name"`
	// Title is the recommended catalog's display name; empty for plugins
	// installed from anywhere else.
	Title       string                   `json:"title,omitempty"`
	Marketplace string                   `json:"marketplace"`
	Version     string                   `json:"version"`
	Format      string                   `json:"format"`
	Description string                   `json:"description,omitempty"`
	Source      valueobject.PluginSource `json:"source"`
	Enabled     bool                     `json:"enabled"`
	Problem     string                   `json:"problem,omitempty"`
	// Catalog is what the plugin's marketplace says about it now.
	Catalog    *CatalogView  `json:"catalog,omitempty"`
	Components ComponentView `json:"components"`
	Config     []ConfigView  `json:"config,omitempty"`
	// Program reports the pinned program a builtin package's nusashell
	// block needs; nil for every other plugin.
	Program *ProgramView `json:"program,omitempty"`
	// Presets is the manifest's provider presets for its settings,
	// sent as data for the client to offer.
	Presets *valueobject.PluginPresets `json:"presets,omitempty"`
	// RequiredWhen is the app block's conditional requirements, sent as
	// data so the client can show and require a setting while its switch
	// is on — before the values are ever stored.
	RequiredWhen []valueobject.PluginRequiredWhen `json:"requiredWhen,omitempty"`
	// Review is the manifest's one-line note on what enabling costs.
	Review string `json:"review,omitempty"`
	// AccountScoped marks a plugin that holds named accounts instead of one
	// settings set; its config then shows field definitions only and its
	// accounts live under /plugins/:id/accounts.
	AccountScoped bool `json:"accountScoped,omitempty"`
	// HasReadyAccount reports — for account-scoped plugins only — whether at
	// least one account's vault key still opens.
	HasReadyAccount bool `json:"hasReadyAccount,omitempty"`
	// Hooks is the package's hook documents (ADR-0023 §9): present only when
	// the package ships a hook file or inline hooks.
	Hooks       *HooksView `json:"hooks,omitempty"`
	InstalledAt string     `json:"installedAt"`
	UpdatedAt   string     `json:"updatedAt"`
}

// CatalogView is an installed plugin's marketplace entry as the owner needs it
// beside the plugin: what will not work here, the catalog's own warnings, the version an update would
// bring, and why the catalog dropped the plugin, if it did. Ref names the
// package to a registry, and Alert is what the registry now says against the
// installed version.
type CatalogView struct {
	Limit    string   `json:"limit,omitempty"`
	Notes    []string `json:"notes,omitempty"`
	UpdateTo string   `json:"updateTo,omitempty"`
	Removed  string   `json:"removed,omitempty"`
	Gone     bool     `json:"gone,omitempty"`
	Ref      string   `json:"ref,omitempty"`
	Alert    string   `json:"alert,omitempty"`
}

type EnableResult struct {
	View         View         `json:"view"`
	MCPCommands  []MCPCommand `json:"mcpCommands"`
	MCPAddresses []MCPAddress `json:"mcpAddresses"`
}

// MCPAddress is one enabled remote MCP server's launch URL with config
// values filled in — secrets rendered as bullets, never their value.
type MCPAddress struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

func (a *App) view(p *aggregate.Plugin) View {
	m := p.Manifest()
	problem := p.Problem()
	if problem == "" {
		problem = m.AppProblem
	}
	v := View{ID: p.ID().String(), Name: m.Name, Marketplace: p.ID().Marketplace(), Version: p.Version(), Format: m.Format.String(),
		Description: m.Description, Source: p.Source(), Enabled: p.Enabled(), Problem: problem,
		InstalledAt: p.InstalledAt().UTC().Format(time.RFC3339Nano), UpdatedAt: p.UpdatedAt().UTC().Format(time.RFC3339Nano)}
	v.Name = p.ID().Name()
	if v.Marketplace != valueobject.RecommendedMarketplace && v.Marketplace != valueobject.DirectMarketplace {
		if entry, found, err := a.marketplaceEntry(context.Background(), p); err == nil {
			v.Catalog = &CatalogView{Limit: entry.Limit, Notes: entry.Notes, Removed: entry.Removed, Gone: !found, Alert: entry.Alert}
			if p.Source().Kind.Registry() {
				// The kept notes are not the registry's list, so their absence says nothing.
				v.Catalog.Gone, v.Catalog.Ref = false, registryRef(p.Source())
			}
			v.Title = entry.Title
			if entryUpdates(entry, p) {
				v.Catalog.UpdateTo = cmp.Or(entry.Version, shortCommit(entry.Source.SHA))
			}
		}
	}
	if v.Marketplace == valueobject.RecommendedMarketplace {
		if entry, found, err := a.recommendedEntry(context.Background(), p.ID().Name()); err == nil && found {
			v.Title = entry.Title
		} else if err != nil {
			a.log.Warn("plugin title unavailable", "plugin", v.ID, "error", err)
		}
	}
	c := m.Components
	v.Components = ComponentView{Skills: append([]string(nil), c.Skills...), Commands: append([]string(nil), c.Commands...),
		Agents: append([]string(nil), c.Agents...), Hooks: append([]string(nil), c.Hooks...), Unsupported: append([]string(nil), c.Unsupported...),
		Missing: append([]string{}, c.Missing...)}
	// A nusashell block on a non-builtin package is reported, never honoured.
	if m.App != nil && p.App() == nil {
		v.Components.Unsupported = append(v.Components.Unsupported, "nusashell")
		sort.Strings(v.Components.Unsupported)
	}
	scoped := accountScoped(p)
	if app := p.App(); app != nil {
		v.Program = a.programView(p, app)
		v.Presets = app.Presets
		v.RequiredWhen = app.RequiredWhen
		v.Review = app.Review
		if app.AccountScoped {
			v.AccountScoped = true
			if a.accounts != nil {
				// The cheap ref-exists query gates the vault walk: with no
				// referenced key at all the answer is certainly false, and
				// only then does each ref get resolved.
				if hasRef, err := a.accounts.HasReadyAccount(context.Background(), p.ID()); err != nil {
					a.log.Warn("plugin ready-account check failed", "plugin", p.ID().String(), "error", err)
				} else if hasRef {
					if ready, err := a.hasReadyAccount(context.Background(), p); err != nil {
						a.log.Warn("plugin ready-account check failed", "plugin", p.ID().String(), "error", err)
					} else {
						v.HasReadyAccount = ready
					}
				}
			}
		}
	}
	for _, entry := range c.UserConfig {
		v.Components.UserConfig = append(v.Components.UserConfig, entry.Key)
	}
	// An account-scoped plugin projects one server per account, so the
	// singleton component list stays empty — per-account RuntimeNames come
	// from the accounts API.
	if !scoped {
		names := make([]string, 0, len(c.MCPServers))
		for name := range c.MCPServers {
			names = append(names, name)
		}
		sort.Strings(names)
		addresses := map[string]string{}
		if list, err := a.mcpServerAddresses(p); err != nil {
			a.log.Warn("plugin MCP addresses unavailable", "plugin", p.ID().String(), "error", err)
		} else {
			for _, item := range list {
				addresses[item.Name] = item.Address
			}
		}
		for _, name := range names {
			server := c.MCPServers[name]
			v.Components.MCPServers = append(v.Components.MCPServers, MCPServerView{Name: name, RuntimeName: sanitizeMCPName(p.ID().Name() + "_" + name), Type: server.NormalizedType(), Command: server.Command, Args: append([]string(nil), server.Args...), URL: server.URL, Address: addresses[name], ThreadEnv: server.ThreadEnv, Needs: a.serverNeeds(server)})
		}
	}
	stored := valueobject.PluginConfigValues{}
	rows := []ConfigView{}
	for _, entry := range c.UserConfig {
		row := ConfigView{Key: entry.Key, Title: entry.Title, Description: entry.Description, Type: entry.NormalizedType(), Sensitive: entry.Sensitive, Required: entry.Required}
		if scoped {
			// Values live on accounts; the plugin-level config is the field
			// definitions a new-account form renders.
			if !entry.Sensitive {
				row.Default = entry.Default
			}
			rows = append(rows, row)
			continue
		}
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
	if !scoped {
		missing := map[string]bool{}
		for _, key := range p.MissingConfig(stored) {
			missing[key] = true
		}
		for i := range rows {
			rows[i].Missing = missing[rows[i].Key]
		}
	}
	v.Config = append(v.Config, rows...)
	v.Hooks = a.hooksView(context.Background(), p)
	return v
}

// serverNeeds names the program a stdio server starts with when this machine
// does not have it. A command inside the package, or one a variable names, is
// not looked up.
func (a *App) serverNeeds(server valueobject.PluginMCPServer) *MissingProgram {
	command := server.Command
	if server.NormalizedType() != "stdio" || command == "" || strings.ContainsAny(command, `/\$`) {
		return nil
	}
	if _, err := a.lookPath(command); err == nil {
		return nil
	}
	need := &MissingProgram{Command: command}
	switch command {
	case "node", "npm", "npx":
		need.Tool = dservice.ToolNode
	case "uv", "uvx":
		need.Tool = dservice.ToolUV
	}
	return need
}

// maskedConfig resolves the effective user-config values for display: real
// non-sensitive values, secrets as bullets, defaults filled. It mirrors
// configValues but never carries a secret value, so its result is safe to
// expand into an address the owner sees.
func (a *App) maskedConfig(p *aggregate.Plugin) valueobject.PluginConfigValues {
	values := valueobject.PluginConfigValues{}
	if accountScoped(p) {
		// Account values live on the accounts, never on the plugin row.
		return values
	}
	for _, entry := range p.Manifest().Components.UserConfig {
		if entry.Sensitive {
			if a.secrets == nil {
				continue
			}
			if value, err := a.secrets.Get(context.Background(), drepo.PluginSecretKey(p.ID(), entry.Key)); err == nil && value != "" {
				values[entry.Key] = "•••"
			}
			continue
		}
		if value, ok := p.Config()[entry.Key]; ok {
			values[entry.Key] = value
		} else if entry.Default != "" {
			values[entry.Key] = entry.Default
		}
	}
	return values
}

// mcpServerAddresses expands each remote (http/sse) MCP server's URL with the
// masked config. Required config still missing means the address would lie,
// so the whole plugin reports none. Stdio servers have no address.
func (a *App) mcpServerAddresses(p *aggregate.Plugin) ([]MCPAddress, error) {
	config := a.maskedConfig(p)
	if missing := p.MissingConfig(config); len(missing) > 0 {
		return nil, nil
	}
	data, err := a.files.DataDir(p.ID())
	if err != nil {
		return nil, err
	}
	vars := valueobject.PluginVars{Root: p.Dir(), Data: data, Config: config}
	names := make([]string, 0, len(p.Manifest().Components.MCPServers))
	for name := range p.Manifest().Components.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []MCPAddress
	for _, name := range names {
		launched := p.Manifest().Components.MCPServers[name].Launch(vars, a.launchEnviron())
		if launched.NormalizedType() == "stdio" || launched.URL == "" {
			continue
		}
		out = append(out, MCPAddress{Name: name, Address: launched.URL})
	}
	return out, nil
}

func (a *App) marketplaceView(ctx context.Context, m *aggregate.PluginMarketplace) (MarketplaceView, error) {
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return MarketplaceView{}, err
	}
	v := MarketplaceView{Name: m.Name(), Source: m.Source(), Revision: m.Revision(), Problem: m.Problem(),
		AddedAt: m.AddedAt().UTC().Format(time.RFC3339Nano), UpdatedAt: m.UpdatedAt().UTC().Format(time.RFC3339Nano)}
	if m.Source().Kind.Registry() {
		v.Live = true
		return v, nil
	}
	return v.count(a.entryViews(m.Name(), false, m.Entries(), plugins)), nil
}

func (v MarketplaceView) count(entries []MarketplaceEntryView) MarketplaceView {
	v.Total = len(entries)
	for _, entry := range entries {
		if entry.Installable {
			v.Usable++
			if entry.Limit != "" {
				v.Limited++
			}
		}
	}
	return v
}

// entryUpdates reports whether the entry now names another release of the
// installed package. The recommended catalog ships inside NusaShell and states
// versions; every other catalog pins one in the source, and an
// entry with no pin says nothing about it.
func entryUpdates(entry valueobject.PluginMarketplaceEntry, p *aggregate.Plugin) bool {
	if entry.Removed != "" || !entry.Source.SameOrigin(p.Source()) {
		return false
	}
	if p.ID().Marketplace() == valueobject.RecommendedMarketplace {
		return entry.Version != "" && entry.Version != p.Version()
	}
	if entry.Source.Kind.Registry() {
		// A list names the version; the digest of its files is read at the install.
		return entry.Installable && entry.Source.Version != p.Source().Version
	}
	return entry.Installable && entry.Source.Pinned() && entry.Source != p.Source()
}

func shortCommit(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// marketplaceEntry finds an installed plugin's entry in the stored catalog it
// came from: by its name, or by its source for a plugin installed under the name
// its package gives itself.
func (a *App) marketplaceEntry(ctx context.Context, p *aggregate.Plugin) (valueobject.PluginMarketplaceEntry, bool, error) {
	if a.marketplaces == nil {
		return valueobject.PluginMarketplaceEntry{}, false, apperror.New(500, "plugin marketplace store is unavailable", nil)
	}
	m, err := a.marketplaces.Get(ctx, p.ID().Marketplace())
	if err == nil && m.Problem() != "" {
		err = errors.New(m.Problem())
	}
	if err != nil {
		return valueobject.PluginMarketplaceEntry{}, false, err
	}
	for _, entry := range m.Entries() {
		if entry.Name == p.ID().Name() {
			return entry, true, nil
		}
	}
	for _, entry := range m.Entries() {
		if entry.Source.SameOrigin(p.Source()) {
			return entry, true, nil
		}
	}
	return valueobject.PluginMarketplaceEntry{}, false, nil
}

// entryViews projects raw marketplace entries into the list rows: machine
// state (missing programs, OS support), the installed join, same-name installs
// under other marketplaces, and whether the entry names a newer release.
func (a *App) entryViews(market string, recommended bool, entries []valueobject.PluginMarketplaceEntry, plugins []*aggregate.Plugin) []MarketplaceEntryView {
	installed := map[string]*aggregate.Plugin{}
	byName := map[string][]*aggregate.Plugin{}
	for _, p := range plugins {
		installed[p.ID().String()] = p
		byName[p.ID().Name()] = append(byName[p.ID().Name()], p)
	}
	out := make([]MarketplaceEntryView, 0, len(entries))
	// Entries of one catalog share their needs, and each answer walks PATH.
	lacks := map[string][]MissingNeed{}
	missing := func(entry valueobject.PluginMarketplaceEntry) []MissingNeed {
		if len(entry.Needs) > 0 {
			return a.entryMissing(entry)
		}
		kind := entry.Source.Kind.String()
		if _, ok := lacks[kind]; !ok {
			lacks[kind] = a.entryMissing(entry)
		}
		return lacks[kind]
	}
	for _, entry := range entries {
		row := MarketplaceEntryView{Name: entry.Name, Title: entry.Title, Description: entry.Description,
			Version: entry.Version, Category: entry.Category, Publisher: entry.Publisher, Homepage: entry.Homepage,
			Source: entry.Source, Needs: entry.Needs, Installable: entry.Installable, Reason: entry.Reason,
			Unchecked: entry.Unchecked, Limit: entry.Limit, Tier: entry.Tier, Notes: entry.Notes,
			Ref: entry.Ref, Downloads: entry.Downloads, Scan: entry.Scan}
		if entry.Installable {
			row.Missing = missing(entry)
		}
		if row.Installable {
			if reason := a.systemsReason(entry); reason != "" {
				row.Installable, row.Reason = false, reason
			}
		}
		if recommended {
			if program, supported := a.entryProgram(entry); program != nil {
				row.Program = program.view
				if row.Installable && !supported {
					row.Installable, row.Reason = false,
						"No build of "+program.name+" for "+a.osName()+"."
				}
			}
		}
		if p := installed[entry.Name+"@"+market]; p != nil {
			row.Installed, row.InstalledVersion, row.Enabled = true, p.Version(), p.Enabled()
			row.UpdateAvailable = entryUpdates(entry, p)
		}
		for _, other := range byName[entry.Name] {
			if other.ID().Marketplace() != market {
				row.OtherInstalls = append(row.OtherInstalls, other.ID().String())
			}
		}
		sort.Strings(row.OtherInstalls)
		out = append(out, row)
	}
	return out
}

// entryMissing names what this machine lacks for the entry: the git, npm, and
// tar tools its source kind needs, plus program needs whose command is not on
// PATH. builtin and path sources need nothing outside the package.
func (a *App) entryMissing(entry valueobject.PluginMarketplaceEntry) []MissingNeed {
	var missing []MissingNeed
	add := func(name, hint string) {
		missing = append(missing, MissingNeed{Name: name, Hint: hint})
	}
	switch entry.Source.Kind {
	case enum.PluginSourceGit:
		if _, err := a.lookPath("git"); err != nil {
			add("git", gitInstallHint)
		}
	case enum.PluginSourceNPM:
		if _, err := a.lookPath("npm"); err != nil {
			add("npm", "Install Node.js from nodejs.org, then restart NusaShell.")
		}
		if _, err := a.lookPath("tar"); err != nil {
			add("tar", "Install tar, then restart NusaShell.")
		}
	}
	for _, need := range entry.Needs {
		if need.Kind != valueobject.PluginNeedProgram || need.Command == "" {
			continue
		}
		if _, err := a.lookPath(need.Command); err != nil {
			name := need.Name
			if name == "" {
				name = need.Command
			}
			hint := need.Hint
			if hint == "" {
				hint = "Install " + need.Command + ", then restart NusaShell."
			}
			add(name, hint)
		}
	}
	return missing
}

const gitInstallHint = "Install Git on the machine running NusaShell from Settings → Plugins or git-scm.com."

func pluginFetchError(err error, fetchMessage string) error {
	if unavailable, ok := errors.AsType[*dservice.GitUnavailable](err); ok && unavailable.Reason == dservice.GitMissingBinary {
		return apperror.NewCoded(409, dservice.GitMissingBinary, gitInstallHint, err)
	}
	if fetchMessage != "" {
		return apperror.New(502, fetchMessage, err)
	}
	return err
}

// entryProgramInfo is a builtin entry's program card plus the program's
// name for refusal text.
type entryProgramInfo struct {
	view *ProgramEntryView
	name string
}

// entryProgram reads a builtin entry's nusashell block from the embedded
// catalog and answers its card view plus whether this machine has a pinned
// build. Entries without a program block — or an unreadable one — report nil.
func (a *App) entryProgram(entry valueobject.PluginMarketplaceEntry) (*entryProgramInfo, bool) {
	if a.recommended == nil || entry.Source.Kind != enum.PluginSourceBuiltin || entry.Source.Path == "" {
		return nil, true
	}
	raw, err := fs.ReadFile(a.recommended, path.Join(entry.Source.Path, ".claude-plugin", "plugin.json"))
	if err != nil {
		return nil, true
	}
	var body struct {
		App json.RawMessage `json:"nusashell"`
	}
	if json.Unmarshal(raw, &body) != nil || len(body.App) == 0 {
		return nil, true
	}
	var app valueobject.PluginApp
	if json.Unmarshal(body.App, &app) != nil || app.Program == nil {
		return nil, true
	}
	program := app.Program
	info := &entryProgramInfo{
		name: appProgramName(&app),
		view: &ProgramEntryView{Title: program.Title, Version: program.Version,
			License: program.License, Homepage: program.Homepage},
	}
	if build, ok := app.Build(a.goos, runtime.GOARCH); ok {
		info.view.Size = build.Size
		return info, true
	}
	return info, false
}

// systemsReason is the install refusal for an entry whose systems list does
// not name this machine's GOOS; empty means every system may install it.
func (a *App) systemsReason(entry valueobject.PluginMarketplaceEntry) string {
	if len(entry.Systems) == 0 || slices.Contains(entry.Systems, a.goos) {
		return ""
	}
	return "Not available on " + a.osName() + "."
}

func (a *App) osName() string {
	switch a.goos {
	case "windows":
		return "Windows"
	case "darwin":
		return "macOS"
	case "linux":
		return "Linux"
	default:
		return a.goos
	}
}

var builtinMarketplaceSource = valueobject.PluginSource{Kind: enum.PluginSourceBuiltin}

// readRecommended reads the embedded catalog. The builtin source carries no
// path: the marketplace manifest sits at the embedded root.
func (a *App) readRecommended(ctx context.Context) (string, []valueobject.PluginMarketplaceEntry, []valueobject.SuggestedMarketplace, []string, error) {
	if a.recommended == nil {
		return "", nil, nil, nil, drepo.ErrPluginMarketplaceNotFound
	}
	return a.files.ReadMarketplace(ctx, a.recommended, "", builtinMarketplaceSource)
}

// builtinMarketplace is the recommended catalog as a view: first in the list,
// marked builtin, with no added/updated timestamps because nothing was added.
func (a *App) builtinMarketplace(ctx context.Context) (MarketplaceView, error) {
	name, entries, _, diags, err := a.readRecommended(ctx)
	if err != nil {
		return MarketplaceView{}, err
	}
	for _, diag := range diags {
		a.log.Warn("recommended marketplace entry skipped", "diagnostic", diag)
	}
	plugins, err := a.plugins.List(ctx)
	if err != nil {
		return MarketplaceView{}, err
	}
	views := a.entryViews(name, true, entries, plugins)
	return MarketplaceView{Name: name, Builtin: true, Source: builtinMarketplaceSource, Entries: views}.count(views), nil
}

// recommendedEntry finds one entry in the embedded catalog.
func (a *App) recommendedEntry(ctx context.Context, name string) (valueobject.PluginMarketplaceEntry, bool, error) {
	_, entries, _, _, err := a.readRecommended(ctx)
	if err != nil {
		if errors.Is(err, drepo.ErrPluginMarketplaceNotFound) {
			return valueobject.PluginMarketplaceEntry{}, false, nil
		}
		return valueobject.PluginMarketplaceEntry{}, false, err
	}
	for _, entry := range entries {
		if entry.Name == name {
			return entry, true, nil
		}
	}
	return valueobject.PluginMarketplaceEntry{}, false, nil
}

// reservedMarketplaceErr is the refusal every write to a reserved marketplace
// name gets.
func reservedMarketplaceErr(name string) error {
	if name == valueobject.RecommendedMarketplace {
		return apperror.NewCoded(409, "plugin_marketplace_builtin", "nusashell-recommended ships with NusaShell and cannot be added, refreshed, or removed.", nil)
	}
	return apperror.NewCoded(409, "plugin_marketplace_builtin", "plugin marketplace "+name+" is reserved", nil)
}

func (a *App) storeMarketplace(ctx context.Context, m *aggregate.PluginMarketplace, fetched string, revision string) error {
	dir, err := a.files.StoreMarketplace(ctx, fetched, m.Name())
	if err != nil {
		return err
	}
	name, entries, _, diags, err := a.files.ReadMarketplace(ctx, os.DirFS(dir), dir, m.Source())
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
	if src.Kind == enum.PluginSourceBuiltin {
		return MarketplaceView{}, apperror.New(400, "a builtin marketplace ships with NusaShell and cannot be added", nil)
	}
	if registry, ok := registrySource(src); ok {
		return a.addRegistry(ctx, registry)
	}
	fetched, revision, cleanup, err := a.fetcher.FetchMarketplace(ctx, src, nil)
	if err != nil {
		return MarketplaceView{}, pluginFetchError(err, "")
	}
	defer cleanup()
	name, _, _, _, err := a.files.ReadMarketplace(ctx, os.DirFS(fetched), fetched, src)
	if err != nil {
		return MarketplaceView{}, err
	}
	if valueobject.IsReservedMarketplaceName(name) {
		return MarketplaceView{}, reservedMarketplaceErr(name)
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
	out := []MarketplaceView{}
	if a.recommended != nil {
		builtin, err := a.builtinMarketplace(ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, builtin)
	}
	list, err := a.marketplaces.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range list {
		v, err := a.marketplaceView(ctx, m)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Suggested answers the catalogs the embedded marketplace recommends, minus
// the ones the owner already added.
func (a *App) Suggested(ctx context.Context) ([]valueobject.SuggestedMarketplace, error) {
	if a.recommended == nil {
		return nil, nil
	}
	_, _, suggested, _, err := a.readRecommended(ctx)
	if err != nil {
		return nil, err
	}
	if len(suggested) == 0 {
		return nil, nil
	}
	list, err := a.marketplaces.List(ctx)
	if err != nil {
		return nil, err
	}
	added := make(map[string]bool, len(list))
	for _, m := range list {
		added[m.Name()] = true
	}
	out := make([]valueobject.SuggestedMarketplace, 0, len(suggested))
	for _, item := range suggested {
		if !added[item.Name] {
			out = append(out, item)
		}
	}
	return out, nil
}

func (a *App) Marketplace(ctx context.Context, name string) (MarketplaceView, error) {
	if name == valueobject.RecommendedMarketplace && a.recommended != nil {
		return a.builtinMarketplace(ctx)
	}
	m, err := a.marketplaces.Get(ctx, name)
	if err != nil {
		return MarketplaceView{}, err
	}
	return a.marketplaceView(ctx, m)
}

func (a *App) RefreshMarketplace(ctx context.Context, name string) (MarketplaceView, error) {
	if valueobject.IsReservedMarketplaceName(name) {
		return MarketplaceView{}, reservedMarketplaceErr(name)
	}
	m, err := a.marketplaces.Get(ctx, name)
	if err != nil {
		return MarketplaceView{}, err
	}
	if m.Source().Kind.Registry() {
		return a.refreshRegistry(ctx, m)
	}
	fetched, revision, cleanup, err := a.fetcher.FetchMarketplace(ctx, m.Source(), m.Entries())
	if err != nil {
		return MarketplaceView{}, pluginFetchError(err, "")
	}
	defer cleanup()
	fetchedName, _, _, _, err := a.files.ReadMarketplace(ctx, os.DirFS(fetched), fetched, m.Source())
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
	if valueobject.IsReservedMarketplaceName(name) {
		return reservedMarketplaceErr(name)
	}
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

// InstallFromMarketplace installs the entry named plugin, which for a registry is
// the entry's Ref. Only a registry reads choice: every other catalog fixes the
// version itself.
func (a *App) InstallFromMarketplace(ctx context.Context, market, plugin string, choice InstallChoice) (View, error) {
	var entries []valueobject.PluginMarketplaceEntry
	if market == valueobject.RecommendedMarketplace {
		if a.recommended == nil {
			return View{}, apperror.New(apperror.StatusNotFound, "plugin marketplace not found", nil)
		}
		var err error
		_, entries, _, _, err = a.readRecommended(ctx)
		if err != nil {
			return View{}, err
		}
	} else {
		m, err := a.marketplaces.Get(ctx, market)
		if err != nil {
			return View{}, err
		}
		if m.Source().Kind.Registry() {
			return a.installRelease(ctx, market, plugin, choice)
		}
		entries = m.Entries()
	}
	for _, entry := range entries {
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
		if reason := a.systemsReason(entry); reason != "" {
			return View{}, apperror.New(409, reason, nil)
		}
		if missing := a.entryMissing(entry); len(missing) > 0 {
			hints := make([]string, 0, len(missing))
			for _, item := range missing {
				hints = append(hints, item.Hint)
			}
			return View{}, apperror.NewCoded(409, "plugin_needs_program",
				plugin+" cannot be installed on this machine yet: "+strings.Join(hints, " "), nil)
		}
		return a.install(ctx, entry.Source, market, &entry)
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
	return a.install(ctx, src, marketplace, nil)
}

// install is Install with the catalog entry it came through, when there is one.
func (a *App) install(ctx context.Context, src valueobject.PluginSource, marketplace string, entry *valueobject.PluginMarketplaceEntry) (View, error) {
	name := ""
	if entry != nil {
		name = entry.Name
	}
	ready, err := a.fetchInstall(ctx, src, marketplace, name)
	if err != nil {
		return View{}, err
	}
	defer ready.cleanup()
	var old *aggregate.Plugin
	existing, err := a.plugins.Get(ctx, ready.id)
	if err == nil {
		old = existing
		if existing.Source() != src && (entry == nil || !entry.Source.SameOrigin(existing.Source())) {
			return View{}, apperror.New(409, "plugin "+ready.id.String()+" is already installed from "+sourceSummary(existing.Source())+" — uninstall it first", nil)
		}
	} else if apperror.As(err).StatusCode() != 404 {
		return View{}, err
	}
	return a.storeInstall(ctx, ready, old, true)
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
// those decisions but apply different conflict and no-op rules after them. name
// is what a marketplace calls the plugin; the package's own name may differ, and
// the plugin keeps the one the owner picked it by. "" takes the package's.
func (a *App) fetchInstall(ctx context.Context, src valueobject.PluginSource, marketplace, name string) (installReady, error) {
	if marketplace == "" {
		marketplace = valueobject.DirectMarketplace
	}
	if src.Kind == enum.PluginSourceBuiltin && marketplace != valueobject.RecommendedMarketplace {
		return installReady{}, apperror.New(400, "a builtin plugin is installed by marketplace and name", nil)
	}
	if src.Kind.Registry() && marketplace == valueobject.DirectMarketplace {
		return installReady{}, apperror.New(400, "a registry's plugin is installed by marketplace and name", nil)
	}
	if err := src.Validate(); err != nil {
		return installReady{}, apperror.New(400, "invalid plugin source", err)
	}
	dir, revision, cleanup, err := a.fetcher.Fetch(ctx, src)
	if err != nil {
		if src.Kind.Registry() {
			return installReady{}, err
		}
		return installReady{}, pluginFetchError(err, "could not fetch plugin")
	}
	ready := installReady{src: src, dir: dir, revision: revision, cleanup: cleanup}
	ready.fallback = fallbackName(src, dir)
	manifest, err := a.files.Read(ctx, dir, ready.fallback, src.Format)
	if err != nil {
		cleanup()
		if errors.Is(err, drepo.ErrPluginFormatMissing) {
			return installReady{}, apperror.NewCoded(409, "plugin_not_portable", cmp.Or(name, ready.fallback)+" has no package NusaShell can run: it is made for the agent its marketplace belongs to. Nothing was installed.", err)
		}
		return installReady{}, apperror.New(400, "could not read plugin", err)
	}
	if c := manifest.Components; src.Kind.Registry() && len(c.Skills)+len(c.Commands)+len(c.MCPServers)+len(c.Hooks) == 0 {
		cleanup()
		return installReady{}, apperror.NewCoded(409, "plugin_not_portable", cmp.Or(name, ready.fallback)+" has no skill, command, tool, or hook NusaShell can use. Nothing was installed.", nil)
	}
	// A direct install of a marketplace root would silently become a different
	// package (the root's stray skills, not the marketplace's plugins) — refuse
	// it so the owner adds the marketplace instead. Installs reached through a
	// marketplace entry name their market and skip this check.
	if manifest.Format == enum.PluginFormatBare && marketplace == valueobject.DirectMarketplace {
		name, entries, _, _, marketErr := a.files.ReadMarketplace(ctx, os.DirFS(dir), dir, src)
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
	id, err := valueobject.NewPluginID(cmp.Or(name, manifest.Name), marketplace)
	if err != nil {
		cleanup()
		return installReady{}, apperror.New(400, "invalid plugin identity", err)
	}
	version := manifest.Version
	if src.Kind.Registry() {
		// The registry's version is the release; a manifest inside may lag behind.
		version = src.Version
	}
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
// install timestamp survive. startProgram kicks the pinned program's
// background download — a boot-time cache refresh passes false so a missing
// program is never fetched as a side effect (ADR-0022).
func (a *App) storeInstall(ctx context.Context, ready installReady, old *aggregate.Plugin, startProgram bool) (View, error) {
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
		// The hooks answer carries over the reinstall: the digest it holds
		// only matches if the package's files came back the same (ADR-0023
		// §9), so an update that changed them asks the owner again.
		p.HydrateState(old.Enabled(), old.InstalledAt(), now, old.HooksApproved())
		p.SetInstalled(ready.version, now)
		p.SetConfig(old.Config())
	}
	stored, err := a.files.Read(ctx, installDir, ready.fallback, ready.src.Format)
	if err != nil {
		return View{}, apperror.New(500, "stored plugin is unreadable", err)
	}
	p.Hydrate(installDir, stored, "")
	if err := a.plugins.Save(ctx, p); err != nil {
		return View{}, err
	}
	// The pinned program downloads in the background; the view reports
	// "installing" until it lands. A failure leaves the plugin installed
	// and its program missing until the install is retried.
	if startProgram {
		a.startProgramJob(ctx, p)
	}
	return a.view(p), nil
}

// migratedEmailPlugin is the released 1.0.0 Email package this build's
// account-scoped 1.1.0 replaces: same builtin origin, one cached manifest
// behind. RefreshMigratedEmail swaps the cache entry at startup so a 0.2.1
// install keeps its settings — migration 0075 already moved them into the
// "main" account and cleared the singleton slot.
const (
	migratedEmailPlugin  = "email@nusashell-recommended"
	migratedEmailVersion = "1.0.0"
)

// RefreshMigratedEmail upgrades the cached Email 1.0.0 package to the
// embedded account-scoped release. It is a no-op for every other state —
// missing plugin, non-builtin source, another version, or a catalog entry
// that no longer names the same builtin package — and a failure is the
// caller's to log, never fatal to the rest of startup.
func (a *App) RefreshMigratedEmail(ctx context.Context) error {
	id, err := valueobject.ParsePluginID(migratedEmailPlugin)
	if err != nil {
		return err
	}
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		if apperror.As(err).StatusCode() == 404 {
			return nil
		}
		return err
	}
	if p.Source().Kind != enum.PluginSourceBuiltin || p.Version() != migratedEmailVersion {
		return nil
	}
	entry, found, err := a.recommendedEntry(ctx, id.Name())
	if err != nil {
		return err
	}
	if !found || entry.Source.Kind != enum.PluginSourceBuiltin || !entry.Source.SameOrigin(p.Source()) {
		return nil
	}
	ready, err := a.fetchInstall(ctx, entry.Source, valueobject.RecommendedMarketplace, "")
	if err != nil {
		return err
	}
	defer ready.cleanup()
	if ready.id != id {
		return fmt.Errorf("the embedded email package now names %s", ready.id.String())
	}
	if ready.manifest.App == nil || !ready.manifest.App.AccountScoped {
		return errors.New("the embedded email package lost its accountScoped block")
	}
	if ready.version == p.Version() {
		return errors.New("the embedded email package is still " + p.Version())
	}
	_, err = a.storeInstall(ctx, ready, p, false)
	return err
}

func fallbackName(src valueobject.PluginSource, dir string) string {
	if src.Kind.Registry() {
		return path.Base(src.Package)
	}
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
	scoped := accountScoped(p)
	for _, entry := range p.Manifest().Components.UserConfig {
		secret[entry.Key] = entry.Sensitive
		if scoped {
			// The singleton path must never see an account's values —
			// per-account projection builds its own.
			continue
		}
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
	vars := valueobject.PluginVars{Root: p.Dir(), Data: data, Config: config, Secret: secret}
	if app := p.App(); app != nil && a.programs != nil {
		if command := a.programs.CommandPath(p.ID(), app); command != "" {
			vars.Program = command
		}
	}
	return vars, nil
}

// Configure edits user-config values. Sensitive values live only in the
// secret store; the relational row carries the non-sensitive subset.
func (a *App) Configure(ctx context.Context, id valueobject.PluginID, set map[string]string, unset []string) (View, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return View{}, err
	}
	if accountScoped(p) {
		return View{}, apperror.New(400, "plugin "+id.String()+" takes named accounts — edit them through the accounts API", nil)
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
	// The manifest's check proves the new settings against the real program
	// before anything — vault included — is stored. While required settings
	// are still missing the save goes through unchecked; the save that
	// completes them runs the check.
	if app := p.App(); app != nil && app.Check != nil {
		effective := effectiveConfig(p.Manifest(), merged)
		if len(p.MissingConfig(effective)) == 0 {
			oldValues, _, err := a.configValues(ctx, p)
			if err != nil {
				return View{}, err
			}
			if checkInputsChanged(app, p.Manifest(), oldValues, merged) {
				failure, err := a.runPluginCheck(ctx, p, effective)
				if err != nil {
					return View{}, err
				}
				if failure != nil {
					return View{}, apperror.NewCodedExtra(422, "plugin_check_failed", failure.Text,
						map[string]any{"output": failure.Output}, nil)
				}
			}
		}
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
	if p.Enabled() {
		a.serversChanged(ctx)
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
		if accountScoped(p) {
			servers, err := a.accountServers(ctx, p)
			if err != nil {
				return nil, err
			}
			out = append(out, servers...)
			continue
		}
		vars, err := a.pluginVars(ctx, p)
		if err != nil {
			return nil, err
		}
		// Files render once here, before the launch projection — the same
		// pass Enable used to run eagerly. renderData keeps secrets out.
		if app := p.App(); app != nil && len(app.Files) > 0 {
			if err := a.renderPluginFiles(ctx, p, vars.Data, vars.Config); err != nil {
				a.log.Warn("plugin files render failed", "plugin", p.ID().String(), "error", err)
			}
		}
		names := make([]string, 0, len(p.Manifest().Components.MCPServers))
		for name := range p.Manifest().Components.MCPServers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, serverName := range names {
			raw := p.Manifest().Components.MCPServers[serverName]
			launched := raw.Launch(vars, a.launchEnviron())
			app := p.App()
			if app != nil {
				for _, arg := range app.Args(serverName, vars.Config) {
					launched.Args = append(launched.Args, vars.Expand(arg))
				}
			}
			// A server that names the pinned program has nothing to launch
			// while that exact version is absent — decided by the program
			// block and the command path, not by text left in the command.
			needsProgram := app != nil && app.Program != nil && vars.Program == "" &&
				strings.Contains(raw.Command, "${NUSASHELL_PROGRAM}")
			unresolved := strings.Contains(launched.Command, "${NUSASHELL_PROGRAM}")
			// Skip it and say so once per state change.
			key := p.ID().String() + "/" + serverName
			if needsProgram || unresolved {
				a.jobsMu.Lock()
				warned := a.programWarn[key]
				a.programWarn[key] = true
				a.jobsMu.Unlock()
				if !warned {
					a.log.Warn("plugin MCP server skipped", "plugin", p.ID().String(), "server", serverName, "reason", "program not installed")
				}
				continue
			}
			a.jobsMu.Lock()
			delete(a.programWarn, key)
			a.jobsMu.Unlock()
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
			if err == nil {
				err = server.SetThreadEnv(launched.ThreadEnv)
			}
			if err == nil && transport == enum.MCPStdio {
				err = server.SetCwd(launched.Cwd)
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
	if accountScoped(p) {
		// Enabling needs at least one account whose vault key opens; the
		// program check and review view then run as for any builtin.
		ready, err := a.hasReadyAccount(ctx, p)
		if err != nil {
			return EnableResult{}, err
		}
		if !ready {
			return EnableResult{}, apperror.New(409, "plugin "+id.String()+" has no ready account — add one first", nil)
		}
		if app := p.App(); app != nil && app.Program != nil {
			if _, ok := a.programReady(p, app); !ok {
				return EnableResult{}, programMissingError(app)
			}
		}
		p.Enable()
		p.Touch(a.now())
		if err := a.plugins.Save(ctx, p); err != nil {
			return EnableResult{}, err
		}
		a.serversChanged(ctx)
		return EnableResult{View: a.view(p)}, nil
	}
	values, _, err := a.configValues(ctx, p)
	if err != nil {
		return EnableResult{}, err
	}
	if missing := p.MissingConfig(values); len(missing) > 0 {
		return EnableResult{}, apperror.New(409, "set "+strings.Join(missing, ", ")+" first — nusashell plugin config "+id.String()+" KEY=VALUE", nil)
	}
	if app := p.App(); app != nil && app.Program != nil {
		if _, ok := a.programReady(p, app); !ok {
			return EnableResult{}, programMissingError(app)
		}
	}
	p.Enable()
	p.Touch(a.now())
	if err := a.plugins.Save(ctx, p); err != nil {
		return EnableResult{}, err
	}
	a.serversChanged(ctx)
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
	for _, server := range result.View.Components.MCPServers {
		if server.Address != "" {
			result.MCPAddresses = append(result.MCPAddresses, MCPAddress{Name: server.Name, Address: server.Address})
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
	a.serversChanged(ctx)
	return a.view(p), nil
}

func (a *App) Uninstall(ctx context.Context, id valueobject.PluginID, keepData bool) error {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return err
	}
	wasEnabled := p.Enabled()
	// Account rows cascade with the plugin row; collecting their vault keys
	// first — under the account mutation lock, across the delete — keeps a
	// racing account save from stranding a staged key the sweep never saw.
	var accountSecrets []string
	locked := false
	if accountScoped(p) && a.accounts != nil {
		a.accountsMu.Lock()
		locked = true
		accounts, err := a.accounts.ListReadyAccounts(ctx, id)
		if err != nil {
			a.accountsMu.Unlock()
			return err
		}
		for _, account := range accounts {
			if account.PasswordRef != "" {
				accountSecrets = append(accountSecrets, account.PasswordRef)
			}
		}
	}
	// The row delete is the commit point: the runtime reload below stops the
	// server, and files that cannot be removed are logged and swept at the
	// next start rather than holding the uninstall hostage.
	err = a.plugins.Delete(ctx, id)
	if locked {
		a.accountsMu.Unlock()
	}
	if err != nil {
		return err
	}
	if wasEnabled {
		a.serversChanged(ctx)
	}
	if err := a.files.Remove(ctx, id, keepData); err != nil {
		a.log.Warn("plugin files kept after uninstall", "plugin", id.String(), "error", err)
	}
	if p.Source().Kind.Registry() {
		a.keepRelease(ctx, id.Marketplace(), id.Name(), nil)
	}
	if a.programs != nil {
		if err := a.programs.Remove(id); err != nil {
			a.log.Warn("plugin program kept after uninstall", "plugin", id.String(), "error", err)
		}
	}
	if a.secrets != nil {
		for _, entry := range p.Manifest().Components.UserConfig {
			if !entry.Sensitive {
				continue
			}
			// The row delete already committed — a vault hiccup is logged,
			// never reported as a failed uninstall, and never skips the
			// account keys below.
			if err := a.secrets.Delete(context.WithoutCancel(ctx), drepo.PluginSecretKey(id, entry.Key)); err != nil && apperror.As(err).StatusCode() != 404 {
				a.log.Warn("plugin config secret kept after uninstall", "plugin", id.String(), "key", entry.Key, "error", err)
			}
		}
		for _, ref := range accountSecrets {
			if err := a.secrets.Delete(context.WithoutCancel(ctx), ref); err != nil && apperror.As(err).StatusCode() != 404 {
				a.log.Warn("account secret kept after uninstall", "plugin", id.String(), "error", err)
			}
		}
	} else if len(accountSecrets) > 0 {
		a.log.Warn("account secrets kept after uninstall", "plugin", id.String(), "count", len(accountSecrets))
	}
	if accountScoped(p) && a.accounts == nil {
		a.log.Warn("plugin account vault keys could not be listed for cleanup", "plugin", id.String())
	}
	return nil
}

// Update reinstalls from the stored origin. For a plugin installed from the
// recommended marketplace the catalog entry decides instead: a moved pin is
// followed, a dropped entry refuses and keeps the installed copy, and an
// entry that no longer names this origin falls back to the stored source. The
// fetched package's identity is checked before the cache moves; a git install
// whose revision-derived version is unchanged is a no-op before Store as well.
func (a *App) Update(ctx context.Context, id valueobject.PluginID) (View, bool, error) {
	p, err := a.plugins.Get(ctx, id)
	if err != nil {
		return View{}, false, err
	}
	src := p.Source()
	if src.Kind.Registry() {
		return a.updateRelease(ctx, p)
	}
	if id.Marketplace() == valueobject.RecommendedMarketplace {
		entry, found, err := a.recommendedEntry(ctx, id.Name())
		if err != nil {
			return View{}, false, err
		}
		if !found {
			return View{}, false, apperror.New(409, id.Name()+" is no longer in the recommended list. The installed version keeps working.", nil)
		}
		if entry.Source.SameOrigin(p.Source()) {
			src = entry.Source
		}
	}
	name := ""
	if id.Marketplace() != valueobject.RecommendedMarketplace && id.Marketplace() != valueobject.DirectMarketplace {
		// The catalog decides which commit is current; the plugin's own source
		// stays pinned to the one it was installed from.
		entry, found, err := a.marketplaceEntry(ctx, p)
		switch {
		case err != nil:
			a.log.Warn("plugin updated from its own source: marketplace unavailable", "plugin", id.String(), "error", err)
		case entry.Removed != "":
			return View{}, false, apperror.New(409, id.Name()+" was taken out of its marketplace: "+entry.Removed+" The installed version stays as it is.", nil)
		case !found && src.Pinned():
			return View{}, false, apperror.New(409, id.Name()+" is no longer in the marketplace "+id.Marketplace()+". The installed version keeps working.", nil)
		case entry.Installable && entry.Source.SameOrigin(p.Source()):
			src = entry.Source
		}
		name = id.Name()
		if src == p.Source() && src.Pinned() && p.Problem() == "" {
			return a.view(p), true, nil
		}
	}
	ready, err := a.fetchInstall(ctx, src, id.Marketplace(), name)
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
	view, err := a.storeInstall(ctx, ready, p, true)
	if err == nil && view.Enabled {
		a.serversChanged(ctx)
	}
	return view, false, err
}

// launchEnviron is the host environment plugin launch templates expand
// against. Production injects the same command environment one-shot tools
// use; its PATH is reconstructed at launch time rather than copied from the
// service's frozen start.
func (a *App) launchEnviron() []string {
	if a.environment != nil {
		return a.environment.Environ()
	}
	return os.Environ()
}
