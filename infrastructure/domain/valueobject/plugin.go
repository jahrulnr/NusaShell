package valueobject

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

var pluginIDPart = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var npmPackageName = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)
var npmExactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

// PluginID is name@marketplace. Direct folder and git installs use the
// marketplace "direct".
type PluginID struct {
	name        string
	marketplace string
}

func NewPluginID(name, marketplace string) (PluginID, error) {
	if !pluginIDPart.MatchString(name) || !pluginIDPart.MatchString(marketplace) {
		return PluginID{}, errors.New("plugin name and marketplace are 1-64 lowercase letters, digits, dot, underscore or dash, starting with a letter or digit")
	}
	return PluginID{name: name, marketplace: marketplace}, nil
}

func ParsePluginID(s string) (PluginID, error) {
	name, marketplace, ok := strings.Cut(strings.TrimSpace(s), "@")
	if !ok || name == "" || marketplace == "" || strings.Contains(marketplace, "@") {
		return PluginID{}, errors.New("plugin id is name@marketplace")
	}
	return NewPluginID(name, marketplace)
}

func (id PluginID) String() string {
	if id.name == "" {
		return ""
	}
	return id.name + "@" + id.marketplace
}
func (id PluginID) Name() string        { return id.name }
func (id PluginID) Marketplace() string { return id.marketplace }

// PluginSource is the install origin retained for update.
type PluginSource struct {
	Kind    enum.PluginSourceKind `json:"kind"`
	Path    string                `json:"path,omitempty"`
	URL     string                `json:"url,omitempty"`
	Ref     string                `json:"ref,omitempty"`
	SHA     string                `json:"sha,omitempty"`
	Subdir  string                `json:"subdir,omitempty"`
	Package string                `json:"package,omitempty"`
	Version string                `json:"version,omitempty"`
}

func (s PluginSource) Validate() error {
	switch s.Kind {
	case enum.PluginSourcePath:
		if !path.IsAbs(strings.ReplaceAll(s.Path, "\\", "/")) && !strings.HasPrefix(s.Path, "/") {
			return errors.New("a path plugin source needs an absolute path")
		}
	case enum.PluginSourceGit:
		if strings.TrimSpace(s.URL) == "" {
			return errors.New("a git plugin source needs a URL")
		}
		u := strings.TrimSpace(s.URL)
		if !(strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "ssh://") || strings.HasPrefix(u, "git@") || strings.HasPrefix(u, "file://")) {
			return errors.New("a git plugin source URL is https, ssh, git@ or file")
		}
	case enum.PluginSourceNPM:
		if !npmPackageName.MatchString(s.Package) {
			return errors.New("an npm plugin source needs a package name")
		}
		if !npmExactVersion.MatchString(s.Version) {
			return errors.New("an npm plugin source needs an exact version")
		}
	default:
		return errors.New("plugin source kind is path, git, or npm")
	}
	if s.SHA != "" {
		if len(s.SHA) < 7 || len(s.SHA) > 40 {
			return errors.New("plugin source sha is 7-40 hex characters")
		}
		for _, r := range s.SHA {
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
				return errors.New("plugin source sha is hexadecimal")
			}
		}
	}
	if s.Subdir != "" {
		slash := strings.ReplaceAll(s.Subdir, "\\", "/")
		clean := path.Clean(slash)
		if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains("/"+slash+"/", "/../") {
			return errors.New("plugin source subdir stays inside the repository")
		}
	}
	return nil
}

// PluginMarketplaceEntry is one marketplace listing after source resolution.
// Installable false keeps the entry visible with the reason it cannot install.
type PluginMarketplaceEntry struct {
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Version     string       `json:"version,omitempty"`
	Category    string       `json:"category,omitempty"`
	Source      PluginSource `json:"source"`
	Installable bool         `json:"installable"`
	Reason      string       `json:"reason,omitempty"`
}

// PluginMCPServer is one MCP server declaration, with values still
// unexpanded. Expansion is install/runtime work, not manifest identity.
type PluginMCPServer struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func (s PluginMCPServer) NormalizedType() string {
	if s.Type != "" {
		return s.Type
	}
	if s.Command != "" {
		return "stdio"
	}
	return "http"
}

