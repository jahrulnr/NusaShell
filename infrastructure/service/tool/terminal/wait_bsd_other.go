//go:build netbsd || openbsd

package toolexec

// probeExit reports whether pid is an unreaped zombie. Neither target
// offers a portable probe: kern.proc.pid does not resolve there (see
// x/sys/unix's own syscall_bsd_test.go) and x/sys exposes no
// SysctlKinfoProc outside darwin. NOTE_EXIT attach semantics are
// unverified on these systems, so a leader that exits inside the
// launch-to-registration gap can still be missed — a residual the
// killed-flag poll bounds for signal paths only. The terminal package
// does not compile on these targets today (infrastructure/system's
// disk_unix.go), which keeps this path unreachable.
func probeExit(_ int) exitProbe { return probeRunning }
