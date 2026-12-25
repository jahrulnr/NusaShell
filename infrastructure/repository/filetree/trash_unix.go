//go:build !windows

package repofiletree

// trashSupported leaves the decision to wastebasket on unix — it knows
// each desktop's trash rules and reports ErrPlatformNotSupported where
// there is none, which Trash already maps to ErrTrashUnavailable.
func trashSupported(string) bool { return true }
