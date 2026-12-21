//go:build !linux && !windows && !darwin

package system

// No supported manager yet on this platform. An empty list makes New
// report the platform as unavailable while keeping non-service commands
// (install --no-service, uninstall, serve) working.
var candidates []candidate
