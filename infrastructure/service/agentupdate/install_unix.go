//go:build !windows

package agentupdate

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// install finds npm in <prefix>/bin or on the login PATH and runs the
// install there, with PATH overlaid to the same combined value so npm's
// own subprocesses resolve the same tools.
func (n *NPM) install(ctx context.Context, prefix, packageName, version string) error {
	binDir := filepath.Join(prefix, "bin")
	pathValue := binDir
	if n.login != nil {
		if login := n.login(); login != "" {
			pathValue += string(os.PathListSeparator) + login
		}
	}
	npm, err := system.UnixLookPathIn("npm", pathValue)
	if err != nil {
		return errors.New("npm was not found next to this installation or on PATH")
	}
	return n.runNPM(ctx, []string{"PATH=" + pathValue}, prefix, npm,
		"install", "-g", "--prefix", prefix, "--no-audit", "--no-fund", "--loglevel=error",
		packageName+"@"+version)
}
