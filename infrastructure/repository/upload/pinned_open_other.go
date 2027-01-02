//go:build !unix

package repoupload

import (
	"io/fs"
	"os"
)

// openPinnedEntry opens name inside dirRoot on the ports without a
// no-follow, nonblocking open primitive — Windows today. os.Root already
// refuses path components that escape the root and resolves in-root
// links, and the caller's Lstat + os.SameFile + digest chain remains the
// swap defense, so the plain root open is the whole portable story here:
// there is no atomic no-follow on this platform. A POSIX FIFO has no
// equivalent — Windows named pipes live outside the filesystem namespace
// — so nothing can block this open.
func openPinnedEntry(dirRoot *os.Root, name string, _ fs.FileInfo) (*os.File, error) {
	return dirRoot.Open(name)
}
