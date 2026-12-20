// Package repoplugin stores installed plugin records and their cached files,
// and reads the four supported package manifest layouts into one inventory.
package repoplugin

import (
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
	db   *sql.DB
	root string
}

func New(db *sql.DB, root string) *Repository { return &Repository{db: db, root: root} }

// List answers every stored plugin, hydrated with the manifest currently on disk.
func (r *Repository) List(ctx context.Context) ([]*aggregate.Plugin, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, version, source, install_path, enabled, installed_at, updated_at, config FROM plugins ORDER BY id`)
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
	row := r.db.QueryRowContext(ctx, `SELECT id, version, source, install_path, enabled, installed_at, updated_at, config FROM plugins WHERE id = ?`, id.String())
	p, err := r.scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperror.New(apperror.StatusNotFound, "plugin not found", err)
	}
	return p, err
}

type scanner interface{ Scan(dest ...any) error }

func (r *Repository) scan(row scanner) (*aggregate.Plugin, error) {
	var ids, version, sourceRaw, rel, configRaw string
	var enabled, installedAt, updatedAt int64
	if err := row.Scan(&ids, &version, &sourceRaw, &rel, &enabled, &installedAt, &updatedAt, &configRaw); err != nil {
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
	p.HydrateState(enabled != 0, time.Unix(installedAt, 0), time.Unix(updatedAt, 0))
	config := valueobject.PluginConfigValues{}
	if configRaw != "" {
		if err := json.Unmarshal([]byte(configRaw), &config); err != nil {
			return nil, err
		}
	}
	p.SetConfig(config)
	dir := filepath.Join(r.root, filepath.FromSlash(rel))
	manifest, readErr := r.Read(context.Background(), dir, id.Name())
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
	_, err = r.db.ExecContext(ctx, `INSERT INTO plugins (id, version, source, install_path, enabled, installed_at, updated_at, config)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET version=excluded.version, source=excluded.source, install_path=excluded.install_path, enabled=excluded.enabled, updated_at=excluded.updated_at, config=excluded.config`,
		p.ID().String(), p.Version(), string(source), rel, boolInt(p.Enabled()), p.InstalledAt().Unix(), p.UpdatedAt().Unix(), string(config))
	return err
}

func (r *Repository) Delete(ctx context.Context, id valueobject.PluginID) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM plugins WHERE id = ?`, id.String())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.New(apperror.StatusNotFound, "plugin not found", sql.ErrNoRows)
	}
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
	readName, entries, _, readErr := r.ReadMarketplace(context.Background(), dir, source)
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
	return err
}

func (r *Repository) MarketplaceDelete(ctx context.Context, name string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM plugin_marketplaces WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperror.New(apperror.StatusNotFound, "plugin marketplace not found", sql.ErrNoRows)
	}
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
}

