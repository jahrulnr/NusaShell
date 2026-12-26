//go:build windows

package planusage

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
)

func resolveAgentCommand(agent *aggregate.Agent) (string, error) {
	cmd := agent.Command()
	if cmd == "" {
		return "", errors.New("empty command")
	}
	if filepath.IsAbs(cmd) {
		return filepath.EvalSymlinks(cmd)
	}
	path := os.Getenv("PATH")
	if env := agent.Env(); env != nil {
		if p := env["PATH"]; p != "" {
			path = p
		}
	}
	if path != "" {
		if prev := os.Getenv("PATH"); prev != path {
			os.Setenv("PATH", path)
			defer os.Setenv("PATH", prev)
		}
	}
	return exec.LookPath(cmd)
}
