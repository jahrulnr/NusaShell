// Package storagelease coordinates whole-storage access across NusaShell
// processes. The permanent sidecar's OS lock is the authority; holder records
// are diagnostics whose own locks prove whether their writer is still alive.
package storagelease

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ProtocolVersion is the holder-record format this build writes and reads.
const ProtocolVersion = 1

// Stable error identifiers rendered on stderr by the CLI boundary.
const (
	CodeBusy          = "STORAGE_LEASE_BUSY"
	CodeUnsupported   = "STORAGE_LEASE_UNSUPPORTED"
	CodePath          = "STORAGE_LEASE_PATH"
	CodeIncomplete    = "MIGRATION_INCOMPLETE"
	CodeMarkerCorrupt = "MIGRATION_MARKER_CORRUPT"
)

// Mode is the lock mode requested on the permanent storage sidecar.
type Mode int

const (
	// Shared lets ordinary servers and storage CLIs coexist.
	Shared Mode = iota + 1
	// Exclusive excludes every participating shared or exclusive holder.
	Exclusive
)

// Role is the participant kind recorded in the holder diagnostic.
type Role string

const (
	RoleServer     Role = "server"
	RoleStorageCLI Role = "storage-cli"
	RoleMigrator   Role = "migrator"
	RoleRestorer   Role = "restorer"
)

// Options configures one lease acquisition.
type Options struct {
	Role    Role
	Command string
	Version string
}

// Identity is the operating-system identity of the opened main sidecar.
// Path is diagnostic context; Volume and File are the identity that must stay
// stable across path spellings and symlinks.
type Identity struct {
	Path   string `json:"path"`
	Volume string `json:"volume"`
	File   string `json:"file"`
}

// Error carries one stable lease/marker error identifier.
type Error struct {
	Code    string
	Message string
	Cause   error
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Cause }

// Lease is one process's held storage lease. Close releases the holder record
// and the server sidecar before the main sidecar lock, and never unlinks or
// renames a sidecar.
type Lease struct {
	path          string
	identity      Identity
	mode          Mode
	sidecar       *os.File
	serverSidecar *os.File
	holder        *os.File
	holderPath    string
	closeOnce     sync.Once
	closeErr      error
}

// Path is the canonical storage directory this lease protects.
func (l *Lease) Path() string { return l.path }

// Identity is the operating-system identity of the held sidecar.
func (l *Lease) Identity() Identity { return l.identity }

// Mode is the acquired lock mode.
func (l *Lease) Mode() Mode { return l.mode }

type holderInfo struct {
	ProtocolVersion int       `json:"protocolVersion"`
	HolderID        string    `json:"holderId"`
	Storage         Identity  `json:"storage"`
	PID             int       `json:"pid"`
	StartedAt       time.Time `json:"startedAt"`
	Command         string    `json:"command"`
	Version         string    `json:"version"`
	Role            Role      `json:"role"`
}

var processStartedAt = time.Now().UTC()

// Acquire resolves storageDir, certifies local locking support, registers a
// process holder, and takes the requested nonblocking lock on the permanent
// sidecar. A server also takes a nonblocking exclusive lock on the server
// sidecar, so one storage runs one server. It creates only the parent needed
// for coordination and never opens or creates the storage root itself.
func Acquire(storageDir string, mode Mode, opts Options) (*Lease, error) {
	if mode != Shared && mode != Exclusive {
		return nil, leasePathError("validate lease mode", storageDir, fmt.Errorf("unknown mode %d", mode))
	}
	switch opts.Role {
	case RoleServer, RoleStorageCLI, RoleMigrator, RoleRestorer:
	default:
		return nil, leasePathError("validate lease role", storageDir, fmt.Errorf("unknown role %q", opts.Role))
	}
	canonical, err := canonicalStoragePath(storageDir)
	if err != nil {
		return nil, leasePathError("canonicalize storage path", storageDir, err)
	}
	parent, leaf := filepath.Dir(canonical), filepath.Base(canonical)
	if leaf == "." || leaf == string(filepath.Separator) || leaf == "" {
		return nil, leasePathError("derive storage leaf", canonical, errors.New("storage directory has no leaf"))
	}
	if err := certifyLeaseFilesystem(canonical); err != nil {
		return nil, err
	}
	if err := certifyLeaseFilesystem(parent); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, leasePathError("create storage parent", parent, err)
	}
	sidecarPath := filepath.Join(parent, "."+leaf+".nusashell.lock")
	serverSidecarPath := filepath.Join(parent, "."+leaf+".nusashell.server.lock")
	holderDir := sidecarPath + ".holders"
	if err := validateHolderDir(holderDir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(holderDir, 0o700); err != nil {
		return nil, leasePathError("create holder directory", holderDir, err)
	}
	sidecar, identity, err := openMainSidecar(sidecarPath, canonical)
	if err != nil {
		return nil, err
	}
	holder, holderPath, err := registerHolder(holderDir, identity, opts)
	if err != nil {
		_ = sidecar.Close()
		return nil, err
	}
	if err := lockFile(sidecar, mode == Exclusive); err != nil {
		holders := collectActiveHolders(holderDir, filepath.Base(holderPath))
		cleanupFailedAcquisition(holder, holderPath, sidecar)
		if isLockContention(err) {
			return nil, busyError(canonical, holders)
		}
		return nil, unsupportedError(canonical, filesystemNameForError(canonical), err)
	}
	if mode == Exclusive {
		removeStaleHolders(holderDir, filepath.Base(holderPath))
	}
	var serverSidecar *os.File
	if opts.Role == RoleServer && mode == Shared {
		f, _, err := openMainSidecar(serverSidecarPath, canonical)
		if err != nil {
			cleanupFailedAcquisition(holder, holderPath, sidecar)
			return nil, err
		}
		if err := lockFile(f, true); err != nil {
			_ = f.Close()
			var holders []holderInfo
			for _, h := range collectActiveHolders(holderDir, filepath.Base(holderPath)) {
				if h.Role == RoleServer {
					holders = append(holders, h)
				}
			}
			cleanupFailedAcquisition(holder, holderPath, sidecar)
			if isLockContention(err) {
				return nil, busyError(canonical, holders)
			}
			return nil, unsupportedError(canonical, filesystemNameForError(canonical), err)
		}
		serverSidecar = f
	}
	return &Lease{
		path: canonical, identity: identity, mode: mode,
		sidecar: sidecar, serverSidecar: serverSidecar,
		holder: holder, holderPath: holderPath,
	}, nil
}

