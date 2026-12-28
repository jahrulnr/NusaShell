//go:build windows

package shell

import (
	"os/exec"

	"github.com/jahrulnr/nusashell/infrastructure/service/workload"
	"github.com/jahrulnr/nusashell/infrastructure/system/pty"
)

// start allocates a ConPTY at the requested size, then launches cmd on it
// inside the lease's boundary — the lease suspends the process, enrolls it
// in the workload job, and resumes it.
func start(cmd *exec.Cmd, lease *workload.Lease, cols, rows int) (console, error) {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	con, err := pty.NewConsole(cols, rows)
	if err != nil {
		return nil, err
	}
	if err := lease.StartWith(cmd, func() error { return con.Start(cmd) }); err != nil {
		_ = con.Close()
		return nil, err
	}
	return con, nil
}
