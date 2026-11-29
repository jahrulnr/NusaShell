//go:build windows

package pathutil

import (
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var compareStringOrdinal = windows.NewLazySystemDLL("kernel32.dll").NewProc("CompareStringOrdinal")

func PathsEqual(a, b string) bool {
	return CompareTargetPaths(filepath.Clean(a), filepath.Clean(b)) == 0
}

// CompareTargetPaths uses Windows' ordinal case-insensitive comparison rather
// than the process locale or a hand-written Unicode fold.
func CompareTargetPaths(a, b string) int {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	left, leftErr := windows.UTF16FromString(a)
	right, rightErr := windows.UTF16FromString(b)
	if leftErr != nil || rightErr != nil {
		return strings.Compare(a, b)
	}
	result, _, _ := compareStringOrdinal.Call(
		uintptr(unsafe.Pointer(utf16Pointer(left))), uintptr(len(left)),
		uintptr(unsafe.Pointer(utf16Pointer(right))), uintptr(len(right)),
		1,
	)
	runtime.KeepAlive(left)
	runtime.KeepAlive(right)
	switch result {
	case 1:
		return -1
	case 3:
		return 1
	case 2:
		return 0
	default:
		return strings.Compare(a, b)
	}
}

func utf16Pointer(value []uint16) *uint16 {
	if len(value) == 0 {
		return nil
	}
	return &value[0]
}
