package valueobject

// WatchResult is what one run of a watcher's check saw. Err is set when the
// check could not run at all (no such command, a timeout, a refused
// connection); then Passed and Output say nothing.
type WatchResult struct {
	// Passed: the command exited 0, or the URL answered 2xx/3xx.
	Passed bool
	// Output is the command's combined output, or the URL's status line and
	// body — clipped by the probe.
	Output string
	Err    string
}
