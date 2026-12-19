//go:build !linux

package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
)

// Probe reports what this host can enforce.
func Probe() Capabilities {
	return Capabilities{Reason: fmt.Sprintf("sandboxed exec is not implemented on %s yet", runtime.GOOS)}
}

// Command returns a command that runs name with args under policy.
func Command(ctx context.Context, self string, policy Policy, name string, args ...string) (*exec.Cmd, error) {
	return nil, ErrUnavailable
}

// Main is the `nusashell sandbox-exec` entry point.
func Main(args []string) error {
	return ErrUnavailable
}
