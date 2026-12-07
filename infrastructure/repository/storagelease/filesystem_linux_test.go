//go:build linux

package storagelease

import "testing"

func mountinfoLine(_, _ int, mountPoint, fs string) string {
	return "36 25 8:1 / " + mountPoint + " rw,relatime shared:1 - " + fs + " /dev/root rw,errors=continue"
}

func TestLinuxFilesystemTypeUsesLongestMountAndUnescapesPaths(t *testing.T) {
	mountinfo := mountinfoLine(8, 1, "/", "ext4") + "\n" +
		mountinfoLine(8, 2, `/mnt/space\040dir`, "xfs") + "\n" +
		mountinfoLine(8, 3, `/mnt/space\040dir/nested`, "btrfs") + "\n"
	for path, want := range map[string]string{
		"/etc":                         "ext4",
		"/mnt/space dir/data":          "xfs",
		"/mnt/space dir/nested/target": "btrfs",
	} {
		got, err := linuxFilesystemType(path, mountinfo)
		if err != nil || got != want {
			t.Fatalf("linuxFilesystemType(%q) = %q, %v; want %q", path, got, err, want)
		}
	}
}

func TestLinuxFilesystemAllowlist(t *testing.T) {
	for _, fs := range []string{"ext4", "xfs", "btrfs", "f2fs"} {
		if !certifiedFilesystem(fs) {
			t.Fatalf("%s rejected", fs)
		}
	}
	for _, fs := range []string{"tmpfs", "nfs", "nfs4", "cifs", "smb3", "vfat", "exfat", "fuse", "fuseblk", "ntfs3", "overlay", "unknown"} {
		if certifiedFilesystem(fs) {
			t.Fatalf("%s accepted", fs)
		}
	}
}
