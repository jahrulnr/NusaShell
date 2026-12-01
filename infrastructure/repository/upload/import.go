package repoupload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
