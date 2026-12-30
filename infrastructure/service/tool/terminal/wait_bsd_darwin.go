//go:build darwin

package toolexec

import "golang.org/x/sys/unix"

// darwinSZOMB is extern_proc.p_stat's zombie value — SZOMB in xnu's
// bsd/sys/proc.h ("Awaiting collection by parent"), stable since 4.4BSD.
// x/sys/unix carries no name for it.
const darwinSZOMB = 5

// probeExit reports whether pid is an unreaped zombie, read straight
// from the kernel's process table. Darwin needs it: xnu's
// filt_procattach is edge-triggered — its own comment says the knote
// "only captures edge-triggered events after this point so it can't
// already be fired" — so EVFILT_PROC/NOTE_EXIT registered after the
// leader became a zombie never arrives, and the poll loop would wait
// forever on a natural exit. kern.proc.pid answers the live p_stat;
// SZOMB means exited and still unreaped — exactly the window where the
// pid still pins the process-group id the gate's signals target.
//
// A probe failure answers probeUnknown: an exit that cannot be
// observed skips the group kill rather than hang wait() or signal a
// group whose leader may still run — the same posture a registration
// error takes. ESRCH cannot occur for our own unreaped child.
func probeExit(pid int) exitProbe {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return probeUnknown
	}
	if kp.Proc.P_stat == darwinSZOMB {
		return probeExited
	}
	return probeRunning
}
