// Package repobackup implements the storage side of a backup archive:
// the zip writer that records a manifest, the sealed (.nsbak) envelope a
// password protects the archive with, and the SQLite snapshot a live
// database is copied through. It owns formats and mechanics only — which
// files go into an archive and when is the application use case's call.
package repobackup

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// manifestEntry is the one name the archive reserves for itself: a
// payload file may never take it, or the archive would carry two
// manifest.json entries and restore could not tell them apart.
const manifestEntry = "manifest.json"

// Archive writes one backup zip: payload entries through Add, then the
// manifest as the last entry through Finish. After a failed Add the
// archive is unusable — the caller discards dst.
type Archive struct {
	zw    *zip.Writer
	files []valueobject.BackupFile
	seen  map[string]bool
}

// NewArchive returns an archive writing to dst.
func NewArchive(dst io.Writer) *Archive {
	return &Archive{zw: zip.NewWriter(dst), seen: map[string]bool{}}
}

// Add streams r into the zip as entry name under category, hashing it
// while it writes, and records the file for the manifest. The name must
// be a valid relative entry path — anything else is refused before a byte
// is written.
func (a *Archive) Add(category valueobject.BackupCategory, name string, r io.Reader) error {
	if !valueobject.ValidBackupEntryName(name) {
		return fmt.Errorf("backup entry name %q is not a relative slash-separated path", name)
	}
	if name == manifestEntry {
		return fmt.Errorf("backup entry name %q is reserved for the manifest", name)
	}
	if _, ok := valueobject.ParseBackupCategory(string(category)); !ok {
		return fmt.Errorf("unknown backup category %q", category)
	}
	if a.seen[name] {
		return fmt.Errorf("backup entry %q is already in the archive", name)
	}
	method := zip.Deflate
	if storedEntry(name) {
		method = zip.Store
	}
	w, err := a.zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), r)
	if err != nil {
		return err
	}
	a.seen[name] = true
	a.files = append(a.files, valueobject.BackupFile{
		Name: name, Category: category, Size: n, SHA256: hex.EncodeToString(h.Sum(nil)),
	})
	return nil
}

// Finish stamps the recorded files onto meta, validates the manifest,
// writes it as the zip's last entry, closes the zip, and returns the
// manifest. The caller supplies every other field.
func (a *Archive) Finish(meta valueobject.BackupManifest) (valueobject.BackupManifest, error) {
	meta.Files = a.files
	if err := meta.Validate(); err != nil {
		return valueobject.BackupManifest{}, err
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return valueobject.BackupManifest{}, err
	}
	w, err := a.zw.Create(manifestEntry)
	if err != nil {
		return valueobject.BackupManifest{}, err
	}
	if _, err := w.Write(raw); err != nil {
		return valueobject.BackupManifest{}, err
	}
	if err := a.zw.Close(); err != nil {
		return valueobject.BackupManifest{}, err
	}
	return meta, nil
}

// storedEntry reports whether an entry name holds already-compressed
// content, which deflate would only spend time on.
func storedEntry(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".gz", ".png", ".jpg", ".jpeg", ".webp", ".mp4", ".zip":
		return true
	}
	return false
}
