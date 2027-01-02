// Package repoplugin stores installed plugin records and their cached files,
// and reads the four supported package manifest layouts into one inventory.
package repoplugin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

const maxPluginBytes = 200 << 20

// Repository is both the relational plugin store and the on-disk package store.
type Repository struct {
	db       *sql.DB
	root     string
	onChange func(id string, deleted bool)
	// digestMu guards the package digest cache: a turn reads plugin digests
	// from whatever goroutine it runs on, so the cache is one lock away.
	digestMu sync.Mutex
	digests  map[string]digestEntry
	// catalogs keeps each translated catalog parsed: it holds thousands of
	// entries and every read of a marketplace needs them. Its entries are
	// shared, so nobody writes to them.
	catalogMu sync.Mutex
	catalogs  map[string]parsedCatalog
}

type parsedCatalog struct {
	size    int64
	changed time.Time
	name    string
	entries []valueobject.PluginMarketplaceEntry
	diags   []string
}

func New(db *sql.DB, root string) *Repository { return &Repository{db: db, root: root} }

// OnChange registers the write notice; a nil fn leaves writes silent.
func (r *Repository) OnChange(fn func(string, bool)) { r.onChange = fn }

func (r *Repository) changed(id string, deleted bool) {
	if r.onChange != nil {
		r.onChange(id, deleted)
	}
}

// List answers every stored plugin, hydrated with the manifest currently on disk.
func (r *Repository) List(ctx context.Context) ([]*aggregate.Plugin, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, version, source, install_path, enabled, installed_at, updated_at, config, hooks_approved FROM plugins ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*aggregate.Plugin
	for rows.Next() {
		p, err := r.scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *Repository) Get(ctx context.Context, id valueobject.PluginID) (*aggregate.Plugin, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, version, source, install_path, enabled, installed_at, updated_at, config, hooks_approved FROM plugins WHERE id = ?`, id.String())
	p, err := r.scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.New(apperror.StatusNotFound, "plugin not found", err)
	}
	return p, err
}

type scanner interface{ Scan(dest ...any) error }

func (r *Repository) scan(row scanner) (*aggregate.Plugin, error) {
	var ids, version, sourceRaw, rel, configRaw, hooksApproved string
	var enabled, installedAt, updatedAt int64
	if err := row.Scan(&ids, &version, &sourceRaw, &rel, &enabled, &installedAt, &updatedAt, &configRaw, &hooksApproved); err != nil {
		return nil, err
	}
	id, err := valueobject.ParsePluginID(ids)
	if err != nil {
		return nil, err
	}
	var source valueobject.PluginSource
	if err := json.Unmarshal([]byte(sourceRaw), &source); err != nil {
		return nil, err
	}
	p, err := aggregate.NewPlugin(id, version, source, time.Unix(installedAt, 0))
	if err != nil {
		return nil, err
	}
	p.HydrateState(enabled != 0, time.Unix(installedAt, 0), time.Unix(updatedAt, 0), hooksApproved)
	config := valueobject.PluginConfigValues{}
	if configRaw != "" {
		if err := json.Unmarshal([]byte(configRaw), &config); err != nil {
			return nil, err
		}
	}
	p.SetConfig(config)
	dir := filepath.Join(r.root, filepath.FromSlash(rel))
	manifest, readErr := r.Read(context.Background(), dir, id.Name(), source.Format)
	problem := ""
	if readErr != nil {
		problem = readErr.Error()
		if errors.Is(readErr, fs.ErrNotExist) {
			problem = "installed files are missing"
		}
	}
	p.Hydrate(dir, manifest, problem)
	return p, nil
}

func (r *Repository) Save(ctx context.Context, p *aggregate.Plugin) error {
	if !safePluginVersionSegment(p.Version()) {
		return errors.New("plugin version must be one safe path segment")
	}
	source, err := json.Marshal(p.Source())
	if err != nil {
		return err
	}
	configValues := p.Config()
	if configValues == nil {
		configValues = valueobject.PluginConfigValues{}
	}
	config, err := json.Marshal(configValues)
	if err != nil {
		return err
	}
	rel := filepath.ToSlash(filepath.Join("cache", p.ID().Marketplace(), p.ID().Name(), p.Version()))
	_, err = r.db.ExecContext(ctx, `INSERT INTO plugins (id, version, source, install_path, enabled, installed_at, updated_at, config, hooks_approved)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET version=excluded.version, source=excluded.source, install_path=excluded.install_path, enabled=excluded.enabled, updated_at=excluded.updated_at, config=excluded.config, hooks_approved=excluded.hooks_approved`,
		p.ID().String(), p.Version(), string(source), rel, boolInt(p.Enabled()), p.InstalledAt().Unix(), p.UpdatedAt().Unix(), string(config), p.HooksApproved())
	if err != nil {
		return err
	}
	r.changed(p.ID().String(), false)
	return nil
}

func (r *Repository) Delete(ctx context.Context, id valueobject.PluginID) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM plugins WHERE id = ?`, id.String())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.New(apperror.StatusNotFound, "plugin not found", sql.ErrNoRows)
	}
	r.changed(id.String(), true)
	return nil
}

