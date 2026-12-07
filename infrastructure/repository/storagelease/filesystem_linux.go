//go:build linux

package storagelease

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func filesystemType(path string) (string, error) {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", err
	}
	return linuxFilesystemType(filepath.Clean(path), string(raw))
}

func certifiedFilesystem(fs string) bool {
	switch fs {
	case "ext4", "xfs", "btrfs", "f2fs":
		return true
	default:
		return false
	}
}

func linuxFilesystemType(path, mountinfo string) (string, error) {
	bestLen := -1
	bestFS := ""
	for line := range strings.Lines(mountinfo) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sep := strings.Index(line, " - ")
		if sep < 0 {
			continue
		}
		before := strings.Fields(line[:sep])
		after := strings.Fields(line[sep+3:])
		if len(before) < 5 || len(after) < 1 {
			continue
		}
		mountPoint := unescapeMountInfoPath(before[4])
		if !pathWithinMount(path, mountPoint) {
			continue
		}
		if len(mountPoint) > bestLen {
			bestLen = len(mountPoint)
			bestFS = after[0]
		}
	}
	if bestFS == "" {
		return "", fmt.Errorf("no mountinfo entry covers %q", path)
	}
	return bestFS, nil
}

func pathWithinMount(path, mountPoint string) bool {
	path = filepath.Clean(path)
	mountPoint = filepath.Clean(mountPoint)
	if mountPoint == string(filepath.Separator) {
		return strings.HasPrefix(path, string(filepath.Separator))
	}
	return path == mountPoint || strings.HasPrefix(path, mountPoint+string(filepath.Separator))
}

func unescapeMountInfoPath(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				out.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		out.WriteByte(s[i])
	}
	return out.String()
}
