//go:build windows

package system

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FileVersion reads the product version an executable's version resource
// carries, as MAJOR.MINOR.PATCH.
func FileVersion(path string) (string, error) {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil {
		return "", err
	}
	if size == 0 {
		return "", fmt.Errorf("no version information: %s", path)
	}
	block := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&block[0])); err != nil {
		return "", err
	}
	var info *windows.VS_FIXEDFILEINFO
	var infoSize uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&block[0]), `\`, unsafe.Pointer(&info), &infoSize); err != nil {
		return "", err
	}
	if info == nil {
		return "", fmt.Errorf("no fixed file information: %s", path)
	}
	return fmt.Sprintf("%d.%d.%d",
		info.ProductVersionMS>>16, info.ProductVersionMS&0xffff, info.ProductVersionLS>>16), nil
}
