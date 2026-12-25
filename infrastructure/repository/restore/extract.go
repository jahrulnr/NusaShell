package reporestore

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ArchiveSource is the narrow read surface staging needs from an opened
// backup archive — satisfied by repobackup.ArchiveReader.
type ArchiveSource interface {
	Entries() []valueobject.BackupFile
	Open(name string) (io.ReadCloser, error)
	HasEntry(name string) bool
}

// storagePrefix is the archive path root whose tree becomes the new
// storage root. Top-level documents (config.json, manifest.json,
// domains/) never land in root/.
const storagePrefix = "storage/"

// ConfigName is the staging file holding the archive's config document.
const ConfigName = "config.json"

// StagingRootName is the extracted storage tree inside the staging dir.
const StagingRootName = "root"

// ExtendName is the extend mode's staged tree: <staging>/extend holds
// the archive's storage/** paths verbatim (the storage/ component is
// kept so item paths map one-to-one onto the live root).
const ExtendName = "extend"

// storageRoots maps each backup category to the storage/-relative roots
// its payload files may live under — the layout repobackup.Source
// writes. memory has none: it only ever exists as domains/memories.json.
var storageRoots = map[valueobject.BackupCategory][]string{
	valueobject.BackupSettings:    {"providers", "agents", "nusashell.db"},
	valueobject.BackupChats:       {"conversations"},
	valueobject.BackupMemory:      {},
	valueobject.BackupUploads:     {"uploads", "picks"},
	valueobject.BackupCredentials: {"secrets.db", "secrets.key", "whatsapp.db", "browser"},
	valueobject.BackupLogs:        {"logs"},
}

// retiredRoots are storage roots released archives still carry whose
// feature is gone. Their entries are skipped, never staged and never a
// reason to refuse the archive.
var retiredRoots = map[string]bool{"recordings": true}

// retiredArchiveEntry reports whether a storage archive entry belongs to a
// root that is no longer restored.
func retiredArchiveEntry(name string) bool {
	if !strings.HasPrefix(name, storagePrefix) {
		return false
	}
	rel := strings.TrimPrefix(name, storagePrefix)
	root, _, _ := strings.Cut(rel, "/")
	return retiredRoots[root]
}

// extendRoots is the flat set of storage/-relative directory roots any
// category's payload may live under — the same roots the journal
// validates its paths against. Single-file roots (nusashell.db,
// secrets.db, secrets.key, whatsapp.db) are exact matches handled
// separately, never directory roots.
var extendRoots = func() map[string]bool {
	m := map[string]bool{}
	for _, roots := range storageRoots {
		for _, root := range roots {
			if !storageFileRoots[root] {
				m[root] = true
			}
		}
	}
	return m
}()

// storageFileRoots are the storage/-relative roots that name single
// files — exact matches only, never directories. Everything else under
// storageRoots is a directory root whose descendants are payload files.
var storageFileRoots = map[string]bool{
	"nusashell.db": true,
	"secrets.db":   true,
	"secrets.key":  true,
	"whatsapp.db":  true,
}

// storagePayloadSingles are the single-file storage roots restored as
// file payload rather than merge input: the WhatsApp session store
// lands verbatim. The databases and the key are merge inputs instead.
var storagePayloadSingles = map[string]bool{
	"whatsapp.db": true,
}

// extendStorageFiles and extendStorageDirs are storageRoots split by
// shape, indexed by root name for canonical ownership lookups.
var extendStorageFiles, extendStorageDirs = func() (map[string]valueobject.BackupCategory, map[string]valueobject.BackupCategory) {
	files := map[string]valueobject.BackupCategory{}
	dirs := map[string]valueobject.BackupCategory{}
	for cat, roots := range storageRoots {
		for _, root := range roots {
			if storageFileRoots[root] {
				files[root] = cat
			} else {
				dirs[root] = cat
			}
		}
	}
	return files, dirs
}()

// extendTopDocs are the archive-root documents — never under storage/ —
// and their owning categories. Every one is merge input, never payload.
var extendTopDocs = func() map[string]valueobject.BackupCategory {
	m := map[string]valueobject.BackupCategory{
		ConfigName:                            valueobject.BackupSettings,
		"domains/" + domainDocProjects:        valueobject.BackupSettings,
		"domains/" + domainDocAutomations:     valueobject.BackupSettings,
		"domains/" + domainDocMCPServers:      valueobject.BackupSettings,
		"domains/" + domainDocChannelSettings: valueobject.BackupSettings,
		"domains/" + domainDocMemories:        valueobject.BackupMemory,
	}
	return m
}()

// ExtendSelection is the owner's extend choice set: the categories the
// archive contributes, plus the explicit opt-in that lets the archive's
// owner password be carried into the working database.
type ExtendSelection struct {
	Categories           map[valueobject.BackupCategory]bool
	RestoreOwnerPassword bool
}

