//go:build windows

package storagelease

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
)

func filesystemType(path string) (string, error) {
	existing, err := nearestExisting(path)
	if err != nil {
		return "", err
	}
	path16, err := windows.UTF16PtrFromString(existing)
	if err != nil {
		return "", err
	}
	volumeBuf := make([]uint16, 1024)
	if err := windows.GetVolumePathName(path16, &volumeBuf[0], uint32(len(volumeBuf))); err != nil {
		return "", err
	}
	driveType := windows.GetDriveType(&volumeBuf[0])
	if driveType == windows.DRIVE_REMOTE {
		return "network share", nil
	}
	if driveType != windows.DRIVE_FIXED {
		return fmt.Sprintf("non-local drive type %d", driveType), nil
	}
	fsBuf := make([]uint16, 261)
	if err := windows.GetVolumeInformation(&volumeBuf[0], nil, 0, nil, nil, nil, &fsBuf[0], uint32(len(fsBuf))); err != nil {
		return "", err
	}
	return windows.UTF16ToString(fsBuf), nil
}

func certifiedFilesystem(fs string) bool {
	return strings.EqualFold(fs, "NTFS")
}
