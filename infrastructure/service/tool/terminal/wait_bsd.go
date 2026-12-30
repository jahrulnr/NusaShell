//go:build darwin || freebsd || netbsd || openbsd

package toolexec

import (
	"time"

	"golang.org/x/sys/unix"
)

// bsdExitPoll bounds each kqueue wait. Between polls the gate's killed
// flag and the platform's zombie probe are checked, so a SIGKILL-path
// signal can end the observation even in the worst case where
// NOTE_EXIT never arrives — a kqueue that cannot report must not hold
// wait() forever.
const bsdExitPoll = 100 * time.Millisecond

// exitProbe is the platform zombie probe's verdict for the leader pid.
type exitProbe int

const (
	// probeRunning means no evidence of exit: keep waiting.
	probeRunning exitProbe = iota
	// probeExited means the leader is confirmed exited and still
	// unreaped — the same observation NOTE_EXIT reports.
	probeExited
	// probeUnknown means the probe could not answer; the caller treats
	// it like an observation failure and skips the group kill.
	probeUnknown
)

// waitExit blocks until pid exits without reaping it: EVFILT_PROC with
// NOTE_EXIT reports the exit while the zombie still pins the pid — and
// so the process-group id the gate's signals target — until cmd.Wait
// runs.
//
// NOTE_EXIT attach semantics differ per BSD and are handled per target
// in probeExit's files: FreeBSD activates exit notes for processes
// already exiting at registration (filt_procattach, source-verified),
// while xnu's edge-triggered knotes never re-fire — so Darwin polls
// kern.proc.pid for SZOMB each tick. NetBSD/OpenBSD have no portable
// zombie probe; the package does not compile there today, and a missed
// NOTE_EXIT there degrades like probeUnknown: the killed flag still
// bounds every signal path, and an unobservable natural exit would
// wait — reported, not hidden.
//
// It reports true only for a real NOTE_EXIT event or a confirmed
// zombie: when registration, delivery, or an EV_ERROR event leaves the
// exit unobserved, the platform's zombie probe gets the last word —
// a confirmed zombie still counts as observed, anything else reports
// false and the caller skips the group kill rather than signal a
// leader that may still be running.
func waitExit(g *procGate, pid int) bool {
	kq, err := unix.Kqueue()
	if err != nil {
		return false
	}
	defer unix.Close(kq)
	var change unix.Kevent_t
	unix.SetKevent(&change, pid, int(unix.EVFILT_PROC), unix.EV_ADD|unix.EV_ONESHOT)
	change.Fflags = unix.NOTE_EXIT
	// Registration is its own kevent call; per-event errors still come
	// back as EV_ERROR events on the polling loop below. A failure here
	// can mean the leader is already gone — ESRCH on Darwin — so the
	// zombie probe gets the last word: only a confirmed zombie counts
	// as an observed exit.
	for {
		_, err := unix.Kevent(kq, []unix.Kevent_t{change}, nil, nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return probeExit(pid) == probeExited
		}
		break
	}
	timeout := unix.NsecToTimespec(int64(bsdExitPoll))
	events := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(kq, nil, events, &timeout)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return probeExit(pid) == probeExited
		}
		if n == 0 {
			if g.observeKilled() {
				return false
			}
			switch probeExit(pid) {
			case probeExited:
				return true
			case probeUnknown:
				return false
			}
			continue
		}
		ev := events[0]
		if ev.Flags&unix.EV_ERROR != 0 {
			return probeExit(pid) == probeExited
		}
		return ev.Fflags&unix.NOTE_EXIT != 0
	}
}
