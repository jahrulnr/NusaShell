//go:build !linux

package system

func InContainer() bool { return false }
