package livedb

// resetRegistry clears the process registry; tests that register paths
// call it so one case cannot leak into the next.
func resetRegistry() {
	mu.Lock()
	registry = nil
	mu.Unlock()
}
