//go:build !windows

package shell

import (
	"os"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

func loginShell() string {
	if sh := os.Getenv("SHELL"); sh != "" {
		if _, err := system.LookPath(sh); err == nil {
			return sh
		}
	}
	for _, sh := range []string{"bash", "sh"} {
		if path, err := system.LookPath(sh); err == nil {
			return path
		}
	}
	return "/bin/sh"
}
