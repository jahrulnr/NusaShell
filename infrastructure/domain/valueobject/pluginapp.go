package valueobject

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// PluginApp is the `nusashell` block of a plugin manifest: one pinned
// program the plugin needs, files rendered from its settings, arguments
// that follow a switch, a settings check, and provider presets. It is
// honoured only for builtin sources — see aggregate.Plugin.App.
type PluginApp struct {
	Program      *PluginProgram       `json:"program,omitempty"`
	Files        map[string]string    `json:"files,omitempty"`
	ArgsWhen     []PluginArgsWhen     `json:"argsWhen,omitempty"`
	RequiredWhen []PluginRequiredWhen `json:"requiredWhen,omitempty"`
	Check        *PluginCheck         `json:"check,omitempty"`
	Presets      *PluginPresets       `json:"presets,omitempty"`
	// AccountScoped marks a plugin that holds many named accounts instead
	// of one settings set. Each account gets its own runtime server, data
	// directory, and vault password.
	AccountScoped bool `json:"accountScoped,omitempty"`
	// Review is one sentence the page shows about what enabling costs —
	// at most 200 characters.
	Review string `json:"review,omitempty"`
}

// PluginProgram names one pinned release: where it downloads from and what
// each supported system ships.
type PluginProgram struct {
	Name     string                        `json:"name"`
	Title    string                        `json:"title,omitempty"`
	Version  string                        `json:"version,omitempty"`
	License  string                        `json:"license,omitempty"`
	Homepage string                        `json:"homepage,omitempty"`
	Base     string                        `json:"base"`
	Builds   map[string]PluginProgramBuild `json:"builds"`
}

