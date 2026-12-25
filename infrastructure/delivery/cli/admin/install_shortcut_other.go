//go:build !linux && !windows && !darwin

package admin

// No menu integration on this platform yet — install still succeeds.
func installShortcut(string) error { return nil }
func removeShortcut() error        { return nil }

// InstalledDesktopPath is the NusaShell Desktop executable when it is
// installed — no Desktop build targets this platform, so it is always "".
func InstalledDesktopPath() string { return "" }

// desktopInstalled reports whether NusaShell Desktop is installed — no
// Desktop build targets this platform. Tests replace it.
var desktopInstalled = func() bool { return InstalledDesktopPath() != "" }
