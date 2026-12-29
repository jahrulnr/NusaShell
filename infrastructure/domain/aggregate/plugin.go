package aggregate

import (
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Plugin is an installed package. Files on disk are the component source of
// truth; this aggregate is identity, origin, state, and hydration health.
type Plugin struct {
	id            valueobject.PluginID
	version       string
	source        valueobject.PluginSource
	dir           string
	manifest      valueobject.PluginManifest
	enabled       bool
	config        valueobject.PluginConfigValues
	problem       string
	hooksApproved string
	installedAt   time.Time
	updatedAt     time.Time
}

func NewPlugin(id valueobject.PluginID, version string, source valueobject.PluginSource, now time.Time) (*Plugin, error) {
	if id.String() == "" {
		return nil, errPlugin("plugin id is required")
	}
	if err := source.Validate(); err != nil {
		return nil, err
	}
	return &Plugin{id: id, version: version, source: source, installedAt: now, updatedAt: now}, nil
}

type errPlugin string

func (e errPlugin) Error() string { return string(e) }

func (p *Plugin) ID() valueobject.PluginID               { return p.id }
func (p *Plugin) Version() string                        { return p.version }
func (p *Plugin) Source() valueobject.PluginSource       { return p.source }
func (p *Plugin) Dir() string                            { return p.dir }
func (p *Plugin) Manifest() valueobject.PluginManifest   { return p.manifest }
func (p *Plugin) Enabled() bool                          { return p.enabled }
func (p *Plugin) Config() valueobject.PluginConfigValues { return p.config }
func (p *Plugin) Problem() string                        { return p.problem }
func (p *Plugin) InstalledAt() time.Time                 { return p.installedAt }
func (p *Plugin) UpdatedAt() time.Time                   { return p.updatedAt }

// App is the manifest's nusashell block, honoured only for the builtin
// source: a program, rendered files, and launch arguments a third-party
// package must never reach. Nil for every other source and when the block
// failed validation.
func (p *Plugin) App() *valueobject.PluginApp {
	if p.source.Kind != enum.PluginSourceBuiltin {
		return nil
	}
	return p.manifest.App
}

// MissingConfig names the settings still required: the manifest's required
// keys plus whatever a switched-on app rule demands.
func (p *Plugin) MissingConfig(values valueobject.PluginConfigValues) []string {
	missing := p.manifest.MissingConfig(values)
	if app := p.App(); app != nil {
		missing = append(missing, app.Missing(values)...)
	}
	return missing
}

func (p *Plugin) Enable()  { p.enabled = true }
func (p *Plugin) Disable() { p.enabled = false }

// AllowHooks records the digest of the package content the owner allowed the
// plugin's hooks for (ADR-0023 §9). The answer holds for that content alone:
// a change to the files makes it stale, and HooksAllowed says so.
func (p *Plugin) AllowHooks(digest string) { p.hooksApproved = digest }

// StopHooks withdraws the hooks answer: the plugin's hooks run no more until
// the owner allows them again.
func (p *Plugin) StopHooks() { p.hooksApproved = "" }

// HooksApproved is the content digest the owner allowed the plugin's hooks
// for; "" means its hooks are not allowed.
func (p *Plugin) HooksApproved() string { return p.hooksApproved }

// HooksAllowed reports whether the plugin's hooks may run for the content its
// files hash to now: an answer exists and is for exactly that digest.
func (p *Plugin) HooksAllowed(digest string) bool {
	return p.hooksApproved != "" && p.hooksApproved == digest
}

// SetConfig replaces the non-sensitive user-config values stored with the plugin.
func (p *Plugin) SetConfig(config valueobject.PluginConfigValues) { p.config = config }

// Touch records when install state last changed.
func (p *Plugin) Touch(now time.Time) { p.updatedAt = now }

// SetInstalled records a successful reinstall of the package bits.
func (p *Plugin) SetInstalled(version string, now time.Time) {
	p.version = version
	p.problem = ""
	p.updatedAt = now
}

// Hydrate attaches the on-disk install projection after load. problem is a
// storage/hydration fact, not an install-time validation verdict.
func (p *Plugin) Hydrate(dir string, manifest valueobject.PluginManifest, problem string) {
	p.dir, p.manifest, p.problem = dir, manifest, problem
}

// HydrateState is the repository-only state restoration path; hooksApproved
// carries the content digest the owner allowed the plugin's hooks for, or "".
func (p *Plugin) HydrateState(enabled bool, installedAt, updatedAt time.Time, hooksApproved string) {
	p.enabled, p.installedAt, p.updatedAt, p.hooksApproved = enabled, installedAt, updatedAt, hooksApproved
}

// PluginMarketplace is a fetched marketplace catalog. Files on disk are the
// entry source of truth; the aggregate is identity, origin, and hydration health.
type PluginMarketplace struct {
	name      string
	source    valueobject.PluginSource
	dir       string
	revision  string
	addedAt   time.Time
	updatedAt time.Time
	entries   []valueobject.PluginMarketplaceEntry
	problem   string
}

func NewPluginMarketplace(name string, source valueobject.PluginSource, revision string, now time.Time) (*PluginMarketplace, error) {
	if _, err := valueobject.NewPluginID("plugin", name); err != nil || valueobject.IsReservedMarketplaceName(name) {
		return nil, errPlugin("plugin marketplace name is invalid or reserved")
	}
	if err := source.Validate(); err != nil {
		return nil, err
	}
	return &PluginMarketplace{name: name, source: source, revision: revision, addedAt: now, updatedAt: now}, nil
}

func (m *PluginMarketplace) Name() string                                  { return m.name }
func (m *PluginMarketplace) Source() valueobject.PluginSource              { return m.source }
func (m *PluginMarketplace) Dir() string                                   { return m.dir }
func (m *PluginMarketplace) Revision() string                              { return m.revision }
func (m *PluginMarketplace) AddedAt() time.Time                            { return m.addedAt }
func (m *PluginMarketplace) UpdatedAt() time.Time                          { return m.updatedAt }
func (m *PluginMarketplace) Entries() []valueobject.PluginMarketplaceEntry { return m.entries }
func (m *PluginMarketplace) Problem() string                               { return m.problem }

func (m *PluginMarketplace) SetRevision(revision string, now time.Time) {
	m.revision, m.updatedAt = revision, now
}

func (m *PluginMarketplace) Hydrate(dir string, entries []valueobject.PluginMarketplaceEntry, problem string) {
	m.dir, m.entries, m.problem = dir, entries, problem
}

func (m *PluginMarketplace) HydrateState(addedAt, updatedAt time.Time) {
	m.addedAt, m.updatedAt = addedAt, updatedAt
}
