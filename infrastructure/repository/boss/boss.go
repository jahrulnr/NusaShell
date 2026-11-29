// Package repoboss stores NusaBoss's operational state as one JSON document,
// replaced atomically on every save.
package repoboss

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

// Store keeps the state at one path.
type Store struct {
	path string
	mu   sync.Mutex
}

// New stores the state at path; the folder is made on the first save.
func New(path string) *Store { return &Store{path: path} }

var _ drepo.BossStateRepository = (*Store)(nil)

type record struct {
	drepo.BossState
	Deliveries []deliveryRecord `json:"deliveries"`
}

type deliveryRecord struct {
	*drepo.BossDelivery
	Channel string `json:"channel"`
	ChatID  string `json:"chatId"`
	Thread  string `json:"thread,omitempty"`
}

// Load reads the state; a missing file is the empty state.
func (s *Store) Load(context.Context) (drepo.BossState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return drepo.BossState{}, nil
	}
	if err != nil {
		return drepo.BossState{}, err
	}
	var rec record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return drepo.BossState{}, fmt.Errorf("read %s: %w", s.path, err)
	}
	st := rec.BossState
	st.Deliveries = nil
	for _, d := range rec.Deliveries {
		if d.BossDelivery == nil {
			continue
		}
		chat, err := valueobject.NewChatRef(d.Channel, d.ChatID, d.Thread)
		if err != nil {
			// A delivery without a chat cannot be retried or shown.
			continue
		}
		d.Chat = chat
		st.Deliveries = append(st.Deliveries, d.BossDelivery)
	}
	return st, nil
}

// Save replaces the state.
func (s *Store) Save(_ context.Context, st drepo.BossState) error {
	rec := record{BossState: st}
	for _, d := range st.Deliveries {
		if d == nil {
			continue
		}
		rec.Deliveries = append(rec.Deliveries, deliveryRecord{BossDelivery: d,
			Channel: d.Chat.Channel(), ChatID: d.Chat.ChatID(), Thread: d.Chat.Thread()})
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeAtomic(s.path, raw)
}

// writeAtomic replaces the file at path with raw: a crash mid-write leaves
// the previous file. The state and the watchers are both saved this way.
func writeAtomic(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
