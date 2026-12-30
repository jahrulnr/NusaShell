//go:build !windows && !darwin && !linux

package install

import "context"

// hostRequirements is a stub on platforms with no pinned Optimus
// asset — the app refuses the install as unsupported before this runs.
func hostRequirements(context.Context) error { return nil }