func safePluginVersionSegment(version string) bool {
	return version != "" && version != "." && version != ".." && !strings.ContainsAny(version, `/\`)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// MarketplaceList answers every stored marketplace, with entries re-read from disk.
func (r *Repository) MarketplaceList(ctx context.Context) ([]*aggregate.PluginMarketplace, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT name, source, install_path, revision, added_at, updated_at FROM plugin_marketplaces ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*aggregate.PluginMarketplace
	for rows.Next() {
		m, err := r.scanMarketplace(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *Repository) MarketplaceGet(ctx context.Context, name string) (*aggregate.PluginMarketplace, error) {
	row := r.db.QueryRowContext(ctx, `SELECT name, source, install_path, revision, added_at, updated_at FROM plugin_marketplaces WHERE name = ?`, name)
	m, err := r.scanMarketplace(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.New(apperror.StatusNotFound, "plugin marketplace not found", err)
	}
	return m, err
}

func (r *Repository) scanMarketplace(row scanner) (*aggregate.PluginMarketplace, error) {
	var name, sourceRaw, rel, revision string
	var addedAt, updatedAt int64
	if err := row.Scan(&name, &sourceRaw, &rel, &revision, &addedAt, &updatedAt); err != nil {
		return nil, err
	}
	var source valueobject.PluginSource
	if err := json.Unmarshal([]byte(sourceRaw), &source); err != nil {
		return nil, err
	}
	m, err := aggregate.NewPluginMarketplace(name, source, revision, time.Unix(addedAt, 0))
	if err != nil {
		return nil, err
	}
	m.HydrateState(time.Unix(addedAt, 0), time.Unix(updatedAt, 0))
	dir := filepath.Join(r.root, filepath.FromSlash(rel))
	readName, entries, _, _, readErr := r.ReadMarketplace(context.Background(), os.DirFS(dir), dir, source)
	problem := ""
	if readErr != nil {
		problem = readErr.Error()
		if errors.Is(readErr, fs.ErrNotExist) {
			problem = "marketplace files are missing"
		}
	} else if readName != name {
		problem = "marketplace manifest name changed"
	}
	m.Hydrate(dir, entries, problem)
	return m, nil
}

func (r *Repository) MarketplaceSave(ctx context.Context, m *aggregate.PluginMarketplace) error {
	source, err := json.Marshal(m.Source())
	if err != nil {
		return err
	}
	rel := filepath.ToSlash(filepath.Join("marketplaces", m.Name()))
	_, err = r.db.ExecContext(ctx, `INSERT INTO plugin_marketplaces (name, source, install_path, revision, added_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET source=excluded.source, install_path=excluded.install_path, revision=excluded.revision, updated_at=excluded.updated_at`,
		m.Name(), string(source), rel, m.Revision(), m.AddedAt().Unix(), m.UpdatedAt().Unix())
	if err != nil {
		return err
	}
	r.changed("", false)
	return nil
}

func (r *Repository) MarketplaceDelete(ctx context.Context, name string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM plugin_marketplaces WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.New(apperror.StatusNotFound, "plugin marketplace not found", sql.ErrNoRows)
	}
	r.changed("", false)
	return nil
}

// MarketplaceRepository adapts the shared plugin repository to the marketplace
// port. Go has no overloading, so List/Get/Save/Delete cannot live on the same
// concrete type beside the installed-plugin port.
type MarketplaceRepository struct{ repo *Repository }

func NewMarketplaceRepository(repo *Repository) *MarketplaceRepository {
	return &MarketplaceRepository{repo: repo}
}
func (r *MarketplaceRepository) List(ctx context.Context) ([]*aggregate.PluginMarketplace, error) {
	return r.repo.MarketplaceList(ctx)
}
func (r *MarketplaceRepository) Get(ctx context.Context, name string) (*aggregate.PluginMarketplace, error) {
	return r.repo.MarketplaceGet(ctx, name)
}
func (r *MarketplaceRepository) Save(ctx context.Context, m *aggregate.PluginMarketplace) error {
	return r.repo.MarketplaceSave(ctx, m)
}
func (r *MarketplaceRepository) Delete(ctx context.Context, name string) error {
	return r.repo.MarketplaceDelete(ctx, name)
}

type rawManifest struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Author      json.RawMessage `json:"author"`
	Homepage    string          `json:"homepage"`
	Repository  string          `json:"repository"`
	License     string          `json:"license"`
	Keywords    []string        `json:"keywords"`
	Skills      json.RawMessage `json:"skills"`
	Commands    json.RawMessage `json:"commands"`
	Agents      json.RawMessage `json:"agents"`
	Hooks       json.RawMessage `json:"hooks"`
	MCPServers  json.RawMessage `json:"mcpServers"`
	UserConfig  json.RawMessage `json:"userConfig"`
	Extensions  json.RawMessage `json:"extensions"`
	Nusashell   json.RawMessage `json:"nusashell"`
}

// Read normalizes one package directory. Disk layout and manifest syntax are
// storage mechanics; the resulting value object is the format-independent inventory.
func (r *Repository) Read(ctx context.Context, dir, fallbackName string, want enum.PluginFormat) (valueobject.PluginManifest, error) {
	if err := ctx.Err(); err != nil {
		return valueobject.PluginManifest{}, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return valueobject.PluginManifest{}, err
	}
	if !info.IsDir() {
		return valueobject.PluginManifest{}, fmt.Errorf("%s is not a directory", dir)
	}
	// A registry's skill is that one skill: whatever else lies in its folder was
	// not listed as part of it.
	if want == enum.PluginFormatBare {
		m := valueobject.PluginManifest{Name: fallbackName, Format: want, Components: valueobject.PluginComponents{MCPServers: map[string]valueobject.PluginMCPServer{}}}
		if st, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil || !st.Mode().IsRegular() {
			return valueobject.PluginManifest{}, drepo.ErrPluginFormatMissing
		}
		m.Components.Skills = []string{"."}
		m.Components.SkillRoots = []valueobject.PluginSkillRoot{{Dir: ".", Single: true}}
		return m, m.Validate()
	}
	format := enum.PluginFormatBare
	manifestPath := ""
	for _, candidate := range []struct {
		path   string
		format enum.PluginFormat
	}{
		{filepath.Join(dir, ".claude-plugin", "plugin.json"), enum.PluginFormatClaude},
		{filepath.Join(dir, ".codex-plugin", "plugin.json"), enum.PluginFormatCodex},
		{filepath.Join(dir, ".cursor-plugin", "plugin.json"), enum.PluginFormatCursor},
		{filepath.Join(dir, "plugin.json"), enum.PluginFormatAgentPlugins},
	} {
		if want != "" && candidate.format != want {
			continue
		}
		if st, err := os.Stat(candidate.path); err == nil && !st.IsDir() {
			manifestPath, format = candidate.path, candidate.format
			break
		}
	}
	if want != "" && manifestPath == "" {
		return valueobject.PluginManifest{}, drepo.ErrPluginFormatMissing
	}
	m := valueobject.PluginManifest{Name: fallbackName, Format: format, Components: valueobject.PluginComponents{MCPServers: map[string]valueobject.PluginMCPServer{}}}
	var raw rawManifest
	var body []byte
	if manifestPath != "" {
		body, err = os.ReadFile(manifestPath)
		if err != nil {
			return m, err
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return m, fmt.Errorf("read %s: %w", manifestPath, err)
		}
		m.Name = strings.TrimSpace(raw.Name)
		m.Version, m.Description, m.Homepage, m.Repository, m.License = raw.Version, raw.Description, raw.Homepage, raw.Repository, raw.License
		m.Keywords = append([]string(nil), raw.Keywords...)
		m.Author = parseAuthor(raw.Author)
		if m.Name == "" {
			return m, errors.New("plugin manifest requires name")
		}
	}
	if err := m.Validate(); err != nil {
		return m, err
	}

	defaultSkills := readDefaultSkills(dir)
	declaredSkills, err := readPathList(raw.Skills)
	if err != nil {
		return m, fmt.Errorf("skills: %w", err)
	}
	var missing []string
	skillRoots := map[string]bool{}
	declaredRoots := map[string]bool{}
	for _, d := range declaredSkills {
		full, err := confinedPath(dir, d.path, "skills")
		if err != nil {
			return m, err
		}
		if st, err := os.Stat(full); err != nil {
			missing = append(missing, "skills: "+d.declared)
		} else if st.IsDir() {
			declaredRoots[filepath.ToSlash(d.path)] = true
		}
	}
	if len(defaultSkills) > 0 {
		skillRoots["skills"] = true
	}
	if len(declaredSkills) > 0 && format == enum.PluginFormatCursor {
		skillRoots = map[string]bool{}
		for rel := range declaredRoots {
			skillRoots[rel] = true
		}
	} else {
		for rel := range declaredRoots {
			skillRoots[rel] = true
		}
	}
	for rel := range skillRoots {
		m.Components.SkillRoots = append(m.Components.SkillRoots, valueobject.PluginSkillRoot{Dir: rel})
	}
	sort.Slice(m.Components.SkillRoots, func(i, j int) bool { return m.Components.SkillRoots[i].Dir < m.Components.SkillRoots[j].Dir })

	skillSet := map[string]bool{}
	if len(declaredSkills) > 0 && format == enum.PluginFormatCursor {
		for _, d := range declaredSkills {
			full, err := confinedPath(dir, d.path, "skills")
			if err != nil {
				return m, err
			}
			skillSet[filepath.ToSlash(d.path)] = hasSkillFile(full)
		}
		for rel, ok := range skillSet {
			if ok {
				m.Components.Skills = append(m.Components.Skills, rel)
			}
		}
	} else {
		m.Components.Skills = append([]string(nil), defaultSkills...)
		for _, d := range declaredSkills {
			full, err := confinedPath(dir, d.path, "skills")
			if err != nil {
				return m, err
			}
			if hasSkillFile(full) && !containsString(m.Components.Skills, filepath.ToSlash(d.path)) {
				m.Components.Skills = append(m.Components.Skills, filepath.ToSlash(d.path))
			}
		}
	}
	if len(m.Components.Skills) == 0 {
		if st, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil && !st.IsDir() {
			if _, err := os.Stat(filepath.Join(dir, "skills")); os.IsNotExist(err) {
				m.Components.Skills = []string{"."}
				m.Components.SkillRoots = []valueobject.PluginSkillRoot{{Dir: ".", Single: true}}
			}
		}
	}

	// An Agent Plugins package is its skills and mcp.json. What lies beside them
	// belongs to another format, which a catalog that names this one did not
	// review.
	if want == enum.PluginFormatAgentPlugins {
		if m.Components.MCPServers, err = readMCP(dir, "mcp.json"); err != nil {
			return m, err
		}
		m.Components.UserConfig = environmentSettings(m.Components.MCPServers)
		sortUniqueStrings(&m.Components.Skills)
		return m, nil
	}

	commandsDefault := readComponentFiles(dir, "commands", format == enum.PluginFormatCursor)
	commandsDeclared, err := readPathList(raw.Commands)
	if err != nil {
		return m, fmt.Errorf("commands: %w", err)
	}
	var commandsMissing []string
	m.Components.Commands, commandsMissing, err = readDeclaredComponentFiles(dir, commandsDeclared, commandsDefault, "commands", format == enum.PluginFormatCursor)
	if err != nil {
		return m, err
	}
	missing = append(missing, commandsMissing...)
	agentsDefault := readComponentFiles(dir, "agents", format == enum.PluginFormatCursor)
	agentsDeclared, err := readPathList(raw.Agents)
	if err != nil {
		return m, fmt.Errorf("agents: %w", err)
	}
	var agentsMissing []string
	m.Components.Agents, agentsMissing, err = readDeclaredComponentFiles(dir, agentsDeclared, agentsDefault, "agents", format == enum.PluginFormatCursor)
	if err != nil {
		return m, err
	}
	missing = append(missing, agentsMissing...)

	hookSet := map[string]bool{}
	if st, err := os.Stat(filepath.Join(dir, "hooks", "hooks.json")); err == nil && !st.IsDir() {
		hookSet["hooks/hooks.json"] = true
	}
	if len(raw.Hooks) > 0 {
		var inline map[string]any
		if err := json.Unmarshal(raw.Hooks, &inline); err == nil && inline != nil {
			m.Components.HooksInline = append(m.Components.HooksInline, append(json.RawMessage(nil), raw.Hooks...))
		} else {
			hooksDeclared, err := readPathList(raw.Hooks)
			if err != nil {
				return m, fmt.Errorf("hooks: %w", err)
			}
			for _, d := range hooksDeclared {
				if _, err := confinedPath(dir, d.path, "hooks"); err != nil {
					return m, err
				}
				if st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(d.path))); err != nil {
					missing = append(missing, "hooks: "+d.declared)
				} else if !st.IsDir() {
					hookSet[filepath.ToSlash(d.path)] = true
				}
			}
		}
	}
	if format == enum.PluginFormatCodex && len(raw.Extensions) > 0 {
		var ext map[string]struct {
			Hooks json.RawMessage `json:"hooks"`
		}
		if err := json.Unmarshal(raw.Extensions, &ext); err == nil {
			if openai, ok := ext["com.openai"]; ok && len(openai.Hooks) > 0 {
				if rels, err := readPathList(openai.Hooks); err == nil {
					for _, d := range rels {
						if _, err := confinedPath(dir, d.path, "hooks"); err != nil {
							return m, err
						}
						if st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(d.path))); err != nil {
							missing = append(missing, "hooks: "+d.declared)
						} else if !st.IsDir() {
							hookSet[filepath.ToSlash(d.path)] = true
						}
					}
				}
			}
		}
	}
	for rel := range hookSet {
		m.Components.Hooks = append(m.Components.Hooks, rel)
	}

	mcpServers, err := readMCP(dir, ".mcp.json", "mcp.json")
	if err != nil {
		return m, err
	}
	if len(raw.MCPServers) > 0 {
		var inline map[string]valueobject.PluginMCPServer
		if err := json.Unmarshal(raw.MCPServers, &inline); err == nil && inline != nil {
			maps.Copy(mcpServers, inline)
		} else {
			var rel string
			if err := json.Unmarshal(raw.MCPServers, &rel); err != nil {
				return m, fmt.Errorf("mcpServers: must be a path or object")
			}
			full, err := confinedPath(dir, rel, "mcpServers")
			if err != nil {
				return m, err
			}
			declared, err := readMCPFile(full)
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					return m, fmt.Errorf("mcpServers: %w", err)
				}
				missing = append(missing, "mcpServers: "+strings.ReplaceAll(rel, "\\", "/"))
			} else {
				maps.Copy(mcpServers, declared)
			}
		}
	}
	m.Components.MCPServers = mcpServers
	// An Agent Plugins package has no settings of its own: the keys its servers
	// read from the host's environment are the settings the owner fills in.
	if format == enum.PluginFormatAgentPlugins && len(raw.UserConfig) == 0 {
		m.Components.UserConfig = environmentSettings(mcpServers)
	}

	if len(raw.UserConfig) > 0 {
		// The manifest's key order is the settings form's order — decode the
		// object token by token; a map would sort it alphabetically.
		dec := json.NewDecoder(bytes.NewReader(raw.UserConfig))
		open, err := dec.Token()
		if err != nil {
			return m, fmt.Errorf("userConfig: %w", err)
		}
		if delim, ok := open.(json.Delim); !ok || delim != '{' {
			return m, fmt.Errorf("userConfig: expected an object")
		}
		for dec.More() {
			tok, err := dec.Token()
			if err != nil {
				return m, fmt.Errorf("userConfig: %w", err)
			}
			key, _ := tok.(string)
			var v struct {
				Type        string `json:"type"`
				Title       string `json:"title"`
				Description string `json:"description"`
				Sensitive   bool   `json:"sensitive"`
				Required    bool   `json:"required"`
				Default     any    `json:"default"`
			}
			if err := dec.Decode(&v); err != nil {
				return m, fmt.Errorf("userConfig: %w", err)
			}
			m.Components.UserConfig = append(m.Components.UserConfig, valueobject.PluginUserConfig{Key: key, Type: pluginUserConfigType(v.Type), Title: v.Title, Description: v.Description, Sensitive: v.Sensitive, Required: v.Required, Default: pluginUserConfigDefault(v.Default)})
		}
		if _, err := dec.Token(); err != nil {
			return m, fmt.Errorf("userConfig: %w", err)
		}
	}
	if len(raw.Nusashell) > 0 {
		var app valueobject.PluginApp
		if err := json.Unmarshal(raw.Nusashell, &app); err != nil {
			m.AppProblem = "nusashell block: " + err.Error()
		} else if err := app.Validate(m.Components.UserConfig, m.Components.MCPServers); err != nil {
			m.AppProblem = "nusashell block: " + err.Error()
		} else {
			m.App = &app
		}
	}
	m.Components.Unsupported = unsupportedComponents(dir, body)
	m.Components.Missing = missing
	sortUniqueStrings(&m.Components.Skills)
	sortUniqueStrings(&m.Components.Commands)
	sortUniqueStrings(&m.Components.Agents)
	sortUniqueStrings(&m.Components.Hooks)
	sortUniqueStrings(&m.Components.Unsupported)
	sortUniqueStrings(&m.Components.Missing)
	return m, nil
}

// environmentSettings are the values the servers read from the environment, as
// the settings the owner fills in.
func environmentSettings(servers map[string]valueobject.PluginMCPServer) []valueobject.PluginUserConfig {
	settings := map[string]valueobject.PluginUserConfig{}
	for _, server := range servers {
		for _, entry := range server.EnvSettings() {
			entry.Required = entry.Required || settings[entry.Key].Required
			settings[entry.Key] = entry
		}
	}
	var out []valueobject.PluginUserConfig
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		out = append(out, settings[name])
	}
	return out
}

func pluginUserConfigType(kind string) string {
	entry := valueobject.PluginUserConfig{Type: kind}
	return entry.NormalizedType()
}

func pluginUserConfigDefault(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case string:
		return value
	case bool:
		if value {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	default:
		raw, err := json.Marshal(value)
		if err == nil {
			return string(raw)
		}
		return fmt.Sprint(value)
	}
}

func parseAuthor(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var obj struct {
		Name  string `json:"name"`
		Email string `json:"email"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	switch {
	case obj.Name != "" && obj.Email != "":
		return obj.Name + " <" + obj.Email + ">"
	case obj.Name != "":
		return obj.Name
	default:
		return obj.Email
	}
}

// declaredPath is one manifest-declared component path: declared keeps the
// manifest's spelling for missing-component reports, path is normalized for
// resolution and output.
type declaredPath struct {
	declared string
	path     string
}

func readPathList(raw json.RawMessage) ([]declaredPath, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var rawList []string
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		rawList = []string{one}
	} else {
		if err := json.Unmarshal(raw, &rawList); err != nil {
			return nil, err
		}
	}
	out := make([]declaredPath, 0, len(rawList))
	for _, rel := range rawList {
		declared := strings.ReplaceAll(rel, "\\", "/")
		norm := declared
		if norm != "." && norm != "./" {
			for strings.HasPrefix(norm, "./") {
				norm = strings.TrimPrefix(norm, "./")
			}
		}
		if norm == "./" {
			norm = "."
		}
		out = append(out, declaredPath{declared: declared, path: norm})
	}
	return out, nil
}

func confinedPath(root, rel, key string) (string, error) {
	slash := strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	if slash == "" || filepath.IsAbs(slash) || strings.HasPrefix(slash, "/") {
		return "", fmt.Errorf("%s path %q must be relative", key, rel)
	}
	clean := filepath.Clean(filepath.FromSlash(slash))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s path %q escapes the plugin root", key, rel)
	}
	rootEval, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(rootEval, clean)
	candidate := full
	for {
		if _, err := os.Lstat(candidate); err == nil {
			break
		}
		parent := filepath.Dir(candidate)
		if parent == candidate || parent == "." {
			break
		}
		candidate = parent
		if candidate == rootEval {
			break
		}
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err == nil {
		inside := resolved == rootEval || strings.HasPrefix(resolved, rootEval+string(filepath.Separator))
		if !inside {
			return "", fmt.Errorf("%s path %q escapes the plugin root through a symlink", key, rel)
		}
	}
	return full, nil
}

func hasSkillFile(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "SKILL.md"))
	return err == nil && !st.IsDir()
}

