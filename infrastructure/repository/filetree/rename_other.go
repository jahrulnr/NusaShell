//go:build !linux && !darwin && !windows

package repofiletree

import (
	"errors"
	"syscall"
)

// renameNoReplace has no kernel no-clobber rename on this platform —
// check-then-rename is the whole implementation.
func renameNoReplace(oldpath, newpath string) error {
	return renameNoReplaceFallback(oldpath, newpath)
}

func isCrossDevice(err error) bool { return errors.Is(err, syscall.EXDEV) }

func noSpaceErr(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
