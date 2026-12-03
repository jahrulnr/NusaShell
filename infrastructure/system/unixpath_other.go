//go:build !windows

package system

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// UnixLookPathIn searches file through an explicit Unix PATH value instead
// of the process environment. Detection is a PATH lookup only: empty entries
// and the current directory are deliberately not searched.
func UnixLookPathIn(file, pathValue string) (string, error) {
	if file == "" {
		return "", os.ErrInvalid
	}
	if strings.ContainsRune(file, '/') {
		return unixFindExecutable(file)
	}
	cwd := unixCurrentWorkDir()
	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" || unixPathIsCurrentWorkDir(dir, cwd) {
			continue
		}
		if found, err := unixFindExecutable(filepath.Join(dir, file)); err == nil {
			return found, nil
		}
	}
	return "", fs.ErrNotExist
}

func unixCurrentWorkDir() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return filepath.Clean(wd)
}

func unixPathIsCurrentWorkDir(dir, cwd string) bool {
	clean := filepath.Clean(dir)
	return clean == "." || cwd != "" && filepath.IsAbs(clean) && clean == cwd
}

func unixFindExecutable(file string) (string, error) {
	st, err := os.Stat(file)
	if err != nil || st.IsDir() || st.Mode().Perm()&0o111 == 0 {
		return "", fs.ErrNotExist
	}
	return file, nil
}
