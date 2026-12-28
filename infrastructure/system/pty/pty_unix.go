//go:build !windows

// Package pty allocates pseudo-terminals for the processes NusaShell runs
// interactively: the model's TTY tool sessions and the owner's terminal.
package pty

import (
	"os"

	"github.com/creack/pty"
)

// Open allocates a pseudo-terminal pair: master stays with the parent for
// reads and writes, slave goes to the child. The pair starts at 80x24.
func Open() (master, slave *os.File, err error) {
	master, slave, err = pty.Open()
	if err != nil {
		return nil, nil, err
	}
	// Best effort: programs querying winsize get an answer instead of 0x0.
	_ = Resize(master, 80, 24)
	return master, slave, nil
}

// Resize sets the terminal's size; the kernel signals SIGWINCH.
func Resize(master *os.File, cols, rows int) error {
	return pty.Setsize(master, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
}
