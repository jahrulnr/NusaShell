// Package modeldirectory owns the public model database: the scheduled
// fetch of models.dev into a local snapshot and the lookup a fusion lead's
// side notes read when neither the provider nor the agent declares what a
// model takes in. It coordinates; the resolve rules live in the domain
// value object, the wire shape in the service adapter, and the cache file
// in the repository.
package modeldirectory

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	dservice "github.com/jahrulnr/nusashell/infrastructure/domain/service"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

const (
	// refreshInterval is the daily cadence Run keeps.
	refreshInterval = 24 * time.Hour
	// maxSnapshotAge is how old the snapshot may be before Run refreshes at
	// start.
	maxSnapshotAge = 24 * time.Hour
	// retryInterval is how soon Run tries again after a refresh that stored
	// nothing, until one succeeds.
	retryInterval = 15 * time.Minute
)

// Deps are the use case's outside capabilities.
type Deps struct {
	Store   drepo.ModelDatabase
	Fetcher dservice.ModelDatabaseFetcher
	// Now is the snapshot clock; nil uses time.Now.
	Now func() time.Time
}

type Service struct {
	deps Deps
	now  func() time.Time
	// retry is the wait after a refresh that stored nothing; a field so a
	// test can shorten it.
	retry time.Duration

	mu     sync.Mutex
	db     valueobject.ModelDatabase
	loaded bool
}

func New(deps Deps) *Service {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Service{deps: deps, now: now, retry: retryInterval}
}

// Run refreshes the snapshot when the stored copy is missing, unreadable,
// or older than a day, then keeps it fresh daily. A refresh that stored
// nothing — a failed or empty fetch, a failed save — is retried after
// retryInterval until one succeeds; a fresh stored copy waits until it
// turns maxSnapshotAge old. A failed fetch keeps the last good snapshot.
func (s *Service) Run(ctx context.Context) {
	snap, err := s.deps.Store.Load(ctx)
	stale := err != nil || snap.FetchedAt.IsZero() || s.now().Sub(snap.FetchedAt) > maxSnapshotAge
	var wait time.Duration
	if stale {
		if s.refresh(ctx) {
			wait = refreshInterval
		} else {
			wait = s.retry
		}
	} else {
		// Fresh at start: due when the snapshot turns maxSnapshotAge old.
		wait = maxSnapshotAge - s.now().Sub(snap.FetchedAt)
		if wait > refreshInterval {
			wait = refreshInterval
		}
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.refresh(ctx) {
				t.Reset(refreshInterval)
			} else {
				t.Reset(s.retry)
			}
		}
	}
}

// refresh fetches and stores one snapshot, reporting whether a snapshot was
// stored. The last good copy survives a failed or empty answer.
func (s *Service) refresh(ctx context.Context) bool {
	db, err := s.deps.Fetcher.Fetch(ctx)
	if err != nil {
		slog.Warn("model database: fetch failed, keeping the last copy", "error", err)
		return false
	}
	if len(db.Models) == 0 {
		slog.Warn("model database: fetch answered no models, keeping the last copy")
		return false
	}
	db.FetchedAt = s.now()
	if err := s.deps.Store.Save(ctx, db); err != nil {
		slog.Warn("model database: save failed, keeping the last copy", "error", err)
		return false
	}
	s.mu.Lock()
	s.db = db
	s.loaded = true
	s.mu.Unlock()
	return true
}

// Resolve looks modelID up in the snapshot, loading the stored copy once,
// lazily, so a turn right after a restart already sees it. match is the
// database's spelling without its provider prefix; inputs nil means the
// database does not know the model.
func (s *Service) Resolve(ctx context.Context, modelID string) (match string, inputs []enum.Modality) {
	s.mu.Lock()
	if !s.loaded {
		// The stored copy is read even under a cancelled turn context — it
		// is local state, not the caller's request — and a failed read is
		// retried on the next lookup rather than swallowed for the process
		// lifetime.
		if db, err := s.deps.Store.Load(context.WithoutCancel(ctx)); err != nil {
			slog.Warn("model database: stored copy unreadable", "error", err)
		} else {
			s.db = db
			s.loaded = true
		}
	}
	db := s.db
	s.mu.Unlock()
	match, rec, ok := db.Resolve(modelID)
	if !ok {
		return "", nil
	}
	return match, rec.Inputs
}