// Read normalizes one package directory. Disk layout and manifest syntax are
// storage mechanics; the resulting value object is the format-independent inventory.
func (r *Repository) Read(ctx context.Context, dir, fallbackName string) (valueobject.PluginManifest, error) {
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
		if st, err := os.Stat(candidate.path); err == nil && !st.IsDir() {
			manifestPath, format = candidate.path, candidate.format
			break
		}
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

	mcpServers, err := readDefaultMCP(dir)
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

	if len(raw.UserConfig) > 0 {
		var entries map[string]struct {
			Type        string `json:"type"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Sensitive   bool   `json:"sensitive"`
			Required    bool   `json:"required"`
			Default     any    `json:"default"`
		}
		if err := json.Unmarshal(raw.UserConfig, &entries); err != nil {
			return m, fmt.Errorf("userConfig: %w", err)
		}
		keys := make([]string, 0, len(entries))
		for key := range entries {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			v := entries[key]
			m.Components.UserConfig = append(m.Components.UserConfig, valueobject.PluginUserConfig{Key: key, Type: pluginUserConfigType(v.Type), Title: v.Title, Description: v.Description, Sensitive: v.Sensitive, Required: v.Required, Default: pluginUserConfigDefault(v.Default)})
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

func readDefaultMCP(root string) (map[string]valueobject.PluginMCPServer, error) {
	out := map[string]valueobject.PluginMCPServer{}
	for _, name := range []string{".mcp.json", "mcp.json"} {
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

// copyPackage copies src to final through a temp sibling and rename. .git is
// skipped, in-package symlinks are materialized, out-of-package symlinks and
// packages over 200 MiB are refused.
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
		if filepath.Base(rel) == ".git" {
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
				if entry.Name() == ".git" {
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
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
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
	if _, err := valueobject.NewPluginID("plugin", name); err != nil || name == "direct" {
		return "", errors.New("invalid plugin marketplace name")
	}
	final := filepath.Join(r.root, "marketplaces", name)
	if err := copyPackage(ctx, src, final); err != nil {
		return "", err
	}
	return final, nil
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
	if err := os.RemoveAll(filepath.Join(r.root, "cache", id.Marketplace(), id.Name())); err != nil {
		return err
	}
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
	Plugins []struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Version     string          `json:"version"`
		Category    string          `json:"category"`
		Source      json.RawMessage `json:"source"`
		Policy      struct {
			Installation string `json:"installation"`
		} `json:"policy"`
	} `json:"plugins"`
}

// ReadMarketplace normalizes the first marketplace manifest in the harnesses'
// precedence order and resolves every installable entry to NusaShell's source form.
func (r *Repository) ReadMarketplace(ctx context.Context, dir string, source valueobject.PluginSource) (string, []valueobject.PluginMarketplaceEntry, []string, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, nil, err
	}
	manifest := ""
	for _, rel := range []string{".claude-plugin/marketplace.json", ".agents/plugins/marketplace.json", ".cursor-plugin/marketplace.json"} {
		candidate := filepath.Join(dir, filepath.FromSlash(rel))
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			manifest = candidate
			break
		}
	}
	if manifest == "" {
		return "", nil, nil, drepo.ErrPluginMarketplaceNotFound
	}
	body, err := os.ReadFile(manifest)
	if err != nil {
		return "", nil, nil, err
	}
	var raw rawMarketplace
	if err := json.Unmarshal(body, &raw); err != nil {
		return "", nil, nil, fmt.Errorf("read %s: %w", manifest, err)
	}
	name := strings.TrimSpace(raw.Name)
	if _, err := valueobject.NewPluginID("plugin", name); err != nil || name == "direct" {
		return "", nil, nil, fmt.Errorf("invalid plugin marketplace name %q", name)
	}
	var entries []valueobject.PluginMarketplaceEntry
	var diags []string
	for _, item := range raw.Plugins {
		entryName := strings.TrimSpace(item.Name)
		if _, err := valueobject.NewPluginID(entryName, name); err != nil {
			diags = append(diags, fmt.Sprintf("marketplace entry %q skipped: invalid plugin name", entryName))
			continue
		}
		entry := valueobject.PluginMarketplaceEntry{Name: entryName, Description: item.Description, Version: item.Version, Category: item.Category, Installable: true}
		entry.Source, entry.Installable, entry.Reason = resolveMarketplaceEntrySource(dir, source, raw.Metadata.PluginRoot, item.Source)
		if item.Policy.Installation == "NOT_AVAILABLE" {
			entry.Installable, entry.Reason = false, "the marketplace marks it unavailable"
		}
		entries = append(entries, entry)
	}
	return name, entries, diags, nil
}

func resolveMarketplaceEntrySource(dir string, market valueobject.PluginSource, pluginRoot string, raw json.RawMessage) (valueobject.PluginSource, bool, string) {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return marketplacePathSource(dir, market, pluginRoot, text)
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
		return marketplacePathSource(dir, market, pluginRoot, object.Path)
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

func marketplacePathSource(dir string, market valueobject.PluginSource, pluginRoot, rel string) (valueobject.PluginSource, bool, string) {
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
	return valueobject.PluginSource{Kind: enum.PluginSourcePath, Path: filepath.Join(dir, filepath.FromSlash(subdir))}, true, ""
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
