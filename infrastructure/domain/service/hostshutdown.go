package service

import (
	"context"
	"time"
)

// ShutdownEnding is what the host's own records say ended the boot a
// previous run lived through.
type ShutdownEnding string

const (
	// ShutdownUnknown means the records hold no usable evidence either way.
	ShutdownUnknown ShutdownEnding = "unknown"
	// ShutdownPlanned means the host logged a shutdown it initiated — a
	// user, a process, or the OS itself (an update, a planned restart).
	ShutdownPlanned ShutdownEnding = "planned"
	// ShutdownUnexpected means the host logged a crash or a power loss
	// ending that boot.
	ShutdownUnexpected ShutdownEnding = "unexpected"
)

// HostShutdownLog reads how the host's previous shutdown ended, from the
// records the operating system keeps: the Windows Event Log, the systemd
// journal, and their kin.
type HostShutdownLog interface {
	// Name is the log, for the owner: "Windows Event Log", ...
	Name() string
	// Ending reports how the boot that covered (since, until] ended. since
	// is the previous boot's start; until bounds the read, normally now. An
	// error means the records could not be read at all — callers keep their
	// unsafe default.
	Ending(ctx context.Context, since, until time.Time) (ShutdownEnding, error)
}
