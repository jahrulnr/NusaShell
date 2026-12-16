package valueobject

import (
	"fmt"
	"strings"
	"time"
)

// BackupCategory names one selectable part of a backup archive: the
// settings documents and stores, the conversation rooms, memories,
// uploads, credentials and sessions, and logs and recordings.
type BackupCategory string

const (
	// BackupSettings is config.json and the settings stores under
	// storage.dir (providers, agents, projects, automations, MCP servers,
	// channel settings).
	BackupSettings BackupCategory = "settings"
	// BackupChats is the conversations/ room directories.
	BackupChats BackupCategory = "chats"
	// BackupMemory is the memories domain of nusashell.db.
	BackupMemory BackupCategory = "memory"
	// BackupUploads is the uploads/ attachment store.
	BackupUploads BackupCategory = "uploads"
	// BackupCredentials is secrets.db, secrets.key, whatsapp.db, and
	// browser/ — every API key and session the install holds.
	BackupCredentials BackupCategory = "credentials"
	// BackupLogs is logs/ and recordings/.
	BackupLogs BackupCategory = "logs"
)

// AllBackupCategories lists every category in manifest order.
var AllBackupCategories = []BackupCategory{
	BackupSettings,
	BackupChats,
	BackupMemory,
	BackupUploads,
	BackupCredentials,
	BackupLogs,
}

// ParseBackupCategory validates a stored or input category.
func ParseBackupCategory(s string) (BackupCategory, bool) {
	switch c := BackupCategory(s); c {
	case BackupSettings, BackupChats, BackupMemory, BackupUploads, BackupCredentials, BackupLogs:
		return c, true
	}
	return "", false
}

// BackupFile is one payload file in the archive: its zip entry name, the
// category it belongs to, and the integrity facts restore verifies.
type BackupFile struct {
	Name     string         `json:"name"`     // zip entry name, slash-separated
	Category BackupCategory `json:"category"` //
	Size     int64          `json:"size"`
	SHA256   string         `json:"sha256"` // lowercase hex
}

// BackupManifest is the archive's manifest.json: what the backup holds
// and the facts restore needs before it touches the install. The owner
// password's hash is never copied here — HasOwnerPassword only records
// that the snapshotted nusashell.db has its owner row.
type BackupManifest struct {
	AppVersion       string           `json:"appVersion"`
	MigrationNumber  int              `json:"migrationNumber"`
	CreatedAt        time.Time        `json:"createdAt"`
	Categories       []BackupCategory `json:"categories"`
	Files            []BackupFile     `json:"files"`
	RunningThreads   []string         `json:"runningThreads"`   // conversation ids running or queued at snapshot time
	HasOwnerPassword bool             `json:"hasOwnerPassword"` // true when the snapshotted nusashell.db has its owner row; the hash is never copied here
}

// Validate checks the manifest's own consistency: known unique categories,
// and every file carrying a known category, a valid unique entry name, a
// sha256 digest, and a non-negative size.
func (m BackupManifest) Validate() error {
	seenCat := make(map[BackupCategory]bool, len(m.Categories))
	for _, c := range m.Categories {
		if _, ok := ParseBackupCategory(string(c)); !ok {
			return fmt.Errorf("backup manifest: unknown category %q", c)
		}
		if seenCat[c] {
			return fmt.Errorf("backup manifest: category %q listed twice", c)
		}
		seenCat[c] = true
	}
	seenName := make(map[string]bool, len(m.Files))
	for _, f := range m.Files {
		if _, ok := ParseBackupCategory(string(f.Category)); !ok {
			return fmt.Errorf("backup manifest: file %q has unknown category %q", f.Name, f.Category)
		}
		if !ValidBackupEntryName(f.Name) {
			return fmt.Errorf("backup manifest: file name %q is not a relative slash-separated path", f.Name)
		}
		if seenName[f.Name] {
			return fmt.Errorf("backup manifest: file %q listed twice", f.Name)
		}
		seenName[f.Name] = true
		if f.Size < 0 {
			return fmt.Errorf("backup manifest: file %q has negative size", f.Name)
		}
		if err := checkDigest(f.SHA256); err != nil {
			return fmt.Errorf("backup manifest: file %q: %w", f.Name, err)
		}
	}
	return nil
}

// ValidBackupEntryName reports whether name is a safe relative zip entry
// path: slash-separated segments, none empty, "." or "..", no leading
// slash, no backslash. The archive writer refuses anything else before a
// byte is written, and the manifest applies the same rule.
func ValidBackupEntryName(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return false
	}
	for seg := range strings.SplitSeq(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// ThreadRef names one conversation room for backup and restore reports:
// its id, the title the owner sees, and its @handle label.
type ThreadRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Label string `json:"label,omitempty"`
}

// BusyThread is a conversation with work in flight when a backup's
// prepare phase ran: a turn executing or input waiting in its queue.
// The manifest records their ids so restore can say which threads were
// mid-work at snapshot time.
type BusyThread struct {
	ConversationID string `json:"conversationId"`
	Title          string `json:"title"`
	Running        bool   `json:"running"`
	Queued         bool   `json:"queued"`
}
