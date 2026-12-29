// Package repohook stores the owner's lifecycle hooks: one JSON document,
// <storage>/hooks.json, read whole and written atomically with the owner's
// text exactly as sent (ADR-0023 §1).
package repohook

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// FileCap bounds the hooks file: a document past it runs nothing and says so.
const FileCap = 1 << 20

// Store is the owner's hooks.json in the storage root.
type Store struct{ path string }

// New opens the hooks file under storageDir.
func New(storageDir string) *Store {
	return &Store{path: filepath.Join(storageDir, "hooks.json")}
}

var _ drepo.Hooks = (*Store)(nil)

// Path is where the file lives — the path Settings shows the owner.
func (s *Store) Path() string { return s.path }

// Load reads and parses the file. A missing file is an empty set with no
// problem.
func (s *Store) Load(ctx context.Context) (drepo.HooksFile, error) {
	if err := ctx.Err(); err != nil {
		return drepo.HooksFile{}, err
	}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		file := s.Parse("")
		file.Path = s.path
		return file, nil
	}
	if err != nil {
		return drepo.HooksFile{}, err
	}
	file := s.Parse(string(raw))
	file.Path = s.path
	file.Exists = true
	file.Revision = revisionOf(raw)
	if len(raw) > FileCap {
		file.Set = s.Parse("").Set
		file.Ignored = nil
		file.Text = ""
		file.Problem = &drepo.HookProblem{Message: fmt.Sprintf("the hooks file is larger than %d KiB", FileCap>>10)}
	}
	return file, nil
}

// Save writes text exactly as sent, refusing a stale revision and text that
// runs no hook.
func (s *Store) Save(ctx context.Context, text, revision string) (drepo.HooksFile, error) {
	if err := ctx.Err(); err != nil {
		return drepo.HooksFile{}, err
	}
	current, err := s.Load(ctx)
	if err != nil {
		return drepo.HooksFile{}, err
	}
	if current.Revision != revision {
		return drepo.HooksFile{}, drepo.ErrHooksChanged
	}
	parsed := s.Parse(text)
	if len(text) > FileCap {
		parsed.Problem = &drepo.HookProblem{Message: fmt.Sprintf("the hooks file is larger than %d KiB", FileCap>>10)}
	}
	if parsed.Problem != nil {
		return parsed, drepo.ErrHooksInvalid
	}
	if err := writeAtomic(s.path, []byte(text)); err != nil {
		return drepo.HooksFile{}, err
	}
	parsed.Path = s.path
	parsed.Exists = true
	parsed.Text = text
	parsed.Revision = revisionOf([]byte(text))
	return parsed, nil
}

// Parse parses text without touching storage.
func (s *Store) Parse(text string) drepo.HooksFile {
	set, ignored, problem := ParseHooks(text)
	return drepo.HooksFile{Path: s.path, Text: text, Set: set, Ignored: ignored, Problem: problem}
}

// writeAtomic replaces the file through a temp file in the same folder: a
// crash leaves either the old text or the new one, never half of each. The
// file is the owner's, readable only by them.
func writeAtomic(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".hooks-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	err = tmp.Chmod(0o600)
	if err == nil {
		_, err = tmp.Write(raw)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

func revisionOf(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
