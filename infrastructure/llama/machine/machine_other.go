//go:build !linux && !darwin && !windows

package machine

import (
	"context"
	"os/exec"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

func hideWindow(*exec.Cmd) {}

func nvidiaSMI() string { return "" }

func readHost(context.Context, *dservice.LlamaMachine) {}
