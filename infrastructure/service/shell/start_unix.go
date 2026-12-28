//go:build !windows

package shell

import (
	"os"
	"os/exec"

	"github.com/jahrulnr/nusashell/infrastructure/service/workload"
	"github.com/jahrulnr/nusashell/infrastructure/system/pty"
)

// ptyConsole is the pty master as a console.
type ptyConsole struct{ f *os.File }

func (c ptyConsole) Read(p []byte) (int, error)  { return c.f.Read(p) }
func (c ptyConsole) Write(p []byte) (int, error) { return c.f.Write(p) }
func (c ptyConsole) Close() error                { return c.f.Close() }
func (c ptyConsole) Resize(cols, rows int) error { return pty.Resize(c.f, cols, rows) }

// start opens a pseudo-terminal, attaches the slave to cmd and launches it
// inside the lease's boundary.
func start(cmd *exec.Cmd, lease *workload.Lease, cols, rows int) (console, error) {
	master, slave, err := pty.Open()
	if err != nil {
		return nil, err
	}
	if cols > 0 && rows > 0 {
		_ = pty.Resize(master, cols, rows)
	}
	attach(cmd, slave)
	if err := lease.Start(cmd); err != nil {
		_ = master.Close()
		_ = slave.Close()
		return nil, err
	}
	// The child holds its own slave; the parent copy must close or master
	// reads never see the end.
	_ = slave.Close()
	return ptyConsole{master}, nil
}
