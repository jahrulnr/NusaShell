//go:build !windows

package planusage

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/system"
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
	return system.UnixLookPathIn(cmd, path)
}
