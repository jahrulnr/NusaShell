//go:build !unix && !windows

package storagelease

import (
	"errors"
	"os"
)

var errNoLeaseLocking = errors.New("this platform has no certified shared/exclusive file-lock adapter")

func lockFile(f *os.File, exclusive bool) error { return errNoLeaseLocking }
func unlockFile(f *os.File) error               { return errNoLeaseLocking }
func isLockContention(err error) bool           { return false }
func fileIdentity(f *os.File) (volume, file string, err error) {
	return "", "", errNoLeaseLocking
}
