//go:build !linux && !windows

package workload

// newPlatformBackend answers nil on hosts without a native workload
// boundary — they keep the unwrapped launch path.
func newPlatformBackend(_ string) hostBackend { return nil }
