package repoupload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrUploadImportConflict reports an existing upload whose stored content
// differs from the imported record under the same deterministic ID.
var ErrUploadImportConflict = errors.New("upload import conflicts with existing target object")

// Import stores an upload under the exact given ID with the exact given
// bytes, sanitizing the file name with the same rules Save applies. The
// declared sha256 must match the data — the migration writer hashes while
// copying, and a mismatch means the source bytes changed mid-run. Identical
// re-import is a no-op; different content under the same ID is a conflict.
func (s *Store) Import(ctx context.Context, id, name, mediaType, sha256sum string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if sha256sum != "" && actual != sha256sum {
		return fmt.Errorf("upload %s: content sha256 does not match the declared digest", id)
	}
	file := filepath.Base(filepath.Clean("/" + strings.ReplaceAll(name, `\`, "/")))
	if file == "/" || file == "." || file == "meta.json" {
		file = "upload"
	}
	m := meta{Name: name, MediaType: mediaType, SHA256: actual, File: file}
	metaRaw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	dir := filepath.Join(s.root, id)
	if existingMeta, err := os.ReadFile(filepath.Join(dir, "meta.json")); err == nil {
		var existing meta
		if err := json.Unmarshal(existingMeta, &existing); err != nil {
			return fmt.Errorf("%w: upload %s metadata unreadable", ErrUploadImportConflict, id)
		}
		existingData, dataErr := os.ReadFile(filepath.Join(dir, existing.File))
		if dataErr != nil {
			return fmt.Errorf("%w: upload %s content unreadable", ErrUploadImportConflict, id)
		}
		if bytes.Equal(existingMeta, metaRaw) && bytes.Equal(existingData, data) {
			return nil
		}
		return fmt.Errorf("%w: upload %s", ErrUploadImportConflict, id)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, file), data, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), metaRaw, 0o600); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// importMetaLimit bounds the metadata document this seam will read; the
// store writes a few hundred bytes, so anything near the cap is corrupt.
const importMetaLimit = 1 << 20

// ResolveImportUpload answers the attachment an imported (id, file)
// reference names in this store — the target side of an import's upload
// reconciliation. The pair must match the stored record exactly: the
// file name meta.json recorded, a content pin, and both the id directory
// and the file itself real non-symlink entries inside the root. Nothing
// from the source path is read; the answered URI is this store's own
// canonical file:// form with the stored pin.
//
// Unlike load, every lookup stays beneath the configured root through
// os.Root: the id directory, meta.json, and the payload must each prove
// a real non-symlink entry before anything is opened, so a tampered store
// cannot make this read reach outside it — and a non-regular meta.json
// is refused before it can stall a read on a pipe.
func (s *Store) ResolveImportUpload(ctx context.Context, id, file string) (valueobject.Attachment, bool, error) {
	if err := ctx.Err(); err != nil {
		return valueobject.Attachment{}, false, err
	}
	if valueobject.ValidID(id) != nil || !strings.HasPrefix(id, "u_") {
		return valueobject.Attachment{}, false, nil
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return valueobject.Attachment{}, false, nil
		}
		return valueobject.Attachment{}, false, err
	}
	defer root.Close()

	info, err := root.Lstat(id)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return valueobject.Attachment{}, false, nil
		}
		return valueobject.Attachment{}, false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return valueobject.Attachment{}, false, nil
	}
	dirRoot, err := root.OpenRoot(id)
	if err != nil {
		return valueobject.Attachment{}, false, err
	}
	defer dirRoot.Close()

	minfo, err := dirRoot.Lstat("meta.json")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return valueobject.Attachment{}, false, nil
		}
		return valueobject.Attachment{}, false, err
	}
	if !minfo.Mode().IsRegular() || minfo.Mode()&os.ModeSymlink != 0 {
		return valueobject.Attachment{}, false, nil
	}
	metaFile, err := dirRoot.Open("meta.json")
	if err != nil {
		return valueobject.Attachment{}, false, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(metaFile, importMetaLimit+1))
	closeErr := metaFile.Close()
	if readErr != nil {
		return valueobject.Attachment{}, false, readErr
	}
	if closeErr != nil {
		return valueobject.Attachment{}, false, closeErr
	}
	if int64(len(raw)) > importMetaLimit {
		return valueobject.Attachment{}, false, fmt.Errorf("upload %s: metadata exceeds %d bytes", id, importMetaLimit)
	}
	m, err := decodeMeta(id, raw)
	if err != nil {
		return valueobject.Attachment{}, false, err
	}
	// The stored file name is a plain basename by construction; anything
	// else is a tampered record, not a resolvable upload.
	if file != m.File || m.SHA256 == "" || m.File == "" || m.File == "meta.json" ||
		strings.ContainsAny(m.File, `/\`) {
		return valueobject.Attachment{}, false, nil
	}
	pinfo, err := dirRoot.Lstat(m.File)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return valueobject.Attachment{}, false, nil
		}
		return valueobject.Attachment{}, false, err
	}
	if !pinfo.Mode().IsRegular() || pinfo.Mode()&os.ModeSymlink != 0 {
		return valueobject.Attachment{}, false, nil
	}
	a, err := s.attachment(filepath.Join(s.root, id), m)
	if err != nil {
		return valueobject.Attachment{}, false, err
	}
	return a, true, nil
}

// ImportDigest digests the stored upload as sha256(meta.json bytes || file
// bytes), so tampering with either half changes the digest.
func (s *Store) ImportDigest(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir := filepath.Join(s.root, id)
	metaRaw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return "", err
	}
	var m meta
	if err := json.Unmarshal(metaRaw, &m); err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(dir, m.File))
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write(metaRaw)
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil)), nil
}
