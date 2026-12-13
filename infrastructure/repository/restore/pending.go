package reporestore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// Pending marker states — pending.json's lifecycle. "staged" means the
// archive is extracted and waiting for the restart; "applying" means the
// boot-time swap began and a crash must roll back, never resume.
const (
	PendingStaged   = "staged"
	PendingApplying = "applying"
)

// Restore modes the marker can carry.
const (
	ModeReplace = "replace"
	ModeExtend  = "extend"
)

// PendingMarker is the pending.json document: everything the boot-time
// apply needs, and nothing secret — no password, no hash, no token.
type PendingMarker struct {
	State                string                       `json:"state"`
	Mode                 string                       `json:"mode"`
	Categories           []valueobject.BackupCategory `json:"categories"`
	RestoreOwnerPassword bool                         `json:"restoreOwnerPassword"`
	SourceName           string                       `json:"sourceName"`
	CreatedAt            time.Time                    `json:"createdAt"`
	Manifest             PendingManifest              `json:"manifest"`
	PreRestoreDir        string                       `json:"preRestoreDir"`
	StartedAt            string                       `json:"startedAt"`
	// OldMoved records that THIS apply's rename-old succeeded — the
	// pre-restore dir is provably our own copy of the old root. Rollback
	// may delete the live root only when it is set; without it both
	// directories may be the only copies and nothing may be removed.
	OldMoved bool `json:"oldMoved"`
	// Renames is the extend mode's room-naming decision, computed at
	// confirm time against the then-current rooms — only the rooms
	// whose label or title actually changes are listed.
	Renames []valueobject.RoomRename `json:"renames,omitempty"`
	// ConfigWritePending records — before the overwrite runs — that
	// this apply will replace the live config document, so a crash or
	// rollback restores the staging copy of the previous bytes (or
	// removes the written file when ConfigExisted is false). The
	// destination is always ApplyDeps.ConfigPath; the marker never
	// carries a path.
	ConfigWritePending bool `json:"configWritePending,omitempty"`
	ConfigExisted      bool `json:"configExisted,omitempty"`
}

// PendingManifest is the archive facts the result record echoes.
type PendingManifest struct {
	AppVersion      string `json:"appVersion"`
	MigrationNumber int    `json:"migrationNumber"`
	Files           int    `json:"files"`
}

// Result record states.
const (
	ResultSucceeded = "succeeded"
	ResultFailed    = "failed"
)

// ResultRecord is restore-result.json, written into the live storage
// root after an apply — success or rollback — so the owner can see what
// the last restore did.
type ResultRecord struct {
	State          string                       `json:"state"`
	At             time.Time                    `json:"at"`
	Mode           string                       `json:"mode"`
	Categories     []valueobject.BackupCategory `json:"categories"`
	Files          int                          `json:"files"`
	Threads        ResultThreads                `json:"threads"`
	Login          string                       `json:"login"` // kept|restored|none
	PreRestorePath string                       `json:"preRestorePath"`
	Error          string                       `json:"error"`
	RolledBack     bool                         `json:"rolledBack"`
	// Extend-mode detail: the rooms the apply overwrote, the naming
	// decisions it applied, how many staged items landed per category,
	// and the storage-relative item names skipped because they would
	// have landed outside the storage root (an externally configured
	// browser profile dir). All empty for a replace apply.
	Overwritten []valueobject.ThreadRef `json:"overwritten,omitempty"`
	Renames     []RoomRenameRecord      `json:"renames,omitempty"`
	Counts      map[string]int          `json:"counts,omitempty"`
	Skipped     []string                `json:"skipped,omitempty"`
}

// ResultThreads counts rooms before and after the swap.
type ResultThreads struct {
	Before int `json:"before"`
	After  int `json:"after"`
}

// RoomRenameRecord is the result record's per-room naming report: the
// archive's original names and the names the room actually took.
type RoomRenameRecord struct {
	ID       string `json:"id"`
	OldLabel string `json:"oldLabel"`
	NewLabel string `json:"newLabel"`
	OldTitle string `json:"oldTitle"`
	NewTitle string `json:"newTitle"`
}

