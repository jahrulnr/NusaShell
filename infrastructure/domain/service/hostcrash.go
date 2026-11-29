package service

import (
	"context"
	"time"
)

// HostCrashKind is what the host's crash record says happened.
type HostCrashKind string

const (
	// CrashOOM is a process the kernel or a memory-pressure daemon killed.
	CrashOOM HostCrashKind = "oom"
	// CrashApp is a process that crashed or stopped responding.
	CrashApp HostCrashKind = "app_crash"
	// CrashKernel is a kernel panic or bug check, read after the reboot.
	CrashKernel HostCrashKind = "kernel_panic"
	// CrashShutdown is a host that went down without shutting down.
	CrashShutdown HostCrashKind = "unexpected_shutdown"
)

// HostCrash is one crash record, as facts: what the host wrote, not what it
// means for the owner. Severity is decided by the use case that reads it.
type HostCrash struct {
	// ID is the record's identity in its log, so a reread does not repeat it.
	ID      string
	Kind    HostCrashKind
	Process string
	PID     int
	At      time.Time
	// Detail is one line from the record: the signal, the faulting module,
	// the reason the host gave.
	Detail string
}

// HostCrashLog reads the crash records the host operating system keeps:
// the systemd journal on Linux, DiagnosticReports on macOS, the Event Log on
// Windows.
type HostCrashLog interface {
	// Name is the log, for the owner: "systemd journal", ...
	Name() string
	// Since returns the records written after t, oldest first. A non-empty
	// limit says the reading is partial and why (for example, the system
	// part of the log is not readable by this user). An error says the log
	// cannot be read at all.
	Since(ctx context.Context, t time.Time) (crashes []HostCrash, limit string, err error)
}
