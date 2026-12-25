package repository

// AgentInstallation is a package manager's installation behind an agent
// command: which package and version it holds, the prefix it lives under, and
// the real file the command runs.
type AgentInstallation struct {
	Package    string
	Version    string
	Prefix     string
	Executable string
}

// AgentInstallations recognizes how an agent command was installed. Reading
// it runs nothing and changes nothing.
type AgentInstallations interface {
	// Inspect reports the installation behind an absolute command path. found
	// is false for a layout it does not recognize; err is only a filesystem
	// failure.
	Inspect(command string) (in AgentInstallation, found bool, err error)
}
