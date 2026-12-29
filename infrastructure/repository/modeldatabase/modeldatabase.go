// Package modeldatabase stores the public model database snapshot as one
// JSON document — the valueobject itself — written atomically through a
// temp file and rename. The file's path is the caller's choice; this
// package owns only its encoding and write discipline.
package modeldatabase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

type Store struct {
	path string
	mu   sync.Mutex
}

// New returns the store for <dir>/model-database.json.
func New(dir string) (*Store, error) {
	abs, err := filepath.Abs(filepath.Join(dir, "model-database.json"))
	if err != nil {
		return nil, err
	}
	return &Store{path: abs}, nil
}

func (s *Store) Load(ctx context.Context) (valueobject.ModelDatabase, error) {
	if err := ctx.Err(); err != nil {
		return valueobject.ModelDatabase{}, err
	}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return valueobject.ModelDatabase{}, nil
	}
	if err != nil {
		return valueobject.ModelDatabase{}, err
	}
	var db valueobject.ModelDatabase
	if err := json.Unmarshal(raw, &db); err != nil {
		return valueobject.ModelDatabase{}, fmt.Errorf("model database %s: %w", s.path, err)
	}
	return db, nil
}

// Save rewrites the snapshot, atomically.
func (s *Store) Save(ctx context.Context, db valueobject.ModelDatabase) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(db)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".model-database-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(raw)
	if serr := tmp.Sync(); werr == nil {
		werr = serr
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), s.path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return werr
	}
	if dir, err := os.Open(filepath.Dir(s.path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}
