//go:build !linux && !darwin && !windows

package storagelease

import "errors"

func filesystemType(path string) (string, error) {
	return "", errors.New("filesystem identity is unknown on this platform")
}

func certifiedFilesystem(fs string) bool { return false }
