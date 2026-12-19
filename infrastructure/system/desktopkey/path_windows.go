//go:build windows

package desktopkey

import (
	"os"
	"path/filepath"
)

// Path mirrors the admin installer's userDataDir — $XDG_DATA_HOME when
// set, else the local app-data root — with the credential inside the
// nusashell data dir.
func Path() (string, error) {
	dir, err := dataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, fileName), nil
}

// dataDir is install_windows.go's userDataDir expression, verbatim.
func dataDir() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Abs(filepath.Join(dir, "nusashell"))
	}
	local, err := localAppData()
	if err != nil {
		return "", err
	}
	return filepath.Join(local, "nusashell"), nil
}

// localAppData is install_windows.go's localAppData expression, verbatim.
func localAppData() (string, error) {
	if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
		return filepath.Abs(dir)
	}
	return os.UserCacheDir()
}
