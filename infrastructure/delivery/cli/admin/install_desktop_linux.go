//go:build linux

package admin

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	repoappicon "github.com/jahrulnr/nusashell/infrastructure/repository/appicon"
)

// installShortcut drops the WebUI into the applications menu: a
// .desktop entry under the user's applications dir plus the icon the
// menu resolves by name, then a best-effort icon-cache refresh.
func installShortcut(url string) error {
	share, err := userShareDir()
	if err != nil {
		return err
	}
	desktop := filepath.Join(share, "applications", "nusashell.desktop")
	if err := os.MkdirAll(filepath.Dir(desktop), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(desktop, []byte(desktopEntry(url)), 0o644); err != nil {
		return err
	}
	iconTheme := filepath.Join(share, "icons", "hicolor")
	if _, err := repoappicon.Write(filepath.Join(iconTheme, "256x256", "apps")); err != nil {
		return err
	}
	refreshIconCache(iconTheme)
	return nil
}

// refreshIconCache asks GTK to rebuild the theme cache — best-effort,
// absent on headless or non-GTK desktops.
func refreshIconCache(theme string) {
	if path, err := exec.LookPath("gtk-update-icon-cache"); err == nil {
		_ = exec.Command(path, "-f", "-t", theme).Run()
	}
}

// systemDesktopPath is where the .deb's postinst links the Desktop
// launcher. Tests point it at a scratch file.
var systemDesktopPath = "/usr/bin/nusashell-desktop"

// InstalledDesktopPath is the NusaShell Desktop executable when it is
// installed — the .deb's postinst links its launcher into /usr/bin, and
// install.sh unpacks the Linux AppImage under the user's data dir — and ""
// otherwise. The system package wins when both exist.
func InstalledDesktopPath() string {
	if _, err := os.Stat(systemDesktopPath); err == nil {
		return systemDesktopPath
	}
	share, err := userShareDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(share, "nusashell-desktop", "nusashell-desktop")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// desktopInstalled reports whether NusaShell Desktop is installed. Tests
// replace it.
var desktopInstalled = func() bool { return InstalledDesktopPath() != "" }

// removeShortcut deletes the menu entry and the icon it resolves.
// Missing files are not an error.
func removeShortcut() error {
	share, err := userShareDir()
	if err != nil {
		return err
	}
	var first error
	for _, path := range []string{
		filepath.Join(share, "applications", "nusashell.desktop"),
		filepath.Join(share, "icons", "hicolor", "256x256", "apps", "nusashell.png"),
	} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	refreshIconCache(filepath.Join(share, "icons", "hicolor"))
	return first
}