// PluginProgramBuild is one platform's archive inside the release.
type PluginProgramBuild struct {
	File    string `json:"file"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Command string `json:"command"`
}

// PluginArgsWhen appends arguments to one MCP server while a boolean
// setting is on.
type PluginArgsWhen struct {
	Server  string   `json:"server"`
	Setting string   `json:"setting"`
	Args    []string `json:"args"`
}

// PluginRequiredWhen makes one setting required while a boolean setting
// is on.
type PluginRequiredWhen struct {
	Setting  string `json:"setting"`
	Requires string `json:"requires"`
}

// PluginCheck is the command that proves the settings before they are
// stored, with the plain texts its output is matched against.
type PluginCheck struct {
	Server   string            `json:"server"`
	Settings []string          `json:"settings"`
	Args     []string          `json:"args"`
	Failures []PluginCheckFail `json:"failures"`
}

// PluginCheckFail maps one output fragment to the words the owner reads.
type PluginCheckFail struct {
	Match string `json:"match"`
	Text  string `json:"text"`
}

// PluginPresets maps the domain of one setting to provider values, a help
// link, or the reason a provider cannot be used.
type PluginPresets struct {
	Setting string               `json:"setting"`
	Options []PluginPresetOption `json:"options"`
}

// PluginPresetOption is one provider the page can offer for the setting's
// domain.
type PluginPresetOption struct {
	Title   string            `json:"title"`
	Domains []string          `json:"domains"`
	Values  map[string]string `json:"values,omitempty"`
	Help    string            `json:"help,omitempty"`
	Blocked string            `json:"blocked,omitempty"`
}

var pluginSHA256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Validate checks the block against the manifest's declared settings and
// MCP servers. A bad block is reported, never fatal to the package.
func (a *PluginApp) Validate(userConfig []PluginUserConfig, mcpServers map[string]PluginMCPServer) error {
	if a == nil {
		return nil
	}
	declared := map[string]PluginUserConfig{}
	for _, entry := range userConfig {
		declared[entry.Key] = entry
	}
	boolean := func(key string) bool {
		entry, ok := declared[key]
		return ok && entry.NormalizedType() == "boolean"
	}
	setting := func(key, where string) error {
		if _, ok := declared[key]; !ok {
			return fmt.Errorf("%s names undeclared setting %q", where, key)
		}
		return nil
	}
	if a.Program != nil {
		p := a.Program
		if p.Version == "" {
			return errors.New("program version is required")
		}
		if strings.ContainsAny(p.Version, "/\\") || p.Version == "." || p.Version == ".." || strings.Contains(p.Version, "..") {
			return fmt.Errorf("program version %q is not a plain name", p.Version)
		}
		if !strings.HasPrefix(p.Base, "https://") {
			return errors.New("program base must be an https URL")
		}
		if p.Homepage != "" && !strings.HasPrefix(p.Homepage, "https://") {
			return errors.New("program homepage must be an https URL")
		}
		if len(p.Builds) == 0 {
			return errors.New("program declares no builds")
		}
		for platform, b := range p.Builds {
			if _, _, ok := strings.Cut(platform, "/"); !ok || platform == "/" || strings.HasPrefix(platform, "/") || strings.HasSuffix(platform, "/") {
				return fmt.Errorf("program build platform %q is not goos/goarch", platform)
			}
			if b.File == "" || strings.ContainsAny(b.File, "/\\") || b.File == "." || b.File == ".." || strings.Contains(b.File, "..") {
				return fmt.Errorf("program build %s file %q is not a plain name", platform, b.File)
			}
			if !pluginSHA256Hex.MatchString(b.SHA256) {
				return fmt.Errorf("program build %s sha256 is not 64 hex characters", platform)
			}
			if b.Size <= 0 {
				return fmt.Errorf("program build %s size must be positive", platform)
			}
			if b.Command == "" || path.IsAbs(b.Command) || b.Command == ".." || strings.HasPrefix(b.Command, "../") || strings.Contains(b.Command, "/../") {
				return fmt.Errorf("program build %s command %q is not a relative path inside the archive", platform, b.Command)
			}
		}
	}
	for name, tmpl := range a.Files {
		if name == "" || strings.ContainsAny(name, "/\\") || name == "." || name == ".." || strings.Contains(name, "..") {
			return fmt.Errorf("files name %q is not a plain name", name)
		}
		if tmpl == "" || strings.HasPrefix(tmpl, "/") || strings.Contains(tmpl, "..") {
			return fmt.Errorf("files %q template %q escapes the package", name, tmpl)
		}
	}
	for i, rule := range a.ArgsWhen {
		if _, ok := mcpServers[rule.Server]; !ok {
			return fmt.Errorf("argsWhen[%d] names unknown server %q", i, rule.Server)
		}
		if !boolean(rule.Setting) {
			return fmt.Errorf("argsWhen[%d] setting %q is not a declared boolean", i, rule.Setting)
		}
		if len(rule.Args) == 0 {
			return fmt.Errorf("argsWhen[%d] adds no arguments", i)
		}
	}
	for i, rule := range a.RequiredWhen {
		if !boolean(rule.Setting) {
			return fmt.Errorf("requiredWhen[%d] setting %q is not a declared boolean", i, rule.Setting)
		}
		if err := setting(rule.Requires, fmt.Sprintf("requiredWhen[%d]", i)); err != nil {
			return err
		}
	}
	if a.Check != nil {
		if _, ok := mcpServers[a.Check.Server]; !ok {
			return fmt.Errorf("check names unknown server %q", a.Check.Server)
		}
		if len(a.Check.Settings) == 0 {
			return errors.New("check names no settings")
		}
		for _, key := range a.Check.Settings {
			if err := setting(key, "check"); err != nil {
				return err
			}
		}
	}
	if a.Presets != nil {
		entry, ok := declared[a.Presets.Setting]
		if !ok {
			return fmt.Errorf("presets names undeclared setting %q", a.Presets.Setting)
		}
		if entry.NormalizedType() != "string" {
			return fmt.Errorf("presets setting %q is not a string", a.Presets.Setting)
		}
		for i, option := range a.Presets.Options {
			for key := range option.Values {
				if _, ok := declared[key]; !ok {
					return fmt.Errorf("presets option %d values name undeclared setting %q", i, key)
				}
			}
			if option.Help != "" && !strings.HasPrefix(option.Help, "https://") {
				return fmt.Errorf("presets option %d help is not an https URL", i)
			}
		}
	}
	if len(a.Review) > 200 {
		return errors.New("review is at most 200 characters")
	}
	if a.AccountScoped {
		if a.Program == nil {
			return errors.New("accountScoped needs a pinned program")
		}
		password, ok := declared["password"]
		if !ok || !password.Sensitive {
			return errors.New("accountScoped needs a declared sensitive password setting")
		}
		if a.Check == nil {
			return errors.New("accountScoped needs a settings check")
		}
		stdio := 0
		for _, server := range mcpServers {
			if server.NormalizedType() == "stdio" {
				stdio++
			}
		}
		if stdio != 1 {
			return fmt.Errorf("accountScoped needs exactly one stdio server, found %d", stdio)
		}
	}
	return nil
}

// Build resolves the pinned archive for this platform.
func (a *PluginApp) Build(goos, goarch string) (PluginProgramBuild, bool) {
	if a == nil || a.Program == nil {
		return PluginProgramBuild{}, false
	}
	b, ok := a.Program.Builds[goos+"/"+goarch]
	return b, ok
}

// ProgramURL is the download URL of the platform's archive.
func (a *PluginApp) ProgramURL(build PluginProgramBuild) string {
	return strings.TrimRight(a.Program.Base, "/") + "/" + build.File
}

// Args appends the arguments every enabled rule for server adds.
func (a *PluginApp) Args(server string, values PluginConfigValues) []string {
	if a == nil {
		return nil
	}
	var out []string
	for _, rule := range a.ArgsWhen {
		if rule.Server == server && values[rule.Setting] == "true" {
			out = append(out, rule.Args...)
		}
	}
	return out
}

// Missing names the settings a switched-on rule still needs.
func (a *PluginApp) Missing(values PluginConfigValues) []string {
	if a == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, rule := range a.RequiredWhen {
		if values[rule.Setting] == "true" && values[rule.Requires] == "" && !seen[rule.Requires] {
			seen[rule.Requires] = true
			out = append(out, rule.Requires)
		}
	}
	return out
}

// CheckFailure returns the plain text of the first failure fragment the
// output contains, or "" when nothing matches.
func (a *PluginApp) CheckFailure(output string) string {
	if a == nil || a.Check == nil {
		return ""
	}
	for _, failure := range a.Check.Failures {
		if failure.Match != "" && strings.Contains(output, failure.Match) {
			return failure.Text
		}
	}
	return ""
}

// ProgramState is the lifecycle the plugin view reports for the pinned
// program: absent, downloading, usable, or impossible on this machine.
const (
	ProgramMissing     = "missing"
	ProgramInstalling  = "installing"
	ProgramReady       = "ready"
	ProgramUnsupported = "unsupported"
)
