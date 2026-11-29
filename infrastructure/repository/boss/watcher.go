package repoboss

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
)

// Watchers keeps NusaBoss's watchers as one JSON document, replaced
// atomically on every save.
type Watchers struct {
	path string
	mu   sync.Mutex
}

// NewWatchers stores the watchers at path; the folder is made on the first
// save.
func NewWatchers(path string) *Watchers { return &Watchers{path: path} }

var _ drepo.WatcherRepository = (*Watchers)(nil)

type watcherRecord struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Check       string        `json:"check"`
	Target      string        `json:"target"`
	Every       time.Duration `json:"every"`
	FireOn      string        `json:"fireOn"`
	Pattern     string        `json:"pattern,omitempty"`
	Wake        string        `json:"wake"`
	Note        string        `json:"note,omitempty"`
	Enabled     bool          `json:"enabled"`
	Status      string        `json:"status,omitempty"`
	Detail      string        `json:"detail,omitempty"`
	Digest      string        `json:"digest,omitempty"`
	LastRunAt   time.Time     `json:"lastRunAt,omitzero"`
	FiringSince time.Time     `json:"firingSince,omitzero"`
	CreatedAt   time.Time     `json:"createdAt"`
	UpdatedAt   time.Time     `json:"updatedAt"`
}

// List reads every watcher; a missing file is none. A record that no longer
// builds a valid watcher fails the read rather than vanishing. Legacy command
// records are migrated in memory and the migrated collection is persisted on
// every load, so a failed write is retried on the next start. If that write
// fails, the safe in-memory records are still returned with the error.
func (s *Watchers) List(context.Context) ([]*aggregate.Watcher, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var recs []watcherRecord
	if err := json.Unmarshal(raw, &recs); err != nil {
		return nil, fmt.Errorf("read %s: %w", s.path, err)
	}
	out := make([]*aggregate.Watcher, 0, len(recs))
	migrate := false
	for _, r := range recs {
		w, err := aggregate.NewWatcher(r.ID, r.Name, enum.WatchCheck(r.Check), r.Target, r.CreatedAt)
		if err == nil {
			err = w.SetEvery(r.Every)
		}
		if err == nil {
			err = w.SetFire(enum.WatchFire(r.FireOn), r.Pattern)
		}
		if err == nil {
			err = w.SetWake(enum.WatchWake(r.Wake))
		}
		if err == nil {
			err = w.SetNote(r.Note)
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: watcher %q: %w", s.path, r.Name, err)
		}
		w.RestoreWatcherState(r.Enabled, enum.WatchStatus(r.Status), r.Detail, r.Digest, r.LastRunAt, r.FiringSince, r.CreatedAt, r.UpdatedAt)
		out = append(out, w)
		migrate = migrate || r.Check == string(enum.WatchCommand)
	}
	if migrate {
		if err := s.saveLocked(out); err != nil {
			return out, fmt.Errorf("migrate %s: %w", s.path, err)
		}
	}
	return out, nil
}

// Save replaces the collection.
func (s *Watchers) Save(_ context.Context, all []*aggregate.Watcher) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(all)
}

func (s *Watchers) saveLocked(all []*aggregate.Watcher) error {
	recs := make([]watcherRecord, 0, len(all))
	for _, w := range all {
		recs = append(recs, watcherRecord{ID: w.ID(), Name: w.Name(), Check: string(w.Check()), Target: w.Target(),
			Every: w.Every(), FireOn: string(w.FireOn()), Pattern: w.Pattern(), Wake: string(w.Wake()), Note: w.Note(),
			Enabled: w.Enabled(), Status: string(w.Status()), Detail: w.Detail(), Digest: w.Digest(),
			LastRunAt: w.LastRunAt(), FiringSince: w.FiringSince(), CreatedAt: w.CreatedAt(), UpdatedAt: w.UpdatedAt()})
	}
	raw, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path, raw)
}
