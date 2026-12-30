//go:build linux

package toolexec

import "golang.org/x/sys/unix"

// waitExit blocks until pid exits without reaping it: WNOWAIT leaves the
// zombie waitable, so the pid — and the process-group id the gate's
// signals target — stays allocated until cmd.Wait runs. waitid reports
// every exit, so no observation can be missed; it reports whether the
// exit was observed, and on error the caller must not signal the group,
// because the leader may still be running.
func waitExit(_ *procGate, pid int) bool {
	var si unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &si, unix.WEXITED|unix.WNOWAIT, nil)
		if err == unix.EINTR {
			continue
		}
		return err == nil
	}
}
