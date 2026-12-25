//go:build !linux && !windows

package sandbox

import (
	"fmt"
	"runtime"
)

// Probe reports what this host can enforce.
func Probe() Capabilities {
	return Capabilities{Reason: fmt.Sprintf("sandboxed exec is not implemented on %s yet", runtime.GOOS)}
}

// Main is the `nusashell sandbox-exec` entry point.
func Main(args []string) error {
	return ErrUnavailable
}

// CanRead reports whether a policy naming path in ReadOnly can be honored
// on this host (ADR-0019 §7).
func CanRead(string) bool { return false }
