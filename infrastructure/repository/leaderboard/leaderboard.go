// Package leaderboard stores the benchmark cache as one JSON document —
// a map of source to snapshot — written atomically through a temp file
// and rename. The file's path is the caller's choice; this package owns
// only its encoding and write discipline.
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

func (s *Store) Load(ctx context.Context) (drepo.BenchmarkCache, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.load()
}

// Save merges the one source into the stored document and rewrites it
// whole, atomically. The mutex serializes the read-modify-write: two
// sources saving concurrently must not lose each other's snapshot.
func (s *Store) Save(ctx context.Context, source valueobject.BenchmarkSource, snap valueobject.SourceSnapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cache, err := s.load()
	if err != nil {
		return err
	}
	cache[source] = snap
	raw, err := json.Marshal(cache)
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
	dir, err := os.Open(filepath.Dir(s.path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// load is Load without the context check — Save already holds the lock
// and checked ctx.
func (s *Store) load() (drepo.BenchmarkCache, error) {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return drepo.BenchmarkCache{}, nil
	}
	if err != nil {
		return nil, err
	}
	cache := drepo.BenchmarkCache{}
	if err := json.Unmarshal(raw, &cache); err != nil {
		return nil, fmt.Errorf("leaderboard cache %s: %w", s.path, err)
	}
	if cache == nil {
		cache = drepo.BenchmarkCache{}
	}
	return cache, nil
}
