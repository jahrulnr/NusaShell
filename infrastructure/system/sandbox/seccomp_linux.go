//go:build linux

package sandbox

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The seccomp filter of ADR-0019 §2 closes the gap Landlock cannot see:
// connect(2) on a Unix socket file is not a filesystem access, so a
// confined command could otherwise reach /var/run/docker.sock — root for
// a docker-group user — or the user's systemd. After Landlock and before
// execve the child installs this filter on every thread (TSYNC): an
// AF_UNIX socket(2) fails EACCES, io_uring_setup fails ENOSYS because a
// ring opens sockets without socket(2), a call through another
// architecture's table fails EPERM, and everything else passes. It is
// not a second sandbox; it covers exactly this one gap.
//
// amd64 and arm64 only — Probe reports the sandbox unavailable on any
// other architecture.

// seccompArch carries the audit arch and the syscall numbers the filter
// checks on one native architecture.
type seccompArch struct {
	auditArch uint32
	socket    uintptr
	iouring   uintptr
}

// nativeSeccompArch answers the numbers for this build's architecture.
func nativeSeccompArch() (seccompArch, bool) {
	switch runtime.GOARCH {
	case "amd64":
		return seccompArch{
			auditArch: unix.AUDIT_ARCH_X86_64,
			socket:    unix.SYS_SOCKET,
			iouring:   unix.SYS_IO_URING_SETUP,
		}, true
	case "arm64":
		return seccompArch{
			auditArch: unix.AUDIT_ARCH_AARCH64,
			socket:    unix.SYS_SOCKET,
			iouring:   unix.SYS_IO_URING_SETUP,
		}, true
	}
	return seccompArch{}, false
}

// seccompSupported reports whether this architecture has a filter.
func seccompSupported() bool {
	_, ok := nativeSeccompArch()
	return ok
}

// socketFilter is the classic-BPF program. seccomp_data lays out as
// nr (0), arch (4), instruction_pointer (8), args[0] (16) on the little-
// endian architectures this covers, so a 32-bit word load at each offset
// reads the field wanted.
func socketFilter(a seccompArch) []unix.SockFilter {
	const (
		offNR    = 0  // seccomp_data.nr
		offArch  = 4  // seccomp_data.arch
		offArgs0 = 16 // seccomp_data.args[0], low word = domain
		x32Bit   = 0x40000000
		afUnix   = 1 // AF_UNIX
	)
	ld := func(off uint32) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: off}
	}
	jeq := func(k uint32, jt, jf uint8) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: jt, Jf: jf, K: k}
	}
	jset := func(k uint32, jt, jf uint8) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K, Jt: jt, Jf: jf, K: k}
	}
	ret := func(k uint32) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: k}
	}
	errno := func(e syscall.Errno) uint32 { return unix.SECCOMP_RET_ERRNO | uint32(e) }

	return []unix.SockFilter{
		ld(offArch),                  // 0: A = arch
		jeq(a.auditArch, 0, 8),       // 1: native? else EPERM (10)
		ld(offNR),                    // 2: A = nr
		jset(x32Bit, 6, 0),           // 3: x32 table? else EPERM
		jeq(uint32(a.socket), 1, 0),  // 4: socket()? → domain check (6)
		jeq(uint32(a.iouring), 2, 5), // 5: io_uring_setup? → ENOSYS (8), else ALLOW (11)
		ld(offArgs0),                 // 6: A = socket domain
		jeq(afUnix, 1, 3),            // 7: AF_UNIX? → EACCES (9), else ALLOW
		ret(errno(unix.ENOSYS)),      // 8
		ret(errno(unix.EACCES)),      // 9
		ret(errno(unix.EPERM)),       // 10
		ret(unix.SECCOMP_RET_ALLOW),  // 11
	}
}

// installSocketFilter applies the filter to this process and every thread
// it already has; threads spawned later inherit it. It runs after
// Landlock and before execve — a failure to install is a failure to run.
func installSocketFilter() error {
	a, ok := nativeSeccompArch()
	if !ok {
		return fmt.Errorf("sandbox: no socket filter for %s", runtime.GOARCH)
	}
	prog := socketFilter(a)
	fprog := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("sandbox: cannot set no_new_privs: %w", err)
	}
	_, _, errno := unix.Syscall(unix.SYS_SECCOMP,
		unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC,
		uintptr(unsafe.Pointer(&fprog)))
	if errno != 0 {
		return fmt.Errorf("sandbox: cannot install the socket filter: %w", errno)
	}
	return nil
}
