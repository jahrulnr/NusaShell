//go:build !windows

package system

import "golang.org/x/sys/unix"

// DiskSpace reports the bytes available to this process and the total size
// of the filesystem holding path.
func DiskSpace(path string) (free, total uint64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize)                                        //nolint:gosec // block size is positive
	return uint64(st.Bavail) * bsize, uint64(st.Blocks) * bsize, nil //nolint:gosec,unconvert // int64 on some BSDs
}
