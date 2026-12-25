//go:build linux

package repofiletree

import (
	"errors"

	"golang.org/x/sys/unix"
)

// renameNoReplace asks the kernel for RENAME_NOREPLACE; a kernel or
// file system that does not know the flag falls back to
// check-then-rename.
func renameNoReplace(oldpath, newpath string) error {
	err := unix.Renameat2(unix.AT_FDCWD, oldpath, unix.AT_FDCWD, newpath, unix.RENAME_NOREPLACE)
	if err == nil {
		return nil
	}
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		return renameNoReplaceFallback(oldpath, newpath)
	}
	return err
}

func isCrossDevice(err error) bool { return errors.Is(err, unix.EXDEV) }

func noSpaceErr(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}
