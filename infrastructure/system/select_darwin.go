//go:build darwin

package system

// candidates on macOS — launchd is the per-user manager: a LaunchAgent
// in ~/Library/LaunchAgents driven through the gui/<uid> domain.
// launchctl ships with the OS, so PATH presence is the only probe.
var candidates = []candidate{
	{"launchd", launchd{}, binaryOnPath("launchctl")},
}
