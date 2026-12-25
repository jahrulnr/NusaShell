//go:build !windows

package desktopkey

import (
	"os"
	"path/filepath"
)

// Path is the credential's location: <share>/nusashell/desktop-bridge.key
// where share is $XDG_DATA_HOME when set, else ~/.local/share — the same
// data root the admin installer's userShareDir resolves.
func Path() (string, error) {
	share, err := shareDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(share, "nusashell", fileName), nil
}

// shareDir mirrors the admin installer's userShareDir.
func shareDir() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(home, ".local", "share"))
}
