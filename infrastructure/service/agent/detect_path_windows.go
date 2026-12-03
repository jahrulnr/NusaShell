//go:build windows

package agent

import (
	"os"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// detectLookup searches the user's current login PATH rather than only
// the service process's start-time snapshot. Task Scheduler cannot receive
// a replacement environment for a running service, so this is the one place
// detection can agree with a terminal opened after an agent's installer has
// updated the user registry.
func detectLookup() func(string) (string, error) {
	path := system.LoginPath()
	pathExt := os.Getenv("PATHEXT")
	return func(file string) (string, error) {
		return system.WindowsLookPathIn(file, path, pathExt)
	}
}
