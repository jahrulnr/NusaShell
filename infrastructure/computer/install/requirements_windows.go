//go:build windows

package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
)

// Probe seams so tests can point the check at a scratch directory.
var (
	systemDirectory = windows.GetSystemDirectory
	statFile        = os.Stat
)

// hostRequirements checks the x64 Visual C++ runtime the pinned build
// links against: VCRUNTIME140.dll in the real System32 — never PATH,
// never an installer. A stat failure other than missing is an internal
// check failure, not a manual step.
func hostRequirements(_ context.Context) error {
	dir, err := systemDirectory()
	if err != nil {
		return fmt.Errorf("computer requirements: system directory: %w", err)
	}
	st, err := statFile(filepath.Join(dir, "VCRUNTIME140.dll"))
	switch {
	case err == nil && !st.IsDir():
		return nil
	case err == nil || errors.Is(err, os.ErrNotExist):
		return &dservice.ComputerInstallRequirement{
			Name:     "Microsoft Visual C++ Redistributable (x64)",
			Guidance: "On the Windows computer running NusaShell, run Microsoft's x64 installer and approve the administrator prompt. On a managed computer, ask your IT administrator to install it.",
			URL:      "https://aka.ms/vc14/vc_redist.x64.exe",
		}
	default:
		return fmt.Errorf("computer requirements: %w", err)
	}
}
