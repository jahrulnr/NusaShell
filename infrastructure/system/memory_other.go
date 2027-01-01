//go:build !linux && !windows

package system

// AvailableMemoryBytes is unknown here: macOS counts memory it would give
// back at once as used, so its figure would alarm without a cause.
func AvailableMemoryBytes() int64 { return 0 }
