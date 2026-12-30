package toolexec

import (
	"os"
	"path/filepath"
	"strings"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// LocalEnvironment supplies the private Python launchers without mutating
// the daemon's process environment.
type LocalEnvironment struct {
	Storage string
}

func (e LocalEnvironment) Environ() []string {
	// Python launchers precede the login PATH so a missing or incomplete host
	// Python is resolved by the lazy bootstrap. The login PATH is rebuilt here
	// because a service keeps the PATH snapshot from its own start.
	var paths []string
	if e.Storage != "" {
		paths = append(paths, filepath.Join(e.Storage, "runtimes", "bin"))
	}
	var env []string
	for _, kv := range system.LoginEnviron(os.Environ()) {
		key, value, _ := strings.Cut(kv, "=")
		switch {
		case strings.EqualFold(key, "PATH"):
			paths = append(paths, value)
		case strings.EqualFold(key, "NUSASHELL_RUNTIME_DIR"):
			// Dropped; the storage-rooted value below replaces it.
		default:
			env = append(env, kv)
		}
	}
	env = append(env, "PATH="+strings.Join(paths, string(os.PathListSeparator)))
	if e.Storage != "" {
		env = append(env, "NUSASHELL_RUNTIME_DIR="+filepath.Join(e.Storage, "runtimes"))
	}
	return env
}

// agentPageMarkerEnv marks a local child's environment with the thread it
// works for — the same conv:<id> mark ACP terminals carry, so a server
// the command starts names its conversation to the page watcher. Any
// inherited NUSASHELL_WORK is stripped first: the marker is the runtime's
// own fact, never an inherited or caller-supplied claim on another
// thread's name.
func agentPageMarkerEnv(env []string, convID string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if key, _, _ := strings.Cut(kv, "="); !strings.EqualFold(key, dservice.AgentPageWorkEnv) {
			out = append(out, kv)
		}
	}
	if convID != "" {
		out = append(out, dservice.AgentPageWorkEnv+"="+dservice.AgentPageMarkerConv+convID)
	}
	return out
}

var _ dservice.CommandEnvironment = LocalEnvironment{}
