//go:build !windows

package docker

import "os/exec"

func quiet(*exec.Cmd) {}
