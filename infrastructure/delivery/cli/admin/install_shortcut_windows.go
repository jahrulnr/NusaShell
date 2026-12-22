//go:build windows

package admin

import (
	"errors"
	"os"
	"path/filepath"
)

// startMenuShortcut is the .url entry under the user's Start Menu.
func startMenuShortcut() (string, error) {
	roaming, err := roamingAppData()
	if err != nil {
		return "", err
	}
	return filepath.Join(roaming, "Microsoft", "Windows", "Start Menu", "Programs", ProductName+".url"), nil
}

// installShortcut writes a Start Menu entry that opens the WebUI in
// the default browser.
func installShortcut(url string) error {
	link, err := startMenuShortcut()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	return os.WriteFile(link, []byte(internetShortcut(url)), 0o644)
}

// InstalledDesktopPath is the NusaShell Desktop executable when it is
// installed — the per-user NSIS install places it under %LOCALAPPDATA% —
// and "" otherwise.
func InstalledDesktopPath() string {
	local, err := localAppData()
	if err != nil {
		return ""
	}
	path := filepath.Join(local, "Programs", "nusashell-desktop", "nusashell-desktop.exe")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// desktopInstalled reports whether NusaShell Desktop is installed. Tests
// replace it.
var desktopInstalled = func() bool { return InstalledDesktopPath() != "" }

// removeShortcut deletes the Start Menu entry. A missing file is not
// an error.
func removeShortcut() error {
	link, err := startMenuShortcut()
	if err != nil {
		return err
	}
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
