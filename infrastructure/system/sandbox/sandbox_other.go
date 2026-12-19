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