// Close releases the process holder while the lease is still held, deletes
// only that holder record, releases the server sidecar, then releases the
// main sidecar lock last. It is idempotent and never deletes or renames a
// sidecar.
func (l *Lease) Close() error {
	l.closeOnce.Do(func() {
		var errs []error
		if l.holder != nil {
			if err := unlockFile(l.holder); err != nil {
				errs = append(errs, fmt.Errorf("release holder lock: %w", err))
			}
			if err := l.holder.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close holder record: %w", err))
			}
		}
		if l.holderPath != "" {
			if err := os.Remove(l.holderPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("remove holder record: %w", err))
			}
		}
		if l.serverSidecar != nil {
			if err := unlockFile(l.serverSidecar); err != nil {
				errs = append(errs, fmt.Errorf("release server lease: %w", err))
			}
			if err := l.serverSidecar.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close server lease sidecar: %w", err))
			}
		}
		if l.sidecar != nil {
			if err := unlockFile(l.sidecar); err != nil {
				errs = append(errs, fmt.Errorf("release storage lease: %w", err))
			}
			if err := l.sidecar.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close storage lease sidecar: %w", err))
			}
		}
		l.closeErr = errors.Join(errs...)
	})
	return l.closeErr
}

func canonicalStoragePath(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("storage directory is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if isFilesystemRoot(abs) {
		return "", fmt.Errorf("storage directory %q is a filesystem root", abs)
	}
	resolved, err := resolveNearestExisting(abs)
	if err != nil {
		return "", err
	}
	resolved = filepath.Clean(resolved)
	if isFilesystemRoot(resolved) {
		return "", fmt.Errorf("storage directory %q resolves to a filesystem root", resolved)
	}
	if fi, err := os.Stat(resolved); err == nil && !fi.IsDir() {
		return "", fmt.Errorf("storage path %q is not a directory", resolved)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return resolved, nil
}

func isFilesystemRoot(path string) bool {
	volume := filepath.VolumeName(path)
	rest := strings.TrimPrefix(path, volume)
	return rest == "" || rest == string(filepath.Separator)
}

func resolveNearestExisting(path string) (string, error) {
	cur := path
	var missing []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			base, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			resolved := filepath.Clean(base)
			for _, part := range missing {
				resolved = filepath.Join(resolved, part)
			}
			return resolved, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("no existing parent for %q", path)
		}
		missing = append([]string{filepath.Base(cur)}, missing...)
		cur = parent
	}
}

func certifyLeaseFilesystem(path string) error {
	fs, err := filesystemType(path)
	if err != nil {
		return unsupportedError(path, "unknown filesystem", err)
	}
	if !certifiedFilesystem(fs) {
		return unsupportedError(path, fs, nil)
	}
	return nil
}

func filesystemNameForError(path string) string {
	fs, err := filesystemType(path)
	if err != nil {
		return "unknown filesystem"
	}
	return fs
}

func validateHolderDir(dir string) error {
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return leasePathError("inspect holder directory", dir, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return leasePathError("inspect holder directory", dir, errors.New("path is a symlink"))
	}
	if !fi.IsDir() {
		return leasePathError("inspect holder directory", dir, errors.New("path is not a directory"))
	}
	return nil
}

