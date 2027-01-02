//go:build unix

package serverlog

import (
	"os"

	"golang.org/x/sys/unix"
)

// openPanicFile opens panic.log refusing a final-component symlink:
// O_NOFOLLOW makes the open itself fail instead of following the link to
// its target. The Lstat in OpenPanicFile already refuses links it can
// see; this closes the check-then-open race.
func openPanicFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|unix.O_NOFOLLOW, 0o600)
}
