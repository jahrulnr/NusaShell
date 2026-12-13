package repository

import (
	"context"
	"errors"
	"io"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrRoomGone reports a snapshot request for a conversation the store no
// longer holds.
var ErrRoomGone = errors.New("conversation does not exist")

// ErrBackupUnitGone reports a snapshot request for a unit that vanished
// between Units and Snapshot — a deleted room, a deleted file. The caller
// skips it.
var ErrBackupUnitGone = errors.New("backup unit no longer exists")

// BackupUnit is a set of entries that must be snapshotted together: one
// room, one database, or one plain file tree.
type BackupUnit struct {
	ID       string // opaque, stable within one Units call
	Label    string // human text for progress, e.g. "conversation c_AB12", "nusashell.db", "uploads"
	Category valueobject.BackupCategory
	Size     int64 // bytes the unit holds now, an estimate for progress and preflight
}

// BackupUnitInfo is what snapshotting a unit learned.
type BackupUnitInfo struct {
	HasOwnerPassword bool // true only for the application database unit whose snapshot holds an owner row
}

// BackupSelection is the category set a backup covers. Whole is true
// only for a full backup (all six categories): the application database
// nusashell.db rides under the settings category and ONLY then. A
// partial selection never copies a whole multi-domain database; its
// DB-backed parts export as domain documents instead. The source derives
// whether credential-bearing export fields carry values from
// credentials ∈ Categories itself.
type BackupSelection struct {
	Categories []valueobject.BackupCategory
	Whole      bool
}

// BackupSource turns a category selection into consistent, streamable
// units. The use case lists units, then snapshots them one at a time; it
// never sees a storage path.
type BackupSource interface {
	// Units lists what a backup of sel holds.
	Units(ctx context.Context, sel BackupSelection) ([]BackupUnit, error)
	// Snapshot materializes one unit consistently and calls add once per
	// entry (category, zip entry name, content), then removes every
	// working copy before returning. add is archive.Add. A unit that
	// vanished since Units returns ErrBackupUnitGone; the caller skips
	// it.
	Snapshot(ctx context.Context, u BackupUnit, add func(category valueobject.BackupCategory, name string, r io.Reader) error) (BackupUnitInfo, error)
	// MigrationNumber is the live application database's schema version
	// (PRAGMA user_version), read on its own connection.
	MigrationNumber(ctx context.Context) (int, error)
}

// RoomSnapshotter copies conversation rooms out of the live store for a
// backup: the use case lists ids, then snapshots one room at a time. The
// store holds its own lock while copying, so each snapshot is a state the
// store itself would load; the caller zips the result after the lock is
// released.
type RoomSnapshotter interface {
	// RoomIDs answers the ids of the rooms the store currently holds.
	RoomIDs(ctx context.Context) ([]string, error)
	// SnapshotRoom copies one room's files into dstDir as a state the
	// store itself would load: meta.json, sealed segments, active.jsonl,
	// completions.json, pending-selection.json, tool-output/. It holds
	// the store lock only while it copies, never while the caller later
	// zips. ErrRoomGone when the room is gone.
	SnapshotRoom(ctx context.Context, id, dstDir string) error
}