func openMainSidecar(path, canonical string) (*os.File, Identity, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, Identity{}, leasePathError("inspect lock sidecar", path, errors.New("path is a symlink"))
		}
		if !fi.Mode().IsRegular() {
			return nil, Identity{}, leasePathError("inspect lock sidecar", path, errors.New("path is not a regular file"))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, Identity{}, leasePathError("inspect lock sidecar", path, err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, Identity{}, leasePathError("open lock sidecar", path, err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, Identity{}, leasePathError("stat lock sidecar", path, err)
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, Identity{}, leasePathError("stat lock sidecar", path, errors.New("path is not a regular file"))
	}
	volume, file, err := fileIdentity(f)
	if err != nil {
		_ = f.Close()
		return nil, Identity{}, unsupportedError(canonical, filesystemNameForError(canonical), err)
	}
	return f, Identity{Path: canonical, Volume: volume, File: file}, nil
}

func registerHolder(dir string, identity Identity, opts Options) (*os.File, string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return nil, "", leasePathError("generate holder id", dir, err)
	}
	id := hex.EncodeToString(raw)
	path := filepath.Join(dir, id+".json")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "", leasePathError("create holder record", path, err)
	}
	if err := lockFile(f, true); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		if isLockContention(err) {
			return nil, "", leasePathError("lock holder record", path, err)
		}
		return nil, "", unsupportedError(identity.Path, filesystemNameForError(identity.Path), err)
	}
	command := strings.TrimSpace(opts.Command)
	if command == "" {
		command = filepath.Base(os.Args[0])
	}
	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = "unknown"
	}
	record := holderInfo{
		ProtocolVersion: ProtocolVersion,
		HolderID:        id,
		Storage:         identity,
		PID:             os.Getpid(),
		StartedAt:       processStartedAt,
		Command:         command,
		Version:         version,
		Role:            opts.Role,
	}
	rawJSON, err := json.Marshal(record)
	if err == nil {
		_, err = f.Write(append(rawJSON, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		_ = unlockFile(f)
		_ = f.Close()
		_ = os.Remove(path)
		return nil, "", leasePathError("write holder record", path, err)
	}
	return f, path, nil
}

func cleanupFailedAcquisition(holder *os.File, holderPath string, sidecar *os.File) {
	if holder != nil {
		_ = unlockFile(holder)
		_ = holder.Close()
	}
	if holderPath != "" {
		_ = os.Remove(holderPath)
	}
	if sidecar != nil {
		_ = sidecar.Close()
	}
}

func collectActiveHolders(dir, selfFile string) []holderInfo {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []holderInfo
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || entry.Name() == selfFile {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		lockErr := lockFile(f, true)
		if lockErr == nil {
			_ = unlockFile(f)
			_ = f.Close()
			continue
		}
		if !isLockContention(lockErr) {
			_ = f.Close()
			continue
		}
		raw, readErr := io.ReadAll(f)
		_ = f.Close()
		if readErr != nil {
			continue
		}
		var h holderInfo
		if json.Unmarshal(raw, &h) != nil || h.HolderID == "" || h.PID == 0 {
			continue
		}
		out = append(out, h)
	}
	return out
}

func removeStaleHolders(dir, selfFile string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || entry.Name() == selfFile {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		if lockErr := lockFile(f, true); lockErr == nil {
			_ = unlockFile(f)
			_ = f.Close()
			_ = os.Remove(path)
			continue
		}
		_ = f.Close()
	}
}

func busyError(storage string, holders []holderInfo) error {
	if len(holders) == 0 {
		return &Error{Code: CodeBusy, Message: fmt.Sprintf(
			"STORAGE_LEASE_BUSY: storage %q is in use by an unknown/old NusaShell process or external writer; stop all users of the storage and retry. Do not delete the lock sidecar.",
			storage)}
	}
	parts := make([]string, 0, len(holders))
	for _, h := range holders {
		parts = append(parts, fmt.Sprintf("pid %d (started %s, command %q, version %q, role %q)",
			h.PID, h.StartedAt.UTC().Format(time.RFC3339Nano), h.Command, h.Version, h.Role))
	}
	return &Error{Code: CodeBusy, Message: fmt.Sprintf(
		"STORAGE_LEASE_BUSY: storage %q is in use by %s; stop the listed NusaShell server/command normally and retry. Do not delete the lock sidecar.",
		storage, strings.Join(parts, "; "))}
}

func unsupportedError(storage, filesystem string, cause error) error {
	if strings.TrimSpace(filesystem) == "" {
		filesystem = "unknown filesystem"
	}
	return &Error{Code: CodeUnsupported, Cause: cause, Message: fmt.Sprintf(
		"STORAGE_LEASE_UNSUPPORTED: storage %q is on %s, which does not meet NusaShell's durable-storage and certified cross-process locking requirements. Move storage to a persistent local filesystem supported for storage leases; no storage was opened.",
		storage, filesystem)}
}

func leasePathError(operation, path string, err error) error {
	return &Error{Code: CodePath, Cause: err, Message: fmt.Sprintf(
		"STORAGE_LEASE_PATH: cannot %s at %q: %v; no storage was opened", operation, path, err)}
}
