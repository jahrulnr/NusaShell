package enum

// PluginFormat is the package manifest convention a plugin was written for.
type PluginFormat string

const (
	PluginFormatClaude       PluginFormat = "claude"
	PluginFormatCodex        PluginFormat = "codex"
	PluginFormatCursor       PluginFormat = "cursor"
	PluginFormatAgentPlugins PluginFormat = "agent-plugins"
	PluginFormatBare         PluginFormat = "bare"
)

func (f PluginFormat) String() string { return string(f) }

func ParsePluginFormat(v string) (PluginFormat, bool) {
	switch f := PluginFormat(v); f {
	case PluginFormatClaude, PluginFormatCodex, PluginFormatCursor, PluginFormatAgentPlugins, PluginFormatBare:
		return f, true
	}
	return "", false
}

// PluginSourceKind is where an installed plugin came from.
type PluginSourceKind string

const (
	PluginSourcePath    PluginSourceKind = "path"
	PluginSourceGit     PluginSourceKind = "git"
	PluginSourceNPM     PluginSourceKind = "npm"
	PluginSourceBuiltin PluginSourceKind = "builtin"
	PluginSourceClawHub PluginSourceKind = "clawhub"
)

func (k PluginSourceKind) String() string { return string(k) }

// Registry reports a source that is a service asked over HTTP: it lists and
// searches its packages itself, so NusaShell stores no copy of the list.
func (k PluginSourceKind) Registry() bool { return k == PluginSourceClawHub }
