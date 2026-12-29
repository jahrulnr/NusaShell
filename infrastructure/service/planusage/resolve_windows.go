//go:build windows

package planusage

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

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
	path := system.LoginPath()
	if env := agent.Env(); env != nil {
		for _, key := range slices.Sorted(maps.Keys(env)) {
			if value := env[key]; strings.EqualFold(key, "PATH") && value != "" {
				path = value
			}
		}
	}
	return system.LookPathIn(cmd, path, os.Getenv("PATHEXT"))
}
