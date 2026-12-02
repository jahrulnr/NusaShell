package storagelease

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const (
	// MarkerFormatVersion is the generic migration-marker format version.
	MarkerFormatVersion = 1
	// MarkerStatusInProgress is the marker's only nonterminal state.
	MarkerStatusInProgress = "in_progress"
)

var migrationIDShape = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Marker is the generic control metadata a migration leaves in the target
// storage while its lifecycle is incomplete. Source fingerprints, checkpoints,
// ledgers, receipts, resume, and quarantine semantics belong to the migrator.
type Marker struct {
	FormatVersion int       `json:"formatVersion"`
	MigrationID   string    `json:"migrationId"`
	Target        Identity  `json:"target"`
	StartedAt     time.Time `json:"startedAt"`
	Status        string    `json:"status"`
}

// Validate enforces the generic marker invariant.
func (m Marker) Validate() error {
	if m.FormatVersion != MarkerFormatVersion {
		return fmt.Errorf("formatVersion = %d, want %d", m.FormatVersion, MarkerFormatVersion)
	}
	if !migrationIDShape.MatchString(m.MigrationID) {
		return fmt.Errorf("migrationId %q is not 32 lowercase hexadecimal characters", m.MigrationID)
	}
	if m.Target.Path == "" || m.Target.Volume == "" || m.Target.File == "" {
		return errors.New("target identity is incomplete")
	}
	if m.StartedAt.IsZero() {
		return errors.New("startedAt is empty")
	}
	if m.Status != MarkerStatusInProgress {
		return fmt.Errorf("status = %q, want %q", m.Status, MarkerStatusInProgress)
	}
	return nil
}

// ReadMarker reads and validates the generic marker under storagePath. A
// missing storage root or marker is (nil, nil); an unreadable, malformed, or
// invalid marker fails closed as MIGRATION_MARKER_CORRUPT.
func ReadMarker(storagePath string) (*Marker, error) {
	path := filepath.Join(storagePath, "migrations", "in-progress.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, markerCorruptError(path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m Marker
	if err := dec.Decode(&m); err != nil {
		return nil, markerCorruptError(path, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			err = errors.New("trailing JSON value")
		}
		return nil, markerCorruptError(path, err)
	}
	if err := m.Validate(); err != nil {
		return nil, markerCorruptError(path, err)
	}
	return &m, nil
}

// WriteMarker atomically creates the generic in-progress marker for this
// lease's exact target identity. Only the exclusive migration lease may write
// it; shared server/CLI leases cannot use this as a bypass. The format has one
// immutable state, so an existing marker is never overwritten here — recovery
// semantics belong to the validating migrator lifecycle. The file is staged,
// flushed, renamed, and the directory synced before return.
func (l *Lease) WriteMarker(m Marker) error {
	if l.mode != Exclusive {
		return errors.New("migration marker requires the exclusive storage lease")
	}
	if m.Target != l.identity {
		return fmt.Errorf("migration marker target %+v does not match lease identity %+v", m.Target, l.identity)
	}
	if err := m.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	dir := filepath.Join(l.path, "migrations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "in-progress.json")
	if _, err := os.Lstat(path); err == nil {
		return errors.New("migration marker already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(dir, "in-progress.json.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// CloseMarker atomically closes the validated in-progress marker for this
// exact exclusive lease. The existing marker must already exist and identify
// the same migration and target; a missing or mismatched marker is an error,
// never a successful close.
func (l *Lease) CloseMarker(m Marker) error {
	if l.mode != Exclusive {
		return errors.New("migration marker close requires the exclusive storage lease")
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if m.Target != l.identity {
		return fmt.Errorf("migration marker target %+v does not match lease identity %+v", m.Target, l.identity)
	}
	existing, err := ReadMarker(l.path)
	if err != nil {
		return err
	}
	if existing == nil {
		return errors.New("migration marker close requires an existing in-progress marker")
	}
	if existing.MigrationID != m.MigrationID || existing.Target.Volume != m.Target.Volume || existing.Target.File != m.Target.File {
		return fmt.Errorf("migration marker %q does not match migration %q for this lease", existing.MigrationID, m.MigrationID)
	}
	dir := filepath.Join(l.path, "migrations")
	if err := os.Remove(filepath.Join(dir, "in-progress.json")); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		// Windows cannot flush a directory handle (FlushFileBuffers → Access denied); NTFS journals the rename, and file contents are already fsynced.
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// CheckNoMarker enforces the normal-storage-open invariant on the lease's
// canonical target: any valid in-progress marker blocks the open.
func (l *Lease) CheckNoMarker() error {
	m, err := ReadMarker(l.path)
	if err != nil {
		return err
	}
	if m == nil {
		return nil
	}
	return &Error{Code: CodeIncomplete, Message: fmt.Sprintf(
		"MIGRATION_INCOMPLETE: storage opening refused because migration marker %s remains; this command did not open storage. The migrator that created it must complete or recover it through its validated lifecycle. Do not remove the marker manually.",
		m.MigrationID)}
}

func markerCorruptError(path string, cause error) error {
	return &Error{Code: CodeMarkerCorrupt, Cause: cause, Message: fmt.Sprintf(
		"MIGRATION_MARKER_CORRUPT: migration marker at %q cannot be parsed/validated: %v; server remains stopped. Only the originating migrator's validated recovery lifecycle may handle the target. Do not edit or remove the marker manually.",
		path, cause)}
}
