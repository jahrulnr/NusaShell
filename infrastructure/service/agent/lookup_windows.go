//go:build windows

package agent

import (
	"os"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// lookPathInLogin resolves a command against the PATH its process is launched
// with. This must happen in the parent: exec.Command resolves before the child
// environment is applied, so setting PATH on the child alone cannot make a
// newly installed runtime executable.
func lookPathInLogin(file, loginPath string) (string, error) {
	return system.WindowsLookPathIn(file, loginPath, os.Getenv("PATHEXT"))
}
