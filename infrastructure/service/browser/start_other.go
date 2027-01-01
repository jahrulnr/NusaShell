//go:build !linux

package browser

import (
	"context"
	"io"
)

// downloadRunnable is true outside Linux: there the Chrome for Testing
// archive is built for the host's own C library.
func downloadRunnable() bool { return true }

// ensureSharedLibraries is a no-op outside Linux: the archive is built for
// the host's own C library, so nothing is installed by capability.
func ensureSharedLibraries(context.Context, string, io.Writer) error { return nil }