func readDefaultSkills(root string) []string {
	base := filepath.Join(root, "skills")
	var out []string
	entries, err := os.ReadDir(base)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() && hasSkillFile(filepath.Join(base, e.Name())) {
			out = append(out, "skills/"+e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func readComponentFiles(root, component string, txt bool) []string {
	base := filepath.Join(root, component)
	var out []string
	_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext == ".md" || (txt && ext == ".txt") {
			if rel, err := filepath.Rel(root, path); err == nil {
				out = append(out, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func readDeclaredComponentFiles(root string, declared []declaredPath, defaults []string, key string, txt bool) (files []string, missing []string, err error) {
	if len(declared) == 0 {
		return append([]string(nil), defaults...), nil, nil
	}
	for _, d := range declared {
		full, err := confinedPath(root, d.path, key)
		if err != nil {
			return nil, nil, err
		}
		st, err := os.Stat(full)
		if err != nil {
			missing = append(missing, key+": "+d.declared)
			continue
		}
		if !st.IsDir() {
			ext := strings.ToLower(filepath.Ext(full))
			if ext == ".md" || (txt && ext == ".txt") {
				files = append(files, filepath.ToSlash(d.path))
			}
			continue
		}
		_ = filepath.WalkDir(full, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(path))
			if ext == ".md" || (txt && ext == ".txt") {
				if r, err := filepath.Rel(root, path); err == nil {
					files = append(files, filepath.ToSlash(r))
				}
			}
			return nil
		})
	}
	sortUniqueStrings(&files)
	return files, missing, nil
}

func readMCPFile(path string) (map[string]valueobject.PluginMCPServer, error) {
	out := map[string]valueobject.PluginMCPServer{}
	body, err := os.ReadFile(path)
	if err != nil {
		return out, err
	}
	var wrapped struct {
		MCPServers map[string]valueobject.PluginMCPServer `json:"mcpServers"`
	}
	if err := json.Unmarshal(body, &wrapped); err == nil && wrapped.MCPServers != nil {
		return wrapped.MCPServers, nil
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func readMCP(root string, names ...string) (map[string]valueobject.PluginMCPServer, error) {
	out := map[string]valueobject.PluginMCPServer{}
	for _, name := range names {
		path := filepath.Join(root, name)
		if !isFile(path) {
			continue
		}
		servers, err := readMCPFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		maps.Copy(out, servers)
	}
	return out, nil
}

func unsupportedComponents(root string, body []byte) []string {
	set := map[string]bool{}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(body, &keys); err == nil {
		for _, name := range []string{"lspServers", "outputStyles", "workflows", "themes", "monitors", "channels", "dependencies", "experimental"} {
			if _, ok := keys[name]; ok {
				set[name] = true
			}
		}
	}
	for file, name := range map[string]string{".lsp.json": "lspServers", "output-styles": "outputStyles", "workflows": "workflows", "themes": "themes", "monitors": "monitors", "bin": "bin", "rules": "rules"} {
		if _, err := os.Stat(filepath.Join(root, file)); err == nil {
			set[name] = true
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	return out
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func containsString(list []string, want string) bool {
	return slices.Contains(list, want)
}

func sortUniqueStrings(list *[]string) {
	sort.Strings(*list)
	out := (*list)[:0]
	for _, v := range *list {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	*list = out
}

// skipPackageDir reports whether a directory is left out of an installed
// package: .git holds history no update should ship, and __pycache__ is
// Python's own cache — leaving it out means an update cannot deliver one, and
// Python writes it again when a hook runs.
func skipPackageDir(name string) bool {
	return name == ".git" || name == "__pycache__"
}

// copyPackage copies src to final through a temp sibling and rename. .git and
// __pycache__ are skipped, a file keeps its executable bit, in-package symlinks are
// materialized, out-of-package symlinks and packages over 200 MiB are refused.
func copyPackage(ctx context.Context, src, final string) error {
	rootEval, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	parent := filepath.Dir(final)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".copy-")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()
	var total int64
	activeDirs := map[string]bool{}
	var copyOne func(actual, rel string) error
	copyOne = func(actual, rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if skipPackageDir(filepath.Base(rel)) {
			return filepath.SkipDir
		}
		info, err := os.Lstat(actual)
		if err != nil {
			return err
		}
		dest := filepath.Join(tmp, rel)
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(actual)
			if err != nil {
				return err
			}
			if resolved != rootEval && !strings.HasPrefix(resolved, rootEval+string(filepath.Separator)) {
				return fmt.Errorf("symlink %s leaves the plugin root", rel)
			}
			actual = resolved
			info, err = os.Stat(actual)
			if err != nil {
				return err
			}
		}
		if info.IsDir() {
			if activeDirs[actual] {
				return fmt.Errorf("symlink %s recursively contains the plugin package", rel)
			}
			activeDirs[actual] = true
			defer delete(activeDirs, actual)
			if err := os.MkdirAll(dest, 0o700); err != nil {
				return err
			}
			entries, err := os.ReadDir(actual)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if skipPackageDir(entry.Name()) {
					continue
				}
				if err := copyOne(filepath.Join(actual, entry.Name()), filepath.Join(rel, entry.Name())); err != nil {
					return err
				}
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", rel)
		}
		total += info.Size()
		if total > maxPluginBytes {
			return errors.New("plugin package exceeds 200 MiB")
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return err
		}
		in, err := os.Open(actual)
		if err != nil {
			return err
		}
		// Installing a package keeps each file runnable: a file the source
		// marked executable (any x bit) stays executable (ADR-0023 §9), so a
		// hook script the package ships can start. Nothing else keeps a mode.
		mode := os.FileMode(0o600)
		if info.Mode().Perm()&0o111 != 0 {
			mode = 0o700
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			_ = in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		inCloseErr := in.Close()
		outCloseErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if inCloseErr != nil {
			return inCloseErr
		}
		return outCloseErr
	}
	if err := copyOne(rootEval, "."); err != nil {
		return err
	}
	backup := ""
	if _, err := os.Stat(final); err == nil {
		backup = final + ".old-" + fmt.Sprint(time.Now().UnixNano())
		if err := os.Rename(final, backup); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, final); err != nil {
		if backup != "" {
			_ = os.Rename(backup, final)
		}
		return err
	}
	ok = true
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return nil
}

// Store copies src into cache/<marketplace>/<name>/<version>.
func (r *Repository) Store(ctx context.Context, src string, id valueobject.PluginID, version string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(version) == "" {
		return "", errors.New("plugin version is required")
	}
	if !safePluginVersionSegment(version) {
		return "", errors.New("plugin version must be one safe path segment")
	}
	final := filepath.Join(r.root, "cache", id.Marketplace(), id.Name(), version)
	if err := copyPackage(ctx, src, final); err != nil {
		return "", err
	}
	// The tree was just replaced: its digest is recomputed on the next read.
	r.forgetDigests(final)
	versions := filepath.Join(r.root, "cache", id.Marketplace(), id.Name())
	entries, err := os.ReadDir(versions)
	if err == nil {
		for _, entry := range entries {
			if entry.Name() != version {
				_ = os.RemoveAll(filepath.Join(versions, entry.Name()))
			}
		}
	}
	return final, nil
}

// StoreMarketplace copies the fetched marketplace into marketplaces/<name>.
func (r *Repository) StoreMarketplace(ctx context.Context, src, name string) (string, error) {
	if _, err := valueobject.NewPluginID("plugin", name); err != nil || valueobject.IsReservedMarketplaceName(name) {
		return "", errors.New("invalid plugin marketplace name")
	}
	final := filepath.Join(r.root, "marketplaces", name)
	if err := copyPackage(ctx, src, final); err != nil {
		return "", err
	}
	return final, nil
}

// StoreCatalog writes the catalog of a marketplace NusaShell keeps itself.
func (r *Repository) StoreCatalog(ctx context.Context, catalog valueobject.PluginCatalog) (string, error) {
	tmp, err := os.MkdirTemp("", "nusashell-plugin-catalog-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	body, err := json.Marshal(catalog)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(tmp, drepo.PluginCatalogFile), body, 0o600); err != nil {
		return "", err
	}
	return r.StoreMarketplace(ctx, tmp, catalog.Name)
}

func (r *Repository) RemoveMarketplace(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(r.root, "marketplaces", name))
}

func (r *Repository) Remove(ctx context.Context, id valueobject.PluginID, keepData bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cache := filepath.Join(r.root, "cache", id.Marketplace(), id.Name())
	if err := os.RemoveAll(cache); err != nil {
		return err
	}
	r.forgetDigests(cache)
	if !keepData {
		return os.RemoveAll(filepath.Join(r.root, "data", id.String()))
	}
	return nil
}

func (r *Repository) DataDir(id valueobject.PluginID) (string, error) {
	dir := filepath.Join(r.root, "data", id.String())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

type rawMarketplace struct {
	Name     string `json:"name"`
	Metadata struct {
		PluginRoot string `json:"pluginRoot"`
	} `json:"metadata"`
	Nusashell struct {
		SuggestedMarketplaces []struct {
			Name        string  `json:"name"`
			Title       string  `json:"title"`
			Description string  `json:"description"`
			URL         string  `json:"url"`
			Subdir      string  `json:"subdir"`
			Plugins     int     `json:"plugins"`
			DownloadMB  float64 `json:"downloadMB"`
			Live        bool    `json:"live"`
		} `json:"suggestedMarketplaces"`
	} `json:"nusashell"`
	Plugins []struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Version     string          `json:"version"`
		Category    string          `json:"category"`
		Author      json.RawMessage `json:"author"`
		Homepage    string          `json:"homepage"`
		Source      json.RawMessage `json:"source"`
		Nusashell   struct {
			Title string `json:"title"`
			Needs []struct {
				Kind    string `json:"kind"`
				Name    string `json:"name"`
				Hint    string `json:"hint"`
				Command string `json:"command"`
			} `json:"needs"`
			Systems []string `json:"systems"`
		} `json:"nusashell"`
		Policy struct {
			Installation string `json:"installation"`
		} `json:"policy"`
	} `json:"plugins"`
}

// ReadMarketplace normalizes the first marketplace manifest in the harnesses'
// precedence order and resolves every installable entry to NusaShell's source
// form. fsys is the marketplace root — os.DirFS for a fetched or stored
// directory, the embedded catalog for the builtin source — and hostDir is the
// directory behind it, needed only to give path-source entries absolute paths.
func (r *Repository) ReadMarketplace(ctx context.Context, fsys fs.FS, hostDir string, source valueobject.PluginSource) (string, []valueobject.PluginMarketplaceEntry, []valueobject.SuggestedMarketplace, []string, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, nil, nil, err
	}
	manifest := ""
	for _, rel := range []string{".claude-plugin/marketplace.json", ".agents/plugins/marketplace.json", ".cursor-plugin/marketplace.json"} {
		if st, err := fs.Stat(fsys, rel); err == nil && !st.IsDir() {
			manifest = rel
			break
		}
	}
	if manifest == "" {
		return r.readCatalog(fsys, hostDir)
	}
	body, err := fs.ReadFile(fsys, manifest)
	if err != nil {
		return "", nil, nil, nil, err
	}
	var raw rawMarketplace
	if err := json.Unmarshal(body, &raw); err != nil {
		return "", nil, nil, nil, fmt.Errorf("read %s: %w", manifest, err)
	}
	name := strings.TrimSpace(raw.Name)
	if _, err := valueobject.NewPluginID("plugin", name); err != nil {
		return "", nil, nil, nil, fmt.Errorf("invalid plugin marketplace name %q", name)
	}
	var entries []valueobject.PluginMarketplaceEntry
	var suggested []valueobject.SuggestedMarketplace
	var diags []string
	for _, item := range raw.Plugins {
		entryName := strings.TrimSpace(item.Name)
		if _, err := valueobject.NewPluginID(entryName, name); err != nil {
			diags = append(diags, fmt.Sprintf("marketplace entry %q skipped: invalid plugin name", entryName))
			continue
		}
		entry := valueobject.PluginMarketplaceEntry{Name: entryName, Description: item.Description, Version: item.Version, Category: item.Category,
			Title: item.Nusashell.Title, Publisher: marketplaceAuthorName(item.Author), Homepage: marketplaceHomepage(item.Homepage),
			Systems: append([]string(nil), item.Nusashell.Systems...), Installable: true}
		entry.Needs = marketplaceNeeds(entryName, item.Nusashell.Needs, &diags)
		entry.Source, entry.Installable, entry.Reason = resolveMarketplaceEntrySource(hostDir, source, raw.Metadata.PluginRoot, item.Source)
		if item.Policy.Installation == "NOT_AVAILABLE" {
			entry.Installable, entry.Reason = false, "the marketplace marks it unavailable"
		}
		entries = append(entries, entry)
	}
	if source.Kind == enum.PluginSourceBuiltin {
		for _, item := range raw.Nusashell.SuggestedMarketplaces {
			suggestedName := strings.TrimSpace(item.Name)
			if _, err := valueobject.NewPluginID("plugin", suggestedName); err != nil {
				diags = append(diags, fmt.Sprintf("suggested marketplace %q skipped: invalid name", suggestedName))
				continue
			}
			suggested = append(suggested, valueobject.SuggestedMarketplace{Name: suggestedName, Title: item.Title,
				Description: item.Description, URL: item.URL, Subdir: item.Subdir, Plugins: item.Plugins, DownloadMB: item.DownloadMB, Live: item.Live})
		}
	}
	return name, entries, suggested, diags, nil
}

// readCatalog reads a catalog NusaShell translated when it fetched it. The
// entries were resolved then; what is checked again is what an edited file could
// turn into a different kind of install.
func (r *Repository) readCatalog(fsys fs.FS, hostDir string) (string, []valueobject.PluginMarketplaceEntry, []valueobject.SuggestedMarketplace, []string, error) {
	var size int64
	var changed time.Time
	if st, err := fs.Stat(fsys, drepo.PluginCatalogFile); err == nil {
		size, changed = st.Size(), st.ModTime()
	}
	r.catalogMu.Lock()
	kept, ok := r.catalogs[hostDir]
	r.catalogMu.Unlock()
	if ok && hostDir != "" && kept.size == size && kept.changed.Equal(changed) {
		return kept.name, kept.entries, nil, kept.diags, nil
	}
	body, err := fs.ReadFile(fsys, drepo.PluginCatalogFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, nil, nil, drepo.ErrPluginMarketplaceNotFound
	}
	if err != nil {
		return "", nil, nil, nil, err
	}
	var catalog valueobject.PluginCatalog
	if err := json.Unmarshal(body, &catalog); err != nil {
		return "", nil, nil, nil, fmt.Errorf("read %s: %w", drepo.PluginCatalogFile, err)
	}
	if _, err := valueobject.NewPluginID("plugin", catalog.Name); err != nil {
		return "", nil, nil, nil, fmt.Errorf("invalid plugin marketplace name %q", catalog.Name)
	}
	diags := catalog.Diagnostics
	entries := make([]valueobject.PluginMarketplaceEntry, 0, len(catalog.Entries))
	for _, entry := range catalog.Entries {
		if _, err := valueobject.NewPluginID(entry.Name, catalog.Name); err != nil {
			diags = append(diags, fmt.Sprintf("marketplace entry %q skipped: invalid plugin name", entry.Name))
			continue
		}
		if entry.Installable && !entry.Source.Pinned() {
			diags = append(diags, fmt.Sprintf("marketplace entry %q skipped: its source is not one fixed package", entry.Name))
			continue
		}
		entry.Homepage = marketplaceHomepage(entry.Homepage)
		entries = append(entries, entry)
	}
	if strings.HasPrefix(hostDir, filepath.Join(r.root, "marketplaces")+string(filepath.Separator)) {
		r.catalogMu.Lock()
		if r.catalogs == nil {
			r.catalogs = map[string]parsedCatalog{}
		}
		r.catalogs[hostDir] = parsedCatalog{size: size, changed: changed, name: catalog.Name, entries: entries, diags: diags}
		r.catalogMu.Unlock()
	}
	return catalog.Name, entries, nil, diags, nil
}

// marketplaceAuthorName reads the publisher from an author field in either
// the string or the {name, email, url} object form; only the name survives.
func marketplaceAuthorName(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	return strings.TrimSpace(obj.Name)
}

// marketplaceHomepage keeps only https homepages; anything else is dropped
// rather than shown as a link the owner could be sent to in plaintext.
func marketplaceHomepage(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "https://") {
		return raw
	}
	return ""
}

// marketplaceNeeds normalizes the nusashell.needs block. An unknown kind is a
// diagnostic, not a crash; a command on a non-program need is dropped the same
// way, since only program needs run anything.
func marketplaceNeeds(entryName string, raw []struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Hint    string `json:"hint"`
	Command string `json:"command"`
}, diags *[]string) []valueobject.PluginNeed {
	var out []valueobject.PluginNeed
	for _, item := range raw {
		kind := valueobject.PluginNeedKind(strings.TrimSpace(item.Kind))
		switch kind {
		case valueobject.PluginNeedAccount, valueobject.PluginNeedKey, valueobject.PluginNeedProgram, valueobject.PluginNeedService:
		default:
			*diags = append(*diags, fmt.Sprintf("marketplace entry %q need %q skipped: unknown kind %q", entryName, item.Name, item.Kind))
			continue
		}
		need := valueobject.PluginNeed{Kind: kind, Name: strings.TrimSpace(item.Name), Hint: strings.TrimSpace(item.Hint)}
		if kind == valueobject.PluginNeedProgram {
			need.Command = strings.TrimSpace(item.Command)
		} else if item.Command != "" {
			*diags = append(*diags, fmt.Sprintf("marketplace entry %q need %q dropped a command: only program needs run one", entryName, item.Name))
		}
		out = append(out, need)
	}
	return out
}

func resolveMarketplaceEntrySource(hostDir string, market valueobject.PluginSource, pluginRoot string, raw json.RawMessage) (valueobject.PluginSource, bool, string) {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return marketplacePathSource(hostDir, market, pluginRoot, text)
	}
	var object struct {
		Kind    string `json:"source"`
		Repo    string `json:"repo"`
		URL     string `json:"url"`
		Path    string `json:"path"`
		Ref     string `json:"ref"`
		SHA     string `json:"sha"`
		Subdir  string `json:"subdir"`
		Package string `json:"package"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		return valueobject.PluginSource{}, false, "the entry source is not valid JSON"
	}
	kind := object.Kind
	switch kind {
	case "github":
		if strings.TrimSpace(object.Repo) == "" {
			return valueobject.PluginSource{}, false, "github source requires repo"
		}
		return valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: "https://github.com/" + strings.TrimSuffix(object.Repo, ".git") + ".git", Ref: object.Ref, SHA: object.SHA}, true, ""
	case "url":
		return valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: object.URL, Ref: object.Ref, SHA: object.SHA}, true, ""
	case "git-subdir":
		subdir, ok := marketplaceRelativeSubdir(object.Path)
		if !ok {
			return valueobject.PluginSource{}, false, "the entry path escapes the marketplace root"
		}
		return valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: object.URL, Ref: object.Ref, SHA: object.SHA, Subdir: subdir}, true, ""
	case "local":
		return marketplacePathSource(hostDir, market, pluginRoot, object.Path)
	case "npm":
		src := valueobject.PluginSource{Kind: enum.PluginSourceNPM, Package: object.Package, Version: object.Version}
		if err := src.Validate(); err != nil {
			return valueobject.PluginSource{}, false, err.Error()
		}
		return src, true, ""
	case "archive", "command":
		return valueobject.PluginSource{}, false, kind + " sources are not supported yet"
	default:
		if kind == "" {
			kind = "unknown"
		}
		return valueobject.PluginSource{}, false, kind + " sources are not supported yet"
	}
}

func marketplacePathSource(hostDir string, market valueobject.PluginSource, pluginRoot, rel string) (valueobject.PluginSource, bool, string) {
	rel = strings.TrimSpace(rel)
	if after, ok := strings.CutPrefix(rel, "./"); ok {
		rel = after
	} else if pluginRoot != "" {
		root, ok := marketplaceRelativeSubdir(pluginRoot)
		if !ok {
			return valueobject.PluginSource{}, false, "the marketplace plugin root escapes the marketplace root"
		}
		if _, ok := marketplaceRelativeSubdir(rel); !ok {
			return valueobject.PluginSource{}, false, "the entry path escapes the marketplace root"
		}
		rel = path.Join(root, rel)
	}
	subdir, ok := marketplaceRelativeSubdir(rel)
	if !ok {
		return valueobject.PluginSource{}, false, "the entry path escapes the marketplace root"
	}
	if market.Kind == enum.PluginSourceGit {
		joined := path.Join(market.Subdir, subdir)
		if market.Subdir == "" {
			joined = subdir
		}
		return valueobject.PluginSource{Kind: enum.PluginSourceGit, URL: market.URL, Ref: market.Ref, SHA: market.SHA, Subdir: joined}, true, ""
	}
	if market.Kind == enum.PluginSourceBuiltin {
		return valueobject.PluginSource{Kind: enum.PluginSourceBuiltin, Path: path.Join(market.Path, subdir)}, true, ""
	}
	return valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: filepath.Join(hostDir, filepath.FromSlash(subdir))}, true, ""
}

func marketplaceRelativeSubdir(rel string) (string, bool) {
	slash := strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	if slash == "" || path.IsAbs(slash) {
		return "", false
	}
	clean := path.Clean(slash)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains("/"+slash+"/", "/../") {
		return "", false
	}
	return clean, true
}