// PluginVars are what a plugin's text may name: its installed root and its
// persistent data directory. Every harness's spelling expands.
type PluginVars struct {
	Root   string             `json:"root"`
	Data   string             `json:"data"`
	Config PluginConfigValues `json:"config,omitempty"`
	Secret map[string]bool    `json:"secret,omitempty"`
}

// Expand replaces the plugin variable spellings every harness uses. Unknown
// ${...} references stay as written for later expansion stages.
func (v PluginVars) Expand(s string) string {
	replacer := strings.NewReplacer(
		"${CLAUDE_PLUGIN_ROOT}", v.Root,
		"${PLUGIN_ROOT}", v.Root,
		"${CURSOR_PLUGIN_ROOT}", v.Root,
		"${CLAUDE_PLUGIN_DATA}", v.Data,
		"${PLUGIN_DATA}", v.Data,
	)
	s = replacer.Replace(s)
	return pluginUserConfigVar.ReplaceAllStringFunc(s, func(token string) string {
		parts := pluginUserConfigVar.FindStringSubmatch(token)
		if len(parts) != 2 {
			return token
		}
		return v.Config[parts[1]]
	})
}

var pluginUserConfigVar = regexp.MustCompile(`\$\{user_config\.([^}]+)\}`)

// Env is the variable set a plugin process is started with.
func (v PluginVars) Env() map[string]string {
	out := map[string]string{
		"CLAUDE_PLUGIN_ROOT": v.Root,
		"PLUGIN_ROOT":        v.Root,
		"CURSOR_PLUGIN_ROOT": v.Root,
		"CLAUDE_PLUGIN_DATA": v.Data,
		"PLUGIN_DATA":        v.Data,
	}
	for key, value := range v.Config {
		out["CLAUDE_PLUGIN_OPTION_"+pluginOptionEnvKey(key)] = value
	}
	return out
}

