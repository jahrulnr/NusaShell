//go:build darwin

package admin

import (
	"os"
	"path/filepath"
)

// macOS has no WebUI launcher entry: NusaShell Desktop's app bundle in
// ~/Applications is the launcher.
func installShortcut(string) error { return nil }
func removeShortcut() error        { return nil }

// InstalledDesktopPath is the NusaShell Desktop app bundle when it is
// installed — install.sh places it in ~/Applications — and "" otherwise.
func InstalledDesktopPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(home, "Applications", "NusaShell.app")
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return ""
	}
	return path
}

// desktopInstalled reports whether NusaShell Desktop is installed. Tests
// replace it.
var desktopInstalled = func() bool { return InstalledDesktopPath() != "" }
