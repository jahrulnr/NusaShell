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
	PluginSourcePath PluginSourceKind = "path"
	PluginSourceGit  PluginSourceKind = "git"
)

func (k PluginSourceKind) String() string { return string(k) }

func ParsePluginSourceKind(v string) (PluginSourceKind, bool) {
	switch k := PluginSourceKind(v); k {
	case PluginSourcePath, PluginSourceGit:
		return k, true
	}
	return "", false
}
