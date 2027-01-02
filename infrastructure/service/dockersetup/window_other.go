//go:build !windows

package dockersetup

import "os/exec"

func quiet(*exec.Cmd) {}
