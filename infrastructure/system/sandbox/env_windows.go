//go:build windows

package sandbox

import (
	"os"
	"path/filepath"
)

// copiedEnv is the server variables copied into the child when set
// (ADR-0019 §4): Winsock does not start without SystemRoot.
var copiedEnv = []string{
	"PATH", "PATHEXT", "SystemRoot", "SystemDrive", "windir", "ComSpec",
	"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE", "OS", "LANG", "TZ",
}

// fixedEnv is the pair every confined command gets on Windows (ADR-0019
// §7): Node.js resolves the real path of every module it loads, which
// reads ancestors like C:\ that the container cannot read, so symlink
// preservation keeps the lookups inside granted paths.
var fixedEnv = []string{"NODE_OPTIONS=--preserve-symlinks --preserve-symlinks-main"}

// homeEnv returns the home and temporary-directory variables for home and
// tmp (both already created), creating any further directory it names.
// Windows programs look under USERPROFILE, APPDATA, and LOCALAPPDATA, and
// TEMP/TMP are the same directory as TMPDIR.
func homeEnv(home, tmp string) ([]string, error) {
	appData := filepath.Join(home, "AppData", "Roaming")
	localAppData := filepath.Join(home, "AppData", "Local")
	for _, dir := range []string{appData, localAppData} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	return []string{
		"HOME=" + home,
		"USERPROFILE=" + home,
		"APPDATA=" + appData,
		"LOCALAPPDATA=" + localAppData,
		"TMPDIR=" + tmp,
		"TEMP=" + tmp,
		"TMP=" + tmp,
	}, nil
}