// PendingPath locates pending.json inside a staging dir.
func PendingPath(dir string) string { return filepath.Join(dir, PendingName) }

// PendingExists reports whether storageDir's staging area carries the
// apply marker — the boot hook's cheap check before taking the lease.
func PendingExists(storageDir string) bool {
	_, err := os.Stat(PendingPath(Dir(storageDir)))
	return err == nil
}

// ReadPending loads and validates pending.json. A missing file is
// (nil, nil); a malformed one is an error — the caller decides whether
// an unreadable marker may be discarded.
func ReadPending(storageDir string) (*PendingMarker, error) {
	data, err := os.ReadFile(PendingPath(Dir(storageDir)))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var m PendingMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("pending.json is not valid JSON: %w", err)
	}
	if m.State != PendingStaged && m.State != PendingApplying {
		return nil, fmt.Errorf("pending.json has unknown state %q", m.State)
	}
	return &m, nil
}

// WritePending atomically replaces pending.json (temp + fsync + rename).
func WritePending(dir string, m *PendingMarker) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeFileAtomic(PendingPath(dir), data, 0o600)
}

// ResultPath locates restore-result.json inside the live storage root.
func ResultPath(storageDir string) string {
	return filepath.Join(storageDir, "restore-result.json")
}

// ReadResult loads restore-result.json; absent is (nil, nil).
func ReadResult(storageDir string) (*ResultRecord, error) {
	data, err := os.ReadFile(ResultPath(storageDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var r ResultRecord
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("restore-result.json is not valid JSON: %w", err)
	}
	return &r, nil
}

// WriteResult atomically writes restore-result.json into the storage
// root, creating the root when the rollback had to rebuild it.
func WriteResult(storageDir string, r *ResultRecord) error {
	if err := os.MkdirAll(storageDir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writeFileAtomic(ResultPath(storageDir), data, 0o600)
}

// RemoveResult deletes restore-result.json; absent is not an error.
func RemoveResult(storageDir string) error {
	err := os.Remove(ResultPath(storageDir))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// PreRestoreDirName names the sibling directory the live storage root is
// renamed into before the staged tree takes its place.
func PreRestoreDirName(storageDir string, t time.Time) string {
	return filepath.Clean(storageDir) + ".pre-restore-" + t.UTC().Format("20060102T150405Z")
}

// PreviousConfigName is the saved copy of the pre-restore config that
// travels inside the pre-restore directory.
const PreviousConfigName = "restore-previous-config.json"

// MergeConfig builds the post-restore config document: the archive's
// config.json with storage.dir and the whole server object replaced by
// the target's current values. Documents are handled as raw JSON so
// every other key survives byte-for-byte.
func MergeConfig(archiveJSON, targetJSON []byte, storageDir string) ([]byte, error) {
	var arc, tgt map[string]json.RawMessage
	if err := json.Unmarshal(archiveJSON, &arc); err != nil {
		return nil, fmt.Errorf("archive config.json is not valid JSON: %w", err)
	}
	if len(targetJSON) > 0 {
		if err := json.Unmarshal(targetJSON, &tgt); err != nil {
			return nil, fmt.Errorf("current config.json is not valid JSON: %w", err)
		}
	}
	// storage.dir is always the target's resolved directory — the archive
	// cannot relocate this install's storage.
	storage := map[string]json.RawMessage{}
	if tgt != nil {
		if raw, ok := tgt["storage"]; ok {
			var s map[string]json.RawMessage
			if err := json.Unmarshal(raw, &s); err == nil {
				for k, v := range s {
					if k != "dir" {
						storage[k] = v
					}
				}
			}
		}
	}
	dirJSON, _ := json.Marshal(storageDir)
	storage["dir"] = dirJSON
	storageRaw, _ := json.Marshal(storage)
	arc["storage"] = storageRaw
	// server.* is entirely the target's: keep its object when present,
	// drop the archive's when the target has none (absent means defaults
	// on both sides).
	if raw, ok := tgt["server"]; ok {
		arc["server"] = raw
	} else {
		delete(arc, "server")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(arc); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// writeFileAtomic is the shared temp+fsync+rename writer for the small
// state documents this package owns.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
