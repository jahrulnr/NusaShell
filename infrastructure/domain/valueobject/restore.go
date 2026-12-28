package valueobject

import "time"

// Restore marker states — pending.json's lifecycle. "staged" means the
// archive is extracted and waiting for the restart; "applying" means the
// boot-time swap began and a crash must roll back, never resume.
const (
	RestoreMarkerStaged   = "staged"
	RestoreMarkerApplying = "applying"
)

// Restore modes the marker can carry.
const (
	RestoreModeReplace = "replace"
	RestoreModeExtend  = "extend"
)

// RestoreMarker is the pending.json document: everything the boot-time
// apply needs, and nothing secret — no password, no hash, no token.
type RestoreMarker struct {
	State                string           `json:"state"`
	Mode                 string           `json:"mode"`
	Categories           []BackupCategory `json:"categories"`
	RestoreOwnerPassword bool             `json:"restoreOwnerPassword"`
	SourceName           string           `json:"sourceName"`
	CreatedAt            time.Time        `json:"createdAt"`
	Manifest             RestoreManifest  `json:"manifest"`
	PreRestoreDir        string           `json:"preRestoreDir"`
	StartedAt            string           `json:"startedAt"`
	// OldMoved records that THIS apply's rename-old succeeded — the
	// pre-restore dir is provably our own copy of the old root. Rollback
	// may delete the live root only when it is set; without it both
	// directories may be the only copies and nothing may be removed.
	OldMoved bool `json:"oldMoved"`
	// Renames is the extend mode's room-naming decision, computed at
	// confirm time against the then-current rooms — only the rooms
	// whose label or title actually changes are listed.
	Renames []RoomRename `json:"renames,omitempty"`
	// ConfigWritePending records — before the overwrite runs — that
	// this apply will replace the live config document, so a crash or
	// rollback restores the staging copy of the previous bytes (or
	// removes the written file when ConfigExisted is false). The
	// destination is always ApplyDeps.ConfigPath; the marker never
	// carries a path.
	ConfigWritePending bool `json:"configWritePending,omitempty"`
	ConfigExisted      bool `json:"configExisted,omitempty"`
}

// RestoreManifest is the archive facts the result record echoes.
type RestoreManifest struct {
	AppVersion      string `json:"appVersion"`
	MigrationNumber int    `json:"migrationNumber"`
	Files           int    `json:"files"`
}

// Result record states.
const (
	RestoreSucceeded = "succeeded"
	RestoreFailed    = "failed"
)

// RestoreResult is restore-result.json, written into the live storage
// root after an apply — success or rollback — so the owner can see what
// the last restore did.
type RestoreResult struct {
	State          string           `json:"state"`
	At             time.Time        `json:"at"`
	Mode           string           `json:"mode"`
	Categories     []BackupCategory `json:"categories"`
	Files          int              `json:"files"`
	Threads        RestoreThreads   `json:"threads"`
	Login          string           `json:"login"` // kept|restored|none
	PreRestorePath string           `json:"preRestorePath"`
	Error          string           `json:"error"`
	RolledBack     bool             `json:"rolledBack"`
	// Extend-mode detail: the rooms the apply overwrote, the naming
	// decisions it applied, how many staged items landed per category,
	// and the storage-relative item names skipped because they would
	// have landed outside the storage root (an externally configured
	// browser profile dir). All empty for a replace apply.
	Overwritten []ThreadRef        `json:"overwritten,omitempty"`
	Renames     []RoomRenameRecord `json:"renames,omitempty"`
	Counts      map[string]int     `json:"counts,omitempty"`
	Skipped     []string           `json:"skipped,omitempty"`
}

// RestoreThreads counts rooms before and after the swap.
type RestoreThreads struct {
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

// Journal operations.
const (
	// RestoreJournalDisplace moved a live item into the pre-restore dir.
	RestoreJournalDisplace = "displace"
	// RestoreJournalPlace moved a staged item into the live root.
	RestoreJournalPlace = "place"
)

// RestoreJournalOp is one journal.jsonl line. Rel is storage-root-relative
// ("conversations/c_x", "nusashell.db"), never staging-relative. Staged
// is the place op's source path relative to <staging>/extend —
// "storage/conversations/c_x" for an ordinary payload item,
// "storage/logs" for the whole logs tree that lands under
// logs/restored-<ts>, or an exact "work/…" path for a merged database
// the preparation phase produced. Undo renames the live path back to
// exactly this staged path, so the journal must record where the bytes
// actually came from.
type RestoreJournalOp struct {
	Op     string `json:"op"`
	Rel    string `json:"rel"`
	Staged string `json:"staged,omitempty"`
}

// RestoreSelection is the owner's extend choice set: the categories the
// archive contributes, plus the explicit opt-in that lets the archive's
// owner password be carried into the working database.
type RestoreSelection struct {
	Categories           map[BackupCategory]bool
	RestoreOwnerPassword bool
}

// RestoreWork is the preparation result: the private working files a
// later publication step may install, reported relative to
// <staging>/extend. An empty path means that output is unchanged and
// must not be published. Counts carries MergeDomains' per-domain
// totals; Login is "kept" or "restored" when the owner-password opt-in
// ran, and empty when no login decision was made — file-only selections
// and ordinary merges keep the target clone's own owner row untouched.
type RestoreWork struct {
	AppDB      string
	SecretsDB  string
	SecretsKey string
	Counts     map[string]int
	Login      string
}

// RestoreLogin is who can sign in to a restore's install: whether an
// owner password is set, its hash and provenance, and every stored
// session row.
type RestoreLogin struct {
	HasOwner     bool
	PasswordHash string
	Generated    bool
	Sessions     []Session
}

// PreviousConfigName is the saved copy of the pre-restore config that
// travels inside the pre-restore directory.
const PreviousConfigName = "restore-previous-config.json"