// extendClass is one archive entry name's canonical extend
// classification: the category that owns the name, whether the entry
// lands as live payload (extend/storage) or merge input (extend/input),
// and whether the name is one the archive format defines at all.
func extendClass(name string) (owner valueobject.BackupCategory, payload bool, known bool) {
	if cat, ok := extendTopDocs[name]; ok {
		return cat, false, true
	}
	if !strings.HasPrefix(name, storagePrefix) {
		return "", false, false
	}
	rel := strings.TrimPrefix(name, storagePrefix)
	if cat, ok := extendStorageFiles[rel]; ok {
		return cat, storagePayloadSingles[rel], true
	}
	seg, _, _ := strings.Cut(rel, "/")
	if cat, ok := extendStorageDirs[seg]; ok {
		return cat, true, true
	}
	return "", false, false
}

// extendWants reports whether the selection stages this entry. Payload
// files follow their owner category; the input documents follow theirs;
// the application database is special — memory and the owner-password
// opt-in need it even when settings itself is not selected, and it is
// never staged for file-only selections without the opt-in.
func extendWants(name string, sel ExtendSelection) bool {
	switch name {
	case "storage/nusashell.db":
		return sel.Categories[valueobject.BackupSettings] ||
			sel.Categories[valueobject.BackupMemory] || sel.RestoreOwnerPassword
	case "config.json",
		"domains/" + domainDocProjects, "domains/" + domainDocAutomations,
		"domains/" + domainDocMCPServers, "domains/" + domainDocChannelSettings:
		return sel.Categories[valueobject.BackupSettings]
	case "domains/" + domainDocMemories:
		return sel.Categories[valueobject.BackupMemory]
	case "storage/secrets.db", "storage/secrets.key":
		return sel.Categories[valueobject.BackupCredentials]
	}
	owner, _, known := extendClass(name)
	return known && sel.Categories[owner]
}

// extendTagCouldOwn reports whether tag is a category that could
// canonically own this kind of entry: storage/ entries need a storage
// root (memory has none, so a memory tag on a storage path is a void
// claim), and archive-root documents need a document owner. A void
// claim neither stages nor refuses on its own.
func extendTagCouldOwn(name string, tag valueobject.BackupCategory) bool {
	if strings.HasPrefix(name, storagePrefix) {
		return len(storageRoots[tag]) > 0
	}
	if _, isDoc := extendTopDocs[name]; !isDoc {
		return false
	}
	return tag == valueobject.BackupSettings || tag == valueobject.BackupMemory
}

// extendRoute is the staging decision for one manifest entry: the
// destination relative to <staging>/extend ("storage/…" payload keeps
// the archive name verbatim, "input/…" preserves it under input/), or
// staged=false when the selection ignores it. Canonical ownership
// decides what is wanted; a manifest tag that contradicts it fails
// closed whenever the content is wanted or a selected category's live
// claim covers the entry kind — unselected entries are ignored.
func extendRoute(f valueobject.BackupFile, sel ExtendSelection) (dest string, staged bool, err error) {
	if retiredArchiveEntry(f.Name) {
		return "", false, nil
	}
	owner, payload, known := extendClass(f.Name)
	if !known {
		if sel.Categories[f.Category] {
			return "", false, fmt.Errorf("archive entry %q has no extend destination", f.Name)
		}
		return "", false, nil
	}
	mistag := f.Category != owner
	wanted := extendWants(f.Name, sel)
	liveClaim := sel.Categories[f.Category] && extendTagCouldOwn(f.Name, f.Category)
	if mistag && (wanted || liveClaim) {
		return "", false, fmt.Errorf("archive entry %q is tagged %q but belongs to %q", f.Name, f.Category, owner)
	}
	if !wanted {
		return "", false, nil
	}
	if payload {
		return f.Name, true, nil
	}
	return "input/" + f.Name, true, nil
}

// ExtendEntries is the routing half of extend staging, shared with the
// confirm totals: it returns the manifest entries the selection will
// stage, in manifest order, after the same ownership validation
// StageArchiveCategories applies before writing a byte.
func ExtendEntries(entries []valueobject.BackupFile, sel ExtendSelection) ([]valueobject.BackupFile, error) {
	var out []valueobject.BackupFile
	for _, f := range entries {
		_, staged, err := extendRoute(f, sel)
		if err != nil {
			return nil, err
		}
		if staged {
			out = append(out, f)
		}
	}
	return out, nil
}

