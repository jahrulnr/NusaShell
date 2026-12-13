package repobackup

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ArchiveError is a typed archive validation failure. Code is a stable
// machine-readable name the restore intake reports to the owner; Detail
// carries the readable explanation.
type ArchiveError struct {
	Code   string
	Detail string
}

func (e *ArchiveError) Error() string { return e.Code + ": " + e.Detail }

// Archive problem codes — the intake's Problem.Code vocabulary.
const (
	CodeManifestMissing  = "manifest_missing"
	CodeManifestInvalid  = "manifest_invalid"
	CodeEntryUnlisted    = "entry_unlisted"
	CodeEntryMissing     = "entry_missing"
	CodeChecksumMismatch = "checksum_mismatch"
	CodeSizeMismatch     = "size_mismatch"
	CodeNameInvalid      = "name_invalid"
)

// ArchiveReader is a validated plain backup zip open for inspection:
// the parsed manifest plus random access to the entries it lists.
type ArchiveReader struct {
	zr       *zip.ReadCloser
	manifest valueobject.BackupManifest
	files    map[string]*zip.File // every zip entry by name
	listed   map[string]bool      // names the manifest lists
}

// OpenArchive opens the zip at path, reads manifest.json, and runs
// Manifest.Validate plus the entry-name rules (zip-slip, absolute paths,
// backslashes, duplicates). Content checks are Verify's job.
func OpenArchive(path string) (*ArchiveReader, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, &ArchiveError{CodeManifestMissing, "not a zip archive: " + err.Error()}
	}
	r := &ArchiveReader{zr: zr, files: map[string]*zip.File{}, listed: map[string]bool{}}
	fail := func(err error) (*ArchiveReader, error) {
		zr.Close()
		return nil, err
	}
	var manifestRaw []byte
	for _, f := range zr.File {
		name := f.Name
		if name != manifestEntry {
			if !valueobject.ValidBackupEntryName(name) {
				return fail(&ArchiveError{CodeNameInvalid, fmt.Sprintf("entry name %q is not a safe relative path", name)})
			}
		}
		if _, dup := r.files[name]; dup {
			return fail(&ArchiveError{CodeNameInvalid, fmt.Sprintf("entry name %q appears twice", name)})
		}
		r.files[name] = f
		if name == manifestEntry {
			rc, err := f.Open()
			if err != nil {
				return fail(&ArchiveError{CodeManifestInvalid, "cannot read manifest.json: " + err.Error()})
			}
			manifestRaw, err = io.ReadAll(io.LimitReader(rc, 1<<20))
			rc.Close()
			if err != nil {
				return fail(&ArchiveError{CodeManifestInvalid, "cannot read manifest.json: " + err.Error()})
			}
		}
	}
	if manifestRaw == nil {
		return fail(&ArchiveError{CodeManifestMissing, "archive has no manifest.json"})
	}
	if err := json.Unmarshal(manifestRaw, &r.manifest); err != nil {
		return fail(&ArchiveError{CodeManifestInvalid, "manifest.json is not valid JSON: " + err.Error()})
	}
	if err := r.manifest.Validate(); err != nil {
		return fail(&ArchiveError{CodeManifestInvalid, err.Error()})
	}
	for _, f := range r.manifest.Files {
		r.listed[f.Name] = true
	}
	return r, nil
}

// Manifest returns the archive's parsed and validated manifest.
func (r *ArchiveReader) Manifest() valueobject.BackupManifest { return r.manifest }

// Open returns a reader for one manifest-listed entry. Names the manifest
// does not list — including manifest.json itself — are refused.
func (r *ArchiveReader) Open(name string) (io.ReadCloser, error) {
	if !r.listed[name] {
		return nil, &ArchiveError{CodeEntryUnlisted, fmt.Sprintf("%q is not listed in the manifest", name)}
	}
	f, ok := r.files[name]
	if !ok {
		return nil, &ArchiveError{CodeEntryMissing, fmt.Sprintf("manifest lists %q but the archive does not contain it", name)}
	}
	return f.Open()
}

// Verify streams every manifest-listed entry and checks its decompressed
// size and SHA-256 against the manifest, and that every other zip entry
// is listed. An entry's decompressed bytes are read at most its manifest
// size + 1, so a lying entry cannot expand without bound.
func (r *ArchiveReader) Verify() error {
	for name := range r.files {
		if name != manifestEntry && !r.listed[name] {
			return &ArchiveError{CodeEntryUnlisted, fmt.Sprintf("archive entry %q is not listed in the manifest", name)}
		}
	}
	for _, want := range r.manifest.Files {
		if _, ok := r.files[want.Name]; !ok {
			return &ArchiveError{CodeEntryMissing, fmt.Sprintf("manifest lists %q but the archive does not contain it", want.Name)}
		}
	}
	for _, want := range r.manifest.Files {
		if err := r.verifyEntry(want); err != nil {
			return err
		}
	}
	return nil
}

func (r *ArchiveReader) verifyEntry(want valueobject.BackupFile) error {
	rc, err := r.Open(want.Name)
	if err != nil {
		return err
	}
	defer rc.Close()
	h := sha256.New()
	// Read at most Size+1 decompressed bytes: one past the declared size
	// proves the entry is larger than the manifest claims.
	n, err := io.CopyN(h, rc, want.Size+1)
	if err != nil && err != io.EOF {
		return &ArchiveError{CodeChecksumMismatch, fmt.Sprintf("entry %q cannot be read: %v", want.Name, err)}
	}
	if n > want.Size {
		return &ArchiveError{CodeSizeMismatch, fmt.Sprintf("entry %q decompresses to more than its manifest size %d", want.Name, want.Size)}
	}
	if n != want.Size {
		return &ArchiveError{CodeSizeMismatch, fmt.Sprintf("entry %q has %d bytes, manifest says %d", want.Name, n, want.Size)}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want.SHA256 {
		return &ArchiveError{CodeChecksumMismatch, fmt.Sprintf("entry %q sha256 is %s, manifest says %s", want.Name, got, want.SHA256)}
	}
	return nil
}

// Close releases the archive.
func (r *ArchiveReader) Close() error { return r.zr.Close() }

// CopyEntry streams one manifest-listed entry to dst — the intake's way to
// pull a single file (config.json, a staged database copy) out of the
// validated archive without extracting the whole tree.
func (r *ArchiveReader) CopyEntry(name string, dst io.Writer) error {
	rc, err := r.Open(name)
	if err != nil {
		return err
	}
	defer rc.Close()
	_, err = io.Copy(dst, rc)
	return err
}

// ReadEntry returns one manifest-listed entry's full contents. Entries a
// restore preview legitimately reads are small documents; the size cap
// keeps a mislabeled huge file from being buffered.
func (r *ArchiveReader) ReadEntry(name string, limit int64) ([]byte, error) {
	rc, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, limit))
}

// HasEntry reports whether the manifest lists name.
func (r *ArchiveReader) HasEntry(name string) bool { return r.listed[name] }

// Entries returns the manifest's file list in manifest order.
func (r *ArchiveReader) Entries() []valueobject.BackupFile { return r.manifest.Files }
