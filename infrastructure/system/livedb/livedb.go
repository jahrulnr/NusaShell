// Package livedb tracks the SQLite database files this process holds open.
// POSIX record locks belong to the (process, inode) pair: closing any
// handle on a database file — anywhere in the process — drops every lock
// SQLite holds on it, including the WAL dead-man-switch lock on -shm. Code
// that opens arbitrary host paths inside the server asks Holds first.
package livedb

import (
	"os"
	"path/filepath"
	"sync"
)

// suffixes are the names SQLite gives a database's sidecar files.
var suffixes = []string{"", "-wal", "-shm", "-journal"}

var (
	mu       sync.Mutex
	registry []string
)

// Register records the database at path as open in this process. Every
// in-process opener of a NusaShell SQLite file calls it before its first
// statement. Registering a path again is a no-op; "" and ":memory:" are
// ignored. The path is made absolute and its directory's symlinks resolved.
func Register(path string) {
	if path == "" || path == ":memory:" {
		return
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		dir = filepath.Dir(abs)
	}
	resolved := filepath.Join(dir, filepath.Base(abs))
	mu.Lock()
	defer mu.Unlock()
	for _, r := range registry {
		if r == resolved {
			return
		}
	}
	registry = append(registry, resolved)
}

// Holds reports whether path names a registered database or its -wal,
// -shm, or -journal companion. It never opens path — only stats it.
func Holds(path string) bool {
	if path == "" {
		return false
	}
	mu.Lock()
	registered := make([]string, len(registry))
	copy(registered, registry)
	mu.Unlock()
	if len(registered) == 0 {
		return false
	}
	if info, err := os.Stat(path); err == nil {
		// The path resolves: it is live when it is the same file as a
		// registered database or one of its companions — symlinks and
		// hardlinks land here through the inode comparison.
		for _, d := range registered {
			for _, s := range suffixes {
				if other, err := os.Stat(d + s); err == nil && os.SameFile(info, other) {
					return true
				}
			}
		}
		return false
	}
	// The path does not resolve — a companion that does not exist yet.
	// Compare directories by identity and the leaf by name.
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return false
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return false
	}
	base := filepath.Base(path)
	for _, d := range registered {
		otherDir, err := os.Stat(filepath.Dir(d))
		if err != nil || !os.SameFile(dirInfo, otherDir) {
			continue
		}
		for _, s := range suffixes {
			if base == filepath.Base(d)+s {
				return true
			}
		}
	}
	return false
}