// ReplaceEntries is the replace-mode routing half shared with confirm
// totals: it returns exactly the storage entries StageArchive reports through
// onFile, excluding retired roots, in manifest order.
func ReplaceEntries(entries []valueobject.BackupFile) []valueobject.BackupFile {
	out := make([]valueobject.BackupFile, 0, len(entries))
	for _, f := range entries {
		if strings.HasPrefix(f.Name, storagePrefix) && !retiredArchiveEntry(f.Name) {
			out = append(out, f)
		}
	}
	return out
}

// StageArchive extracts every storage/** entry of the archive into
// <stagingDir>/root and the archive's config.json into
// <stagingDir>/config.json. Each file is re-hashed against the manifest
// while it streams to disk, and every target path is proven to stay
// under root/ before a byte is written. onFile fires after each
// successfully written storage file.
func StageArchive(archive ArchiveSource, stagingDir string, fs drepo.RestoreFS, onFile func(valueobject.BackupFile)) error {
	root := filepath.Join(stagingDir, StagingRootName)
	if err := fs.MkdirAll(root, 0o700); err != nil {
		return err
	}
	var total int64
	for _, want := range ReplaceEntries(archive.Entries()) {
		rel := strings.TrimPrefix(want.Name, storagePrefix)
		target, err := stageTarget(root, rel)
		if err != nil {
			return err
		}
		rc, err := archive.Open(want.Name)
		if err != nil {
			return err
		}
		err = writeStaged(fs, target, rc, want)
		rc.Close()
		if err != nil {
			return err
		}
		total += want.Size
		if onFile != nil {
			onFile(want)
		}
	}
	if archive.HasEntry("config.json") {
		data, err := readEntryAll(archive, "config.json")
		if err != nil {
			return err
		}
		if err := fs.WriteFileAtomic(filepath.Join(stagingDir, ConfigName), data); err != nil {
			return err
		}
	}
	return nil
}

// StageArchiveCategories is the extend mode's extraction: the entries
// ExtendEntries selects land under <stagingDir>/extend — file payload
// keeps its storage/-relative path under extend/storage, merge inputs
// (domain documents, config.json, the application database, the secret
// stores) keep their archive-relative path under extend/input. The
// extend/storage directory is created even when the selection stages
// nothing, so the apply always finds its tree. Every routed entry is
// re-hashed against the manifest while it streams, and every target
// path is proven to stay under extend/ before a byte is written.
func StageArchiveCategories(archive ArchiveSource, stagingDir string, sel ExtendSelection, fs drepo.RestoreFS, onFile func(valueobject.BackupFile)) error {
	extendDir := filepath.Join(stagingDir, ExtendName)
	if err := fs.MkdirAll(filepath.Join(extendDir, "storage"), 0o700); err != nil {
		return err
	}
	entries, err := ExtendEntries(archive.Entries(), sel)
	if err != nil {
		return err
	}
	for _, want := range entries {
		dest, _, err := extendRoute(want, sel)
		if err != nil {
			return err
		}
		target, err := stageTarget(extendDir, dest)
		if err != nil {
			return err
		}
		rc, err := archive.Open(want.Name)
		if err != nil {
			return err
		}
		err = writeStaged(fs, target, rc, want)
		rc.Close()
		if err != nil {
			return err
		}
		if onFile != nil {
			onFile(want)
		}
	}
	return nil
}

// stageTarget resolves rel inside root and refuses anything that would
// escape it — the manifest names were validated at intake, and this is
// the second, write-side proof.
func stageTarget(root, rel string) (string, error) {
	if rel == "" || !filepath.IsLocal(rel) || strings.ContainsRune(rel, '\\') {
		return "", fmt.Errorf("archive entry %q is not a safe relative path", rel)
	}
	target := filepath.Join(root, filepath.FromSlash(rel))
	cleanRoot := filepath.Clean(root)
	if target != cleanRoot && !strings.HasPrefix(target, cleanRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("archive entry %q escapes the staging root", rel)
	}
	return target, nil
}

// writeStaged streams one archive entry to target, hashing as it goes,
// and verifies size and SHA-256 against the manifest entry.
func writeStaged(fs drepo.RestoreFS, target string, rc io.ReadCloser, want valueobject.BackupFile) error {
	w, err := fs.Create(target)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), rc)
	cerr := w.Close()
	if err != nil {
		return fmt.Errorf("extract %s: %w", want.Name, err)
	}
	if cerr != nil {
		return fmt.Errorf("extract %s: %w", want.Name, cerr)
	}
	if n != want.Size {
		return fmt.Errorf("extract %s: size mismatch: got %d, manifest says %d", want.Name, n, want.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want.SHA256 {
		return fmt.Errorf("extract %s: checksum mismatch", want.Name)
	}
	return nil
}

// readEntryAll slurps one archive entry — used only for the small
// config.json document, never for storage files.
func readEntryAll(archive ArchiveSource, name string) ([]byte, error) {
	rc, err := archive.Open(name)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}
