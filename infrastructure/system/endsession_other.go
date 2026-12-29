//go:build !windows

package system

// WatchEndSession is a no-op off Windows: the service managers and init
// systems there already deliver SIGTERM on logout and shutdown, which
// runs the same shutdown sequence.
func WatchEndSession(func(), <-chan struct{}) {}
