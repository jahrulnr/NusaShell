//go:build !windows && !darwin

package main

import appupdate "github.com/jahrulnr/nusashell/application/update"

// desktopInstall names the release file NusaShell Desktop updates from on
// this platform, where Core stages it beside binDir, and the step that puts
// it in place. asset is nil where no Desktop release builds.
func desktopInstall(string) (asset func(version string) string, staged string, restarter appupdate.Restarter) {
	return nil, "", nil
}
