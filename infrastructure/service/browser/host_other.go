//go:build !linux

package browser

// readOSRelease reads no distribution outside Linux: the RHEL family's
// EPEL advice is a Linux fact.
func readOSRelease() osRelease { return osRelease{} }

// epelEnabled is false outside Linux: there is no dnf repository list.
func epelEnabled(string) bool { return false }
