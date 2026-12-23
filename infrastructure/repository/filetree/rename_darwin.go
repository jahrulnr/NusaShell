//go:build darwin

package repofiletree

import (
	"errors"

	"golang.org/x/sys/unix"
)

// renameNoReplace asks for renamex_np's RENAME_EXCL; a file system that
// does not know the flag falls back to check-then-rename.
func renameNoReplace(oldpath, newpath string) error {
	err := unix.RenamexNp(oldpath, newpath, unix.RENAME_EXCL)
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
