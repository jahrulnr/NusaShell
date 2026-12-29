//go:build linux || darwin || freebsd || netbsd || openbsd

package toolexec

import "github.com/jahrulnr/nusashell/infrastructure/system"

// shProgram resolves the shell on the login PATH before exec.Command sees
// it; exec.Command would otherwise use the server's frozen process PATH.
func shProgram() string {
	if path, err := system.LookPath("sh"); err == nil {
		return path
	}
	return "sh"
}
