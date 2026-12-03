//go:build windows

package system

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// WindowsLookPathIn searches file through an explicit Windows PATH value.
// It mirrors exec.LookPath's suffix rules without consulting the process's
// immutable-at-start environment, and deliberately has no current-directory
// step: detection is a PATH lookup, not permission to execute a same-named
// file beside the server's working directory.
func WindowsLookPathIn(file, pathValue, pathExt string) (string, error) {
	if file == "" {
		return "", os.ErrInvalid
	}
	if strings.ContainsAny(file, `:\/`) {
		return windowsFindExecutable(file, pathExt)
	}
	for _, dir := range strings.Split(pathValue, ";") {
		if dir == "" {
			continue
		}
		if found, err := windowsFindExecutable(filepath.Join(dir, file), pathExt); err == nil {
			return found, nil
		}
	}
	return "", fs.ErrNotExist
}

func windowsFindExecutable(file, pathExt string) (string, error) {
	for _, candidate := range windowsExecutableCandidates(file, pathExt) {
		st, err := os.Stat(candidate)
		if err == nil && !st.IsDir() {
			return candidate, nil
		}
	}
	return "", fs.ErrNotExist
}
