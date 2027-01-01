//go:build !linux && !darwin

package system

// HeldTree is the paused process tree of linux and macOS. Here a tree ends
// through its Job Object (Windows) or its process group.
type HeldTree struct{}

// HoldTree answers nil, which Kill and Release accept.
func HoldTree(int) *HeldTree { return nil }

func (*HeldTree) Kill()    {}
func (*HeldTree) Release() {}

// ProcessStart is unknown here.
func ProcessStart(int) string { return "" }

// KillLeftover finds nothing: a Windows Job Object ends its processes with
// the server that held it, and elsewhere no process can be identified.
func KillLeftover(int, string, string) bool { return false }
