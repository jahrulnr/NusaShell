// Package repoupload stores owner uploads as files: <root>/<id>/<name>
// plus <root>/<id>/meta.json holding the name, media type and sha256.
package repoupload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

type Store struct{ root string }

var _ drepo.Uploads = (*Store)(nil)

func New(root string) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	return &Store{root: abs}, nil
}

type meta struct {
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	SHA256    string `json:"sha256"`
	File      string `json:"file"`
}

func (s *Store) Save(ctx context.Context, name, mediaType string, data []byte) (string, valueobject.Attachment, error) {
	if err := ctx.Err(); err != nil {
		return "", valueobject.Attachment{}, err
	}
	id, err := valueobject.NewID("u", "")
	if err != nil {
		return "", valueobject.Attachment{}, err
	}
	dir := filepath.Join(s.root, id.String())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", valueobject.Attachment{}, err
	}
	// The stored name is a plain base name; anything path-shaped is cut.
	file := filepath.Base(filepath.Clean("/" + strings.ReplaceAll(name, `\`, "/")))
	if file == "/" || file == "." || file == "meta.json" {
		file = "upload"
	}
	sum := sha256.Sum256(data)
	m := meta{Name: name, MediaType: mediaType, SHA256: hex.EncodeToString(sum[:]), File: file}
	if err := os.WriteFile(filepath.Join(dir, file), data, 0o600); err != nil {
		return "", valueobject.Attachment{}, err
	}
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), raw, 0o600); err != nil {
		return "", valueobject.Attachment{}, err
	}
	a, err := s.attachment(dir, m)
	return id.String(), a, err
}

// load reads one upload's meta — the record every read path shares.
func (s *Store) load(ctx context.Context, id string) (string, meta, error) {
	if err := ctx.Err(); err != nil {
		return "", meta{}, err
	}
	if valueobject.ValidID(id) != nil || !strings.HasPrefix(id, "u_") {
		return "", meta{}, apperror.NewNotFoundError("upload "+id, nil)
	}
	dir := filepath.Join(s.root, id)
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", meta{}, apperror.NewNotFoundError("upload "+id, err)
	}
	if err != nil {
		return "", meta{}, err
	}
	m, err := decodeMeta(id, raw)
	if err != nil {
		return "", meta{}, err
	}
	return dir, m, nil
}

// decodeMeta is the one meta.json decode the store's read paths share.
func decodeMeta(id string, raw []byte) (meta, error) {
	var m meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return meta{}, fmt.Errorf("upload %s: %w", id, err)
	}
	return m, nil
}

func (s *Store) Get(ctx context.Context, id string) (valueobject.Attachment, error) {
	dir, m, err := s.load(ctx, id)
	if err != nil {
		return valueobject.Attachment{}, err
	}
	return s.attachment(dir, m)
}

// StoredRef maps a stored attachment URI back to the upload it names.
// attachment() writes file://<root>/<id>/<file>, so the id is the first
// segment under the root and the file name must be the one meta.json
// recorded — a URI that only shares the directory is not this upload's
// attachment. ok=true only when the upload still passes the same
// verified read the preview endpoint serves — the confined opens and
// the payload digest against the stored pin — so a missing, linked, or
// tampered payload restores as gone. A missing upload answers ok=false,
// not an error: the queue's draft restore reports it in missing rather
// than failing the list.
func (s *Store) StoredRef(ctx context.Context, uri string) (drepo.StoredRef, bool, error) {
	if err := ctx.Err(); err != nil {
		return drepo.StoredRef{}, false, err
	}
	path, ok := strings.CutPrefix(uri, "file://")
	if !ok {
		return drepo.StoredRef{}, false, nil
	}
	rel, err := filepath.Rel(s.root, filepath.Clean(path))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return drepo.StoredRef{}, false, nil
	}
	id, _, _ := strings.Cut(rel, string(filepath.Separator))
	if valueobject.ValidID(id) != nil || !strings.HasPrefix(id, "u_") {
		return drepo.StoredRef{}, false, nil
	}
	data, m, err := s.readStoredUpload(ctx, id, nil, "upload")
	if err != nil {
		if apperror.As(err).StatusCode() == apperror.StatusNotFound {
			return drepo.StoredRef{}, false, nil
		}
		return drepo.StoredRef{}, false, err
	}
	if filepath.Base(filepath.Clean(path)) != m.File {
		return drepo.StoredRef{}, false, nil
	}
	return drepo.StoredRef{ID: id, Name: m.Name, MediaType: m.MediaType, Size: int64(len(data))}, true, nil
}

// Read returns an upload's stored bytes and media type.
func (s *Store) Read(ctx context.Context, id string) ([]byte, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if valueobject.ValidID(id) != nil || !strings.HasPrefix(id, "u_") {
		return nil, "", apperror.NewNotFoundError("upload "+id, nil)
	}
	dir, m, err := s.load(ctx, id)
	if err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(filepath.Join(dir, m.File))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", apperror.NewNotFoundError("upload "+id, err)
		}
		return nil, "", err
	}
	return data, m.MediaType, nil
}

func (s *Store) attachment(dir string, m meta) (valueobject.Attachment, error) {
	a, err := valueobject.NewAttachment("file://"+filepath.Join(dir, m.File), m.MediaType)
	if err != nil {
		return a, err
	}
	a.SetName(m.Name)
	a.SetSHA256(m.SHA256)
	return a, nil
}

// Delete removes one upload and everything stored under its id. A valid id that
// no longer exists is already the requested state and answers nil, so cleanup
// stays idempotent; an id that is not an upload id is a 404.
//
// The id is the whole address on purpose: this store is not room-scoped, and it
// does not need to be. Every id is minted here and handed to exactly one caller,
// which either stores the attachment on its message or takes its own copy back
// after a refusal — so a caller only ever holds ids this store gave it, and the
// one bulk path is Purge, which runs once the rooms that referenced the files
// are gone. What such an id must never be is caller-shaped: the id check keeps
// Delete inside the root, which is why a room id, a path, or an absolute path
// answers not-found instead of naming a directory to remove.
func (s *Store) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if valueobject.ValidID(id) != nil || !strings.HasPrefix(id, "u_") {
		return apperror.NewNotFoundError("upload "+id, nil)
	}
	err := os.RemoveAll(filepath.Join(s.root, id))
	if err != nil {
		return err
	}
	return nil
}

// Purge removes every stored upload and leaves an empty root.
func (s *Store) Purge(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.RemoveAll(s.root); err != nil {
		return err
	}
	return os.MkdirAll(s.root, 0o700)
}
