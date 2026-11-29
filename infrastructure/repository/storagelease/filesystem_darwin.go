//go:build darwin

package storagelease

import (
	"bytes"

	"golang.org/x/sys/unix"
)

func filesystemType(path string) (string, error) {
	existing, err := nearestExisting(path)
	if err != nil {
		return "", err
	}
	var st unix.Statfs_t
	if err := unix.Statfs(existing, &st); err != nil {
		return "", err
	}
	return string(bytes.TrimRight(st.Fstypename[:], "\x00")), nil
}

func certifiedFilesystem(fs string) bool {
	switch fs {
	case "apfs", "hfs":
		return true
	default:
		return false
	}
}
