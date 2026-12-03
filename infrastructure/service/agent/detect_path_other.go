//go:build !windows

package agent

import "github.com/jahrulnr/nusashell/infrastructure/system"

// detectLookup searches the user's reconstructed login PATH rather than only
// the service process's start-time snapshot. A long-running service can then
// see an nvm version or environment.d entry added after it started.
func detectLookup() func(string) (string, error) {
	path := system.LoginPath()
	return func(file string) (string, error) {
		return system.UnixLookPathIn(file, path)
	}
}
