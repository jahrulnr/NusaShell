package repository

import (
	"context"
	"io"
)

// PythonRuntime stores standalone distributions. A staged installation is
// invisible to Cached until its executable has passed the service probe.
type PythonRuntime interface {
	Cached() (string, error)
	Stage(ctx context.Context, archive io.Reader) (RuntimeInstallation, error)
	// CachedEnvironment answers the published package environment built for
	// key, or "" when that one was never finished or no longer starts.
	CachedEnvironment(key string) (string, error)
	StageEnvironment(key string, lock []byte) (PythonEnvironment, error)
	// Prune deletes environments a newer one replaced and abandoned stages. It leaves recent ones
	// alone: another process may be building one.
	Prune() error
}

// PythonEnvironment is a virtual environment under construction. Root is where
// the service creates it and Lock is the stored requirements file it installs.
type PythonEnvironment interface {
	RuntimeInstallation
	Root() string
	Lock() string
}

// ProgramRuntime stores single-file programs under names that carry their
// version, so a stored one is always the version that was asked for.
type ProgramRuntime interface {
	// CachedProgram answers a stored program's path, or "".
	CachedProgram(name, version string) (string, error)
	// StageProgram unpacks the one file called name (name.exe on Windows)
	// from a .tar.gz or .zip archive. Commit replaces the older versions.
	StageProgram(name, version string, archive []byte) (RuntimeInstallation, error)
}

type RuntimeInstallation interface {
	Executable() string
	Commit() error
	Close() error
}
