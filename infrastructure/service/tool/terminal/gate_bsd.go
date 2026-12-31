//go:build darwin || freebsd || netbsd || openbsd

package toolexec

// observeKilled reports whether a kill-path signal asked the exit
// observer to stop — the BSD kqueue wait polls it between timeouts.
func (g *procGate) observeKilled() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.killed
}
