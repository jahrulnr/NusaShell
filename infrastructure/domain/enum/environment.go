package enum

// Environment identifies where a conversation's workspace and commands run.
// It is separate from the provider's API style and application-data storage.
type Environment string

const (
	EnvironmentLocal  Environment = "local"
	EnvironmentSSH    Environment = "ssh"
	EnvironmentDocker Environment = "docker"
)

func (e Environment) String() string { return string(e) }

// RunsAgents reports whether an external agent can work in the environment.
// An agent is a program on this computer with its own file and shell tools,
// so it cannot work on another machine. Every rule about agents and places
// asks this, never the environment's name.
func (e Environment) RunsAgents() bool { return e == "" || e == EnvironmentLocal }

// HasTarget reports whether a binding also names one machine: an SSH target
// or a container.
func (e Environment) HasTarget() bool { return e == EnvironmentSSH || e == EnvironmentDocker }

// InProject reports whether a thread there can belong to a project. One in a
// container shares the project's instructions and board, not its folders.
func (e Environment) InProject() bool { return e != EnvironmentSSH }

func ParseEnvironment(v string) (Environment, bool) {
	switch e := Environment(v); e {
	case EnvironmentLocal, EnvironmentSSH, EnvironmentDocker:
		return e, true
	}
	return "", false
}
