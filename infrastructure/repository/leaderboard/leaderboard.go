// Package leaderboard stores the benchmark cache as one JSON document —
// {"arena": <snapshot>} — written atomically through a temp file and
// rename. The file's path is the caller's choice; this package owns only
// its encoding and write discipline.
package leaderboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// cacheDocument is the on-disk shape: one subsection per benchmark
// source. Keys the decoder does not know — a source this build dropped —
// are ignored on read and absent again on the next save.
type cacheDocument struct {
	Arena valueobject.SourceSnapshot `json:"arena"`
}

type Store struct {
	path string
	mu   sync.Mutex
}

func New(path string) (drepo.Leaderboard, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	return &Store{path: abs}, nil
}

func (s *Store) Load(ctx context.Context) (valueobject.SourceSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return valueobject.SourceSnapshot{}, err
	}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return valueobject.SourceSnapshot{}, nil
	}
	if err != nil {
		return valueobject.SourceSnapshot{}, err
	}
	var doc cacheDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return valueobject.SourceSnapshot{}, fmt.Errorf("leaderboard cache %s: %w", s.path, err)
	}
	return doc.Arena, nil
}

// Save rewrites the whole document with the given snapshot, atomically.
func (s *Store) Save(ctx context.Context, snap valueobject.SourceSnapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(cacheDocument{Arena: snap})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".leaderboard-*")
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
	// The cache is already in place. Syncing its folder only hardens the
	// rename, and Windows cannot sync a folder at all.
	if dir, err := os.Open(filepath.Dir(s.path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}
