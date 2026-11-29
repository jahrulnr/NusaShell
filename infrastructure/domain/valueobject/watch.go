package valueobject

// WatchResult is what one run of a watcher's check saw. Err is set when the
// probe could not determine a result (a timeout, DNS failure, or transport
// error); then Passed and Output say nothing. A refused TCP connection and an
// HTTP 4xx/5xx response are known failures, not broken probes.
type WatchResult struct {
	// Passed: TCP connected, or the URL answered 2xx/3xx.
	Passed bool
	// Output is the typed probe's stable output, clipped by the adapter.
	Output string
	Err    string
}
