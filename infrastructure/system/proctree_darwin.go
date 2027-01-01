//go:build darwin

package system

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// darwinSZOMB is extern_proc.p_stat's zombie value (bsd/sys/proc.h).
const darwinSZOMB = 5

// sameBoot: a macOS start is wall-clock time, which no earlier boot repeats.
func sameBoot(string) bool { return true }

// processTable lists the running processes. The kernel's table names no
// session id, so sid stays 0.
func processTable() ([]proc, error) {
	rows, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	table := make([]proc, 0, len(rows))
	for _, r := range rows {
		if r.Proc.P_stat == darwinSZOMB {
			continue
		}
		table = append(table, proc{
			pid: int(r.Proc.P_pid), ppid: int(r.Eproc.Ppid), pgid: int(r.Eproc.Pgid),
			start: fmt.Sprintf("%d.%06d", r.Proc.P_starttime.Sec, r.Proc.P_starttime.Usec),
		})
	}
	return table, nil
}

// processHasEnv: macOS shows another process's environment only through a
// private layout, so a member without its leader is not claimed.
func processHasEnv(int, string) bool { return false }
