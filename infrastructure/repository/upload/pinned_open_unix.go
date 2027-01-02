//go:build unix

package repoupload

import (
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// openPinnedEntry opens name inside the verified upload directory
// dirRoot for reading. dirInfo is the Lstat identity of that directory
// the caller already observed; the returned handle's own Stat must still
// be checked against the leaf's Lstat — this helper's job is only a safe
// open.
//
// os.Root keeps its directory descriptors private, so the dirfd comes
// from dirRoot's path instead. That open gets the same treatment as the
// leaf: O_DIRECTORY|O_NOFOLLOW|O_NONBLOCK refuse a path swapped for a
// non-directory, a link, or a FIFO that would block a plain open, and
// the SameFile below pins the verified inode so openat resolves name
// against that descriptor, never the path — a rename or link swap after
// this point cannot redirect the open. O_NOFOLLOW on the leaf refuses a
// file that became a link, and its O_NONBLOCK keeps a FIFO from blocking
// forever; the caller's regular-file check then rejects what the
// descriptor shows.
func openPinnedEntry(dirRoot *os.Root, name string, dirInfo fs.FileInfo) (*os.File, error) {
	fd, err := unix.Open(dirRoot.Name(), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: dirRoot.Name(), Err: err}
	}
	dir := os.NewFile(uintptr(fd), dirRoot.Name())
	defer dir.Close()
	dinfo, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(dirInfo, dinfo) {
		return nil, errEntrySwapped
	}
	ffd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	return os.NewFile(uintptr(ffd), dirRoot.Name()+string(os.PathSeparator)+name), nil
}
