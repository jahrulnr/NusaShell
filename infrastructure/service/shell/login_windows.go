//go:build windows

package shell

import (
	"os"
	"os/exec"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// loginShell picks the owner's shell on Windows: Git Bash when Git for
// Windows is installed, then pwsh and powershell, then %COMSPEC%, then
// cmd.exe. $SHELL is never read and "bash" is never looked up on PATH —
// System32\bash.exe is WSL.
func loginShell() string {
	if bash := system.GitBash(); bash != "" {
		return bash
	}
	for _, sh := range []string{"pwsh", "powershell"} {
		if path, err := exec.LookPath(sh); err == nil {
			return path
		}
	}
	if comspec := os.Getenv("COMSPEC"); comspec != "" {
		return comspec
	}
	return "cmd.exe"
}
