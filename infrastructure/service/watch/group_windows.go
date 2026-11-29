//go:build windows

package watch

import "os/exec"

// group leaves the default: the context kills the shell itself.
func group(*exec.Cmd) {}
