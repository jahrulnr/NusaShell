//go:build darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	appupdate "github.com/jahrulnr/nusashell/application/update"
	"github.com/jahrulnr/nusashell/infrastructure/delivery/cli/admin"
	"github.com/jahrulnr/nusashell/infrastructure/system"
)

// desktopInstall names the release file NusaShell Desktop updates from on
// this platform, where Core stages it beside binDir, and the step that puts
// it in place. asset is nil where no Desktop release builds.
func desktopInstall(binDir string) (asset func(version string) string, staged string, restarter appupdate.Restarter) {
	var arch string
	switch runtime.GOARCH {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "arm64"
	default:
		return nil, "", nil
	}
	staged = filepath.Join(binDir, "nusashell-desktop-update.zip")
	asset = func(v string) string { return "NusaShell-Desktop-" + v + "-mac-" + arch + ".zip" }
	return asset, staged, desktopBundle{zip: staged}
}

// desktopBundle swaps in the NusaShell Desktop app bundle the update
// staged as a zip. Core keeps running.
type desktopBundle struct{ zip string }

func (d desktopBundle) Mode() string { return "installer" }

func (d desktopBundle) Restart(string) error {
	defer os.Remove(d.zip)
	app := admin.InstalledDesktopPath()
	if app == "" {
		return errors.New("NusaShell Desktop is not installed in ~/Applications")
	}
	if err := system.ReplaceAppBundle(d.zip, app, "com.jahrulnr.nusashell"); err != nil {
		return fmt.Errorf("the NusaShell Desktop update failed: %w", err)
	}
	return nil
}
