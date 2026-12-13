// Package restore holds the repository-side mechanics of archive
// restore: the staging area a validated upload waits in, and the config
// path extraction the preview reports. It owns storage mechanics only —
// the intake state machine and preview decisions live in
// application/restore.
package reporestore

import (
	"fmt"
	"os"
	"path/filepath"
)

// DirSuffix names the staging area: a sibling of the storage root, so a
// restore never writes inside the live tree before the owner confirms.
const DirSuffix = ".restore-staging"

// The staging area's fixed file names. pending.json is the apply marker
// a later chapter writes; this chapter only checks for its presence when
// deciding whether a leftover staging dir may be swept.
const (
	IncomingName = "incoming.bin" // the raw upload, sealed or plain
	ArchiveName  = "archive.zip"  // the validated plain zip
	PendingName  = "pending.json"
)

// Dir returns the staging directory for a storage root.
func Dir(storageDir string) string {
	return filepath.Clean(storageDir) + DirSuffix
}

// IncomingPath and ArchivePath locate the two intake files inside dir.
func IncomingPath(dir string) string { return filepath.Join(dir, IncomingName) }
func ArchivePath(dir string) string  { return filepath.Join(dir, ArchiveName) }

// Ensure creates the staging area (0700) and returns its path. The parent
// — the storage root's directory — must be writable; any failure is
// reported so the caller can answer restore_unavailable.
func Ensure(storageDir string) (string, error) {
	dir := Dir(storageDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("cannot create restore staging %s: %w", dir, err)
	}
	// MkdirAll succeeds on an existing directory without checking it is
	// usable; confirm the area actually takes files before intake starts.
	probe, err := os.CreateTemp(dir, ".probe-")
	if err != nil {
		return "", fmt.Errorf("restore staging %s is not writable: %w", dir, err)
	}
	name := probe.Name()
	probe.Close()
	os.Remove(name)
	return dir, nil
}

// Remove deletes the whole staging area. A missing area is not an error.
func Remove(storageDir string) error {
	return os.RemoveAll(Dir(storageDir))
}

// Sweep is the boot-time cleanup: a staging dir left by an interrupted
// intake is removed, unless it carries pending.json — the apply marker a
// later chapter writes meaning "resume me at next start". This chapter
// never writes that marker, so any dir without one is safe to drop.
// It reports whether a dir was removed.
func Sweep(storageDir string) (bool, error) {
	dir := Dir(storageDir)
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if _, err := os.Stat(filepath.Join(dir, PendingName)); err == nil {
		return false, nil // a pending apply owns this dir — keep it
	}
	if err := os.RemoveAll(dir); err != nil {
		return false, err
	}
	return true, nil
}
