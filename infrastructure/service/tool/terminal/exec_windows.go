package toolexec

import (
	"context"
	"os/exec"
	"syscall"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// cmdLine is the raw command line that runs command through cmd.exe
// (ADR-0019 §3): cmd does not parse by the C runtime rules os/exec escapes
// for, so the line is passed verbatim and /S strips only the outer quotes.
func cmdLine(command string) string {
	return "cmd " + system.CmdArgs(command)
}

// cmdProgram resolves cmd.exe on the login PATH before exec.Command sees it;
// exec.Command would otherwise use the service's frozen process PATH.
func cmdProgram() string {
	if path, err := system.LookPath("cmd.exe"); err == nil {
		return path
	}
	return "cmd.exe"
}

// ShellCommand runs command via cmd /S /C. CommandContext's default Cancel
// kills only the immediate process — Windows has no portable
// process-group kill — but a supervised workload's Job Object reaps the
// descendants after the leader exits.
func ShellCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, cmdProgram())
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: cmdLine(command)}
	return cmd
}

// ownProcessGroup is a no-op on Windows: there is no portable process-group
// kill, so the sandboxed path gets the same (default) cancellation the
// unconfined one does, and the workload Job Object reaps descendants.
func ownProcessGroup(*exec.Cmd) {}

// sandboxShell is the shell a sandboxed exec runs under (ADR-0019 §3), the
// same one the unconfined path uses.
func sandboxShell(command string) (string, []string) {
	return "cmd", []string{"/S", "/C", `"` + command + `"`}
}
