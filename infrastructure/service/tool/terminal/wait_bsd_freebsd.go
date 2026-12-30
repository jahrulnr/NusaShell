//go:build freebsd

package toolexec

// probeExit reports whether pid is an unreaped zombie. It is never
// needed on FreeBSD: kern_event.c's filt_procattach finds the proc with
// pfind_any for NOTE_EXIT registrations and immediately activates the
// knote when p_flag carries P_WEXIT — the kernel's own comment names
// this case: "the target process, e.g. a child, dies before the kevent
// is registered." A leader that exits inside the launch-to-registration
// gap therefore still reports NOTE_EXIT, verified against FreeBSD
// sys/kern/kern_event.c (main). probeRunning is the honest answer: a
// missed NOTE_EXIT cannot occur here, so the probe has nothing to add.
func probeExit(_ int) exitProbe { return probeRunning }
