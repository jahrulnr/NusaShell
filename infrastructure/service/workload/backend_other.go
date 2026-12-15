//go:build !linux

package workload

// newScopeBackend answers nil off linux — phase 1 ships the boundary on
// linux only; other platforms keep the unwrapped launch path until
// their chapters land.
func newScopeBackend() scopeBackend { return nil }
