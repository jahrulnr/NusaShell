//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	appupdate "github.com/jahrulnr/nusashell/application/update"
)

// desktopInstall names the release file NusaShell Desktop updates from on
// this platform, where Core stages it beside binDir, and the step that puts
// it in place. asset is nil where no Desktop release builds.
func desktopInstall(binDir string) (asset func(version string) string, staged string, restarter appupdate.Restarter) {
	if runtime.GOARCH == "amd64" {
		asset = func(v string) string { return "NusaShell-Desktop-" + v + "-win-x64.exe" }
	}
	staged = filepath.Join(binDir, "nusashell-desktop-setup.exe")
	return asset, staged, desktopInstaller{path: staged}
}

// desktopInstaller runs the NSIS installer the Desktop update staged.
// --updated /S --force-run is the silent upgrade electron-updater uses: the
// installer closes a running Desktop, installs, and reopens it. Core keeps
// running.
type desktopInstaller struct{ path string }

func (d desktopInstaller) Mode() string { return "installer" }

func (d desktopInstaller) Restart(string) error {
	defer os.Remove(d.path)
	if _, err := exec.Command(d.path, "--updated", "/S", "--force-run").CombinedOutput(); err != nil {
		return fmt.Errorf("the NusaShell Desktop installer failed: %w", err)
	}
	return nil
}
