package repofiletree

import (
	"errors"
	"io/fs"
	"os"
)

// renameNoReplaceFallback is the portable half of every platform's
// no-clobber rename: refuse an existing target, then let os.Rename do
// the move — a same-name race still lands on the kernel's own refusal.
func renameNoReplaceFallback(oldpath, newpath string) error {
	if _, err := os.Lstat(newpath); err == nil {
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(oldpath, newpath)
}