func pluginOptionEnvKey(key string) string {
	key = strings.ToUpper(key)
	var b strings.Builder
	for _, r := range key {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// ForText is the expansion environment for prompt text. Sensitive values are
// process configuration, never skill or command prose, so they expand empty there.
func (v PluginVars) ForText() PluginVars {
	out := PluginVars{Root: v.Root, Data: v.Data, Config: PluginConfigValues{}, Secret: v.Secret}
	for key, value := range v.Config {
		if v.Secret[key] {
			continue
		}
		out.Config[key] = value
	}
	return out
}

var launchEnvVar = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

// Launch is the server as it starts: plugin variables first, then host
// environment variables for the references that remain. user_config references
// deliberately do not match the environment-name grammar and survive for the
// configuration stage. Stdio servers receive the plugin variables in env, with
// the server's own entries winning.
func (s PluginMCPServer) Launch(v PluginVars, environ []string) PluginMCPServer {
	values := map[string]string{}
	for _, entry := range environ {
		if name, value, ok := strings.Cut(entry, "="); ok {
			values[name] = value
		}
	}
	expand := func(text string) string {
		text = v.Expand(text)
		return launchEnvVar.ReplaceAllStringFunc(text, func(token string) string {
			parts := launchEnvVar.FindStringSubmatch(token)
			if len(parts) != 3 {
				return token
			}
			if value, ok := values[parts[1]]; ok {
				return value
			}
			return parts[2]
		})
	}
	out := PluginMCPServer{Type: s.Type, Command: expand(s.Command), URL: expand(s.URL)}
	out.Args = make([]string, len(s.Args))
	for i, arg := range s.Args {
		out.Args[i] = expand(arg)
	}
	out.Env = make(map[string]string, len(s.Env))
	for name, value := range s.Env {
		out.Env[name] = expand(value)
	}
	out.Headers = make(map[string]string, len(s.Headers))
	for name, value := range s.Headers {
		out.Headers[name] = expand(value)
	}
	if out.NormalizedType() == "stdio" {
		merged := v.Env()
		maps.Copy(merged, out.Env)
		out.Env = merged
	}
	return out
}

// PluginConfigValues are the stored or effective user-config values by key.
type PluginConfigValues map[string]string

// PluginUserConfig is one Claude user-config setting declaration.
type PluginUserConfig struct {
	Key         string `json:"key"`
	Type        string `json:"type,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Sensitive   bool   `json:"sensitive,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
}

// NormalizedType is the harness type, with unknown spellings read as string.
func (c PluginUserConfig) NormalizedType() string {
	switch strings.ToLower(strings.TrimSpace(c.Type)) {
	case "number":
		return "number"
	case "boolean":
		return "boolean"
	case "directory":
		return "directory"
	case "file":
		return "file"
	default:
		return "string"
	}
}

// CheckConfig validates values against the declared keys and scalar types.
func (m PluginManifest) CheckConfig(v PluginConfigValues) error {
	declared := map[string]PluginUserConfig{}
	for _, entry := range m.Components.UserConfig {
		declared[entry.Key] = entry
	}
	for key, value := range v {
		entry, ok := declared[key]
		if !ok {
			return fmt.Errorf("unknown plugin config key %q", key)
		}
		switch entry.NormalizedType() {
		case "number":
			if _, err := strconv.ParseFloat(value, 64); err != nil {
				return fmt.Errorf("plugin config %s must be a number", key)
			}
		case "boolean":
			if value != "true" && value != "false" {
				return fmt.Errorf("plugin config %s must be true or false", key)
			}
		}
	}
	return nil
}

// MissingConfig names required keys with neither an effective value nor a default.
func (m PluginManifest) MissingConfig(v PluginConfigValues) []string {
	var missing []string
	for _, entry := range m.Components.UserConfig {
		if !entry.Required || entry.Default != "" {
			continue
		}
		if v[entry.Key] == "" {
			missing = append(missing, entry.Key)
		}
	}
	return missing
}

// PluginSkillRoot is one scan root contributed by a plugin. Normal roots
// contain skill subdirectories; Single is the special root-SKILL.md package
// whose root itself is the one skill directory.
type PluginSkillRoot struct {
	Dir    string `json:"dir"`
	Single bool   `json:"single,omitempty"`
}

// PluginComponents is the normalized component inventory. Paths are relative
// to the plugin root; skill entries are directories, command/agent/hook
// entries are files.
type PluginComponents struct {
	Skills      []string                   `json:"skills"`
	SkillRoots  []PluginSkillRoot          `json:"skillRoots,omitempty"`
	Commands    []string                   `json:"commands"`
	Agents      []string                   `json:"agents"`
	Hooks       []string                   `json:"hooks"`
	HooksInline []json.RawMessage          `json:"hooksInline,omitempty"`
	MCPServers  map[string]PluginMCPServer `json:"mcpServers"`
	UserConfig  []PluginUserConfig         `json:"userConfig,omitempty"`
	Unsupported []string                   `json:"unsupported,omitempty"`
	Missing     []string                   `json:"missing,omitempty"`
}

// PluginManifest is shared package metadata plus the normalized inventory.
type PluginManifest struct {
	Name        string            `json:"name"`
	Version     string            `json:"version,omitempty"`
	Description string            `json:"description,omitempty"`
	Author      string            `json:"author,omitempty"`
	Homepage    string            `json:"homepage,omitempty"`
	Repository  string            `json:"repository,omitempty"`
	License     string            `json:"license,omitempty"`
	Keywords    []string          `json:"keywords,omitempty"`
	Format      enum.PluginFormat `json:"format"`
	Components  PluginComponents  `json:"components"`
}

func (m PluginManifest) Validate() error {
	if !pluginIDPart.MatchString(m.Name) {
		return fmt.Errorf("plugin manifest name %q is not kebab/lowercase plugin-name shape", m.Name)
	}
	if _, ok := enum.ParsePluginFormat(m.Format.String()); !ok {
		return errors.New("plugin manifest format is unknown")
	}
	return nil
}
