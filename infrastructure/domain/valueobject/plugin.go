package valueobject

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
)

var pluginIDPart = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var npmPackageName = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)
var registryVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,127}$`)
var npmExactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

// DirectMarketplace is the marketplace name direct folder and git installs
// use; RecommendedMarketplace is the catalog embedded in the binary. Neither
// can be added, refreshed, or removed as a stored marketplace.
const (
	DirectMarketplace      = "direct"
	RecommendedMarketplace = "nusashell-recommended"
)

// IsReservedMarketplaceName reports a marketplace name the application owns:
// "direct" for direct installs and the embedded recommended catalog.
func IsReservedMarketplaceName(name string) bool {
	return name == DirectMarketplace || name == RecommendedMarketplace
}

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

// PluginSource is the install origin retained for update. A registry's source
// with no Package is the registry itself; with one, Version is the release and
// SHA the sha256 over its file list (RegistryDigest). Format "bare" there is a
// single skill.
type PluginSource struct {
	Kind    enum.PluginSourceKind `json:"kind"`
	Path    string                `json:"path,omitempty"`
	URL     string                `json:"url,omitempty"`
	Ref     string                `json:"ref,omitempty"`
	SHA     string                `json:"sha,omitempty"`
	Subdir  string                `json:"subdir,omitempty"`
	Package string                `json:"package,omitempty"`
	Version string                `json:"version,omitempty"`
	// Format names which of a package's manifests the catalog reviewed, for a
	// repository that carries several; "" takes the first one found.
	Format enum.PluginFormat `json:"format,omitempty"`
}

func (s PluginSource) Validate() error {
	switch s.Kind {
	case enum.PluginSourcePath:
		slash := strings.ReplaceAll(s.Path, "\\", "/")
		if !path.IsAbs(slash) && !strings.HasPrefix(s.Path, "/") && !filepath.IsAbs(s.Path) {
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
	case enum.PluginSourceBuiltin:
		if s.Path == "" {
			return errors.New("a builtin plugin source needs its package folder")
		}
		slash := strings.ReplaceAll(s.Path, "\\", "/")
		clean := path.Clean(slash)
		if path.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || clean != slash {
			return errors.New("a builtin plugin source path is a clean relative path inside the embedded marketplace")
		}
		if s.URL != "" || s.Ref != "" || s.SHA != "" || s.Subdir != "" || s.Package != "" || s.Version != "" {
			return errors.New("a builtin plugin source carries only kind and path")
		}
	case enum.PluginSourceClawHub:
		u, err := url.Parse(s.URL)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && (u.Scheme != "http" || !loopbackHost(u.Hostname()))) {
			return errors.New("a clawhub plugin source needs the registry's https address")
		}
		if s.Path != "" || s.Ref != "" || s.Subdir != "" {
			return errors.New("a clawhub plugin source carries only url, package, version, sha, and format")
		}
		if s.Package == "" {
			if s.Version != "" || s.SHA != "" || s.Format != "" {
				return errors.New("a clawhub plugin source with a version needs its package")
			}
			return nil
		}
		if !npmPackageName.MatchString(s.Package) || strings.Contains(s.Package, "..") {
			return errors.New("a clawhub plugin source needs a package name")
		}
		if s.Version != "" && !registryVersion.MatchString(s.Version) {
			return errors.New("a clawhub plugin source needs an exact version")
		}
		if s.SHA != "" && (len(s.SHA) != 64 || !isHex(s.SHA)) {
			return errors.New("a clawhub plugin source sha is 64 hex characters")
		}
		if s.Format != "" && s.Format != enum.PluginFormatAgentPlugins && s.Format != enum.PluginFormatBare {
			return errors.New("a clawhub plugin source is a plugin, an agent-plugins package, or a bare skill")
		}
		return nil
	default:
		return errors.New("plugin source kind is path, git, npm, builtin, or clawhub")
	}
	if s.Format != "" && s.Format != enum.PluginFormatAgentPlugins {
		return errors.New("a plugin source names no format but agent-plugins")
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

// loopbackHost is this machine, the one place a registry may be reached without
// TLS: a registry under development.
func loopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// Pinned reports whether the source names one immutable package: builtin and
// npm-exact always do, git only at a full commit SHA, a registry release only
// with the digest of its files, and a path never does — its content can change
// under the same name.
func (s PluginSource) Pinned() bool {
	switch s.Kind {
	case enum.PluginSourceBuiltin, enum.PluginSourceNPM:
		return true
	case enum.PluginSourceGit:
		return len(s.SHA) == 40 && isHex(s.SHA)
	case enum.PluginSourceClawHub:
		return s.Package != "" && s.Version != "" && len(s.SHA) == 64 && isHex(s.SHA)
	default:
		return false
	}
}

func isHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return s != ""
}

// SameOrigin reports whether two sources name the same package origin: same
// kind and the same locator (URL+subdir, package, or path). Only the pin —
// ref, SHA, or version — may differ, which is what an update follows.
func (s PluginSource) SameOrigin(o PluginSource) bool {
	if s.Kind != o.Kind {
		return false
	}
	switch s.Kind {
	case enum.PluginSourceGit:
		return s.URL == o.URL && s.Subdir == o.Subdir
	case enum.PluginSourceNPM:
		return s.Package == o.Package
	case enum.PluginSourceClawHub:
		// A skill and a plugin of one publisher can share a name.
		return s.URL == o.URL && s.Package == o.Package && (s.Format == enum.PluginFormatBare) == (o.Format == enum.PluginFormatBare)
	case enum.PluginSourcePath, enum.PluginSourceBuiltin:
		return s.Path == o.Path
	default:
		return false
	}
}

// PluginNeedKind is what an entry needs before it can be used: an account or
// key with the publisher, an external program on PATH, or a running service.
type PluginNeedKind string

const (
	PluginNeedAccount PluginNeedKind = "account"
	PluginNeedKey     PluginNeedKind = "key"
	PluginNeedProgram PluginNeedKind = "program"
	PluginNeedService PluginNeedKind = "service"
)

// PluginNeed is one prerequisite a marketplace entry declares. Command is set
// for program needs only — it is the executable looked up on PATH.
type PluginNeed struct {
	Kind    PluginNeedKind `json:"kind"`
	Name    string         `json:"name"`
	Hint    string         `json:"hint,omitempty"`
	Command string         `json:"command,omitempty"`
}

// PluginMarketplaceEntry is one marketplace listing after source resolution.
// Installable false keeps the entry visible with the reason it cannot install.
// Unchecked marks an entry whose package format the catalog does not state and
// nobody could look up: its install looks before anything is stored. Limit says
// what of an installable entry will not work in NusaShell. Notes are
// the catalog's own warnings about the plugin, in its words, and Removed is the
// catalog's reason for taking a plugin out.
type PluginMarketplaceEntry struct {
	Name        string       `json:"name"`
	Title       string       `json:"title,omitempty"`
	Description string       `json:"description,omitempty"`
	Version     string       `json:"version,omitempty"`
	Category    string       `json:"category,omitempty"`
	Publisher   string       `json:"publisher,omitempty"`
	Homepage    string       `json:"homepage,omitempty"`
	Source      PluginSource `json:"source"`
	Needs       []PluginNeed `json:"needs,omitempty"`
	Systems     []string     `json:"systems,omitempty"`
	Installable bool         `json:"installable"`
	Reason      string       `json:"reason,omitempty"`
	Unchecked   bool         `json:"unchecked,omitempty"`
	Limit       string       `json:"limit,omitempty"`
	Tier        string       `json:"tier,omitempty"`
	Notes       []string     `json:"notes,omitempty"`
	Removed     string       `json:"removed,omitempty"`
	// Ref is how a registry names the package; its entries are asked for and
	// installed by it, because Name is only what NusaShell would call it here.
	Ref       string      `json:"ref,omitempty"`
	Downloads int64       `json:"downloads,omitempty"`
	Scan      *PluginScan `json:"scan,omitempty"`
	// Alert is what the registry says today against the version that is installed.
	Alert string `json:"alert,omitempty"`
}

// PluginScanVerdict is a registry's own answer about one release.
type PluginScanVerdict string

const (
	PluginScanClean     PluginScanVerdict = "clean"
	PluginScanReview    PluginScanVerdict = "review"
	PluginScanMalicious PluginScanVerdict = "malicious"
	// PluginScanNone is a release with no finished scan.
	PluginScanNone PluginScanVerdict = "none"
)

// PluginScan is the security check a registry ran on one release, in its words.
// Blocked is the registry's refusal to hand the release out.
type PluginScan struct {
	Verdict PluginScanVerdict `json:"verdict"`
	Summary string            `json:"summary,omitempty"`
	URL     string            `json:"url,omitempty"`
	Blocked bool              `json:"blocked,omitempty"`
}

// RegistryKind is what a registry page lists: whole plugins or single skills.
type RegistryKind string

const (
	RegistryPlugins RegistryKind = "plugin"
	RegistrySkills  RegistryKind = "skill"
)

// RegistryQuery is one page of a registry's list. All includes the plugins
// made for the registry's own agent, which NusaShell cannot run.
type RegistryQuery struct {
	Kind     RegistryKind
	Text     string
	Category string
	All      bool
	Limit    int
	Cursor   string
}

// RegistryCategory is one of the registry's own categories.
type RegistryCategory struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}

// RegistryPage is one page. Next asks for the page after it and is empty on the
// last one; Hidden counts the matches on this page left out because they cannot
// run here.
type RegistryPage struct {
	Entries    []PluginMarketplaceEntry
	Next       string
	Hidden     int
	Categories []RegistryCategory
}

// RegistryFile is one file of a release as the registry lists it.
type RegistryFile struct {
	Path   string
	SHA256 string
}

// RegistryDigest pins a release's content: a sha256 over every path and the
// sha256 of its bytes, in path order.
func RegistryDigest(files []RegistryFile) string {
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b RegistryFile) int { return strings.Compare(a.Path, b.Path) })
	sum := sha256.New()
	for _, file := range files {
		_, _ = fmt.Fprintf(sum, "%s\x00%s\n", file.Path, strings.ToLower(file.SHA256))
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// PluginCatalog is a marketplace in NusaShell's own form, which a catalog kept
// in another agent's format is turned into when it is fetched. Diagnostics name
// the files that could not be read.
type PluginCatalog struct {
	Name        string                   `json:"name"`
	Entries     []PluginMarketplaceEntry `json:"entries"`
	Diagnostics []string                 `json:"diagnostics,omitempty"`
}

// SuggestedMarketplace is a catalog the embedded marketplace recommends the
// owner add. It is a pointer, not an entry — adding it is a separate act.
type SuggestedMarketplace struct {
	Name        string  `json:"name"`
	Title       string  `json:"title,omitempty"`
	Description string  `json:"description,omitempty"`
	URL         string  `json:"url"`
	Subdir      string  `json:"subdir,omitempty"`
	Plugins     int     `json:"plugins,omitempty"`
	DownloadMB  float64 `json:"downloadMB,omitempty"`
	// Live marks a registry: adding it downloads nothing and needs no Git.
	Live bool `json:"live,omitempty"`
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
	// ThreadEnv names the environment variable a stdio server receives the
	// conversation id in, one process per room. It is a variable name, not
	// a template: carried verbatim, never expanded.
	ThreadEnv string `json:"threadEnv,omitempty"`
	// Cwd is the directory a stdio server starts in; "" is the server's own.
	Cwd string `json:"cwd,omitempty"`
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
	Root    string             `json:"root"`
	Data    string             `json:"data"`
	Config  PluginConfigValues `json:"config,omitempty"`
	Secret  map[string]bool    `json:"secret,omitempty"`
	Program string             `json:"program,omitempty"`
}

// Expand replaces the plugin variable spellings every harness uses. Unknown
// ${...} references stay as written for later expansion stages.
// ${NUSASHELL_PROGRAM} expands only when the pinned program path is set.
func (v PluginVars) Expand(s string) string {
	replacer := strings.NewReplacer(
		"${CLAUDE_PLUGIN_ROOT}", v.Root,
		"${PLUGIN_ROOT}", v.Root,
		"${CURSOR_PLUGIN_ROOT}", v.Root,
		"${CLAUDE_PLUGIN_DATA}", v.Data,
		"${PLUGIN_DATA}", v.Data,
	)
	s = replacer.Replace(s)
	if v.Program != "" {
		s = strings.ReplaceAll(s, "${NUSASHELL_PROGRAM}", v.Program)
	}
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
	if v.Program != "" {
		out["NUSASHELL_PROGRAM"] = v.Program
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
// configuration stage. A variable the plugin has a setting of the same name for
// takes the setting first. A command or directory written "./…" is the
// plugin's own file. Stdio servers receive the plugin variables in env, with the
// server's own entries winning.
func (s PluginMCPServer) Launch(v PluginVars, environ []string) PluginMCPServer {
	values := map[string]string{}
	for _, entry := range environ {
		if name, value, ok := strings.Cut(entry, "="); ok {
			values[name] = value
		}
	}
	expand := func(text string) string {
		// user_config values are held behind sentinels while the plugin and
		// host variable passes run, so a stored value that itself contains
		// ${...} — a password like a${HOME}b — is never re-expanded.
		var held []string
		masked := pluginUserConfigVar.ReplaceAllStringFunc(text, func(token string) string {
			parts := pluginUserConfigVar.FindStringSubmatch(token)
			if len(parts) != 2 {
				return token
			}
			held = append(held, v.Config[parts[1]])
			return "\x00userconfig" + strconv.Itoa(len(held)-1) + "\x00"
		})
		masked = v.Expand(masked)
		masked = launchEnvVar.ReplaceAllStringFunc(masked, func(token string) string {
			parts := launchEnvVar.FindStringSubmatch(token)
			if len(parts) != 3 {
				return token
			}
			if value := v.Config[parts[1]]; value != "" {
				held = append(held, value)
				return "\x00userconfig" + strconv.Itoa(len(held)-1) + "\x00"
			}
			if value, ok := values[parts[1]]; ok {
				return value
			}
			return parts[2]
		})
		for i, value := range held {
			masked = strings.ReplaceAll(masked, "\x00userconfig"+strconv.Itoa(i)+"\x00", value)
		}
		return masked
	}
	own := func(text string) string {
		if rel, ok := strings.CutPrefix(text, "./"); ok && v.Root != "" {
			return filepath.Join(v.Root, filepath.FromSlash(rel))
		}
		return text
	}
	out := PluginMCPServer{Type: s.Type, Command: own(expand(s.Command)), URL: expand(s.URL), ThreadEnv: s.ThreadEnv, Cwd: own(expand(s.Cwd))}
	out.Args = make([]string, len(s.Args))
	for i, arg := range s.Args {
		out.Args[i] = expand(arg)
	}
	out.Env = make(map[string]string, len(s.Env))
	for name, value := range s.Env {
		// An optional variable nobody set stays unset: handing it over empty
		// would override the server's own default.
		if value := expand(value); value != "" || launchEnvVar.FindString(s.Env[name]) != s.Env[name] || s.Env[name] == "" {
			out.Env[name] = value
		}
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

// EnvSettings are the values the server expects from the owner's environment,
// by name: each ${NAME} without a fallback in its env and headers, except the
// plugin's own variables and the ones a desktop session sets. A header cannot
// be sent without its value, so that one is required; a name that reads like a
// credential is sensitive.
func (s PluginMCPServer) EnvSettings() []PluginUserConfig {
	required := map[string]bool{}
	for i, values := range []map[string]string{s.Env, s.Headers} {
		for _, value := range values {
			for _, parts := range launchEnvVar.FindAllStringSubmatch(value, -1) {
				if name := parts[1]; !strings.Contains(parts[0], ":-") && envSettingName.MatchString(name) && !hostSessionEnv.MatchString(name) {
					required[name] = required[name] || i == 1
				}
			}
		}
	}
	out := make([]PluginUserConfig, 0, len(required))
	for _, name := range slices.Sorted(maps.Keys(required)) {
		out = append(out, PluginUserConfig{Key: name, Type: "string", Sensitive: credentialEnv.MatchString(name), Required: required[name]})
	}
	return out
}

var (
	envSettingName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	hostSessionEnv = regexp.MustCompile(`^((CLAUDE_|CURSOR_)?PLUGIN_(ROOT|DATA)|XDG_.*|DBUS_.*|HOME|PATH|USER|SHELL|LANG|TMPDIR|TEMP|TMP|DISPLAY|WAYLAND_DISPLAY|APPDATA|LOCALAPPDATA|USERPROFILE)$`)
	credentialEnv  = regexp.MustCompile(`(^|_)(KEY|TOKEN|SECRET|PASSWORD|PASS|PAT|CREDENTIALS?|AUTH)(_|$)`)
)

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
	// App is the parsed nusashell block; honoured only for builtin sources
	// (aggregate.Plugin.App). AppProblem reports a block that failed to parse
	// or validate — the package still installs, the plugin carries the problem.
	App        *PluginApp `json:"app,omitempty"`
	AppProblem string     `json:"appProblem,omitempty"`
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
