//go:build darwin

package system

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// FileVersion reads the version an app bundle declares —
// CFBundleShortVersionString in Contents/Info.plist — as MAJOR.MINOR.PATCH.
func FileVersion(path string) (string, error) {
	out, err := exec.Command("plutil", "-extract", "CFBundleShortVersionString", "raw", "-o", "-",
		filepath.Join(path, "Contents", "Info.plist")).Output()
	if err != nil {
		return "", fmt.Errorf("read bundle version: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}
