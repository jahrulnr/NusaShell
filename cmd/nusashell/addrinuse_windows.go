//go:build windows

package main

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

// addrInUse reports a bind failure for a taken port. The posix errno does
// not unwrap from a Windows socket error, so the WSA constant is checked
// beside it.
func addrInUse(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, windows.WSAEADDRINUSE)
}
