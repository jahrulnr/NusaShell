package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// workerIndexFile maps parent room id → the ephemeral worker rooms it
// spawned, in spawn order. It is storage's reverse index for a value each
// worker record stores in the other direction (worker → parent); keeping
// it beside the rooms turns a parent's worker list into one file read
// instead of a scan of every room.
const workerIndexFile = ".workers.json"

type workerIndexRecord struct {
	Rooms map[string][]string `json:"rooms"`
}

// Workers reads the indexed worker rooms of one parent, dropping entries
// whose room is gone or no longer points back at this parent.
func (r *ConversationRepository) Workers(ctx context.Context, parentID string) ([]drepo.ConversationInfo, error) {
	if err := validID(parentID); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return nil, err
	}
	defer unlock()

	index, err := r.readWorkerIndexLocked()
	if err != nil {
		return nil, err
	}
	ids := index[parentID]
	if len(ids) == 0 {
		return nil, nil
	}
	infos := make([]drepo.ConversationInfo, 0, len(ids))
	kept := ids[:0]
	dirty := false
	for _, id := range ids {
		meta, err := r.readMetaUnvalidated(id)
		if err != nil || meta.WorkerOf != parentID {
			if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
				return nil, err
			}
			dirty = true
			continue
		}
		kept = append(kept, id)
		infos = append(infos, infoForMeta(meta))
	}
	if dirty {
		if len(kept) == 0 {
			delete(index, parentID)
		} else {
			index[parentID] = kept
		}
		if err := r.writeWorkerIndexLocked(index); err != nil {
			return nil, err
		}
	}
	return infos, nil
}

// readWorkerIndexLocked reads the reverse index, rebuilding it once when an
// existing store has none yet. Callers hold both locks.
func (r *ConversationRepository) readWorkerIndexLocked() (map[string][]string, error) {
	path := filepath.Join(r.path, workerIndexFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		index, err := r.rebuildWorkerIndexLocked()
		if err != nil {
			return nil, err
		}
		return index, r.writeWorkerIndexLocked(index)
	}
	if err != nil {
		return nil, err
	}
	var doc workerIndexRecord
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("worker index corrupt: %w", err)
	}
	if doc.Rooms == nil {
		doc.Rooms = map[string][]string{}
	}
	return doc.Rooms, nil
}

// rebuildWorkerIndexLocked derives the first index from the room records.
// A corrupt room cannot answer the backwards pointer, so it contributes
// none; its own read still reports the corruption when someone opens it.
func (r *ConversationRepository) rebuildWorkerIndexLocked() (map[string][]string, error) {
	entries, err := os.ReadDir(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string][]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	index := map[string][]string{}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == stagingRoot {
			continue
		}
		meta, err := r.readMetaUnvalidated(entry.Name())
		if err != nil || meta.WorkerOf == "" {
			continue
		}
		if !slices.Contains(index[meta.WorkerOf], meta.ID) {
			index[meta.WorkerOf] = append(index[meta.WorkerOf], meta.ID)
		}
	}
	return index, nil
}

func (r *ConversationRepository) writeWorkerIndexLocked(index map[string][]string) error {
	raw, err := json.Marshal(workerIndexRecord{Rooms: index})
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(r.path, workerIndexFile), raw, 0o600)
}

// claimWorkerLocked records roomID under its parent's worker list. A
// worker's parent never changes, so the claim only ever appends — and a
// re-save of the same room is a no-op. It runs before the room meta write,
// like claimSidekickLocked: a failed write can leave a harmless stale
// entry the validating lookup drops.
func (r *ConversationRepository) claimWorkerLocked(roomID, parentID string) error {
	if parentID == "" {
		return nil
	}
	index, err := r.readWorkerIndexLocked()
	if err != nil {
		return err
	}
	if slices.Contains(index[parentID], roomID) {
		return nil
	}
	index[parentID] = append(index[parentID], roomID)
	return r.writeWorkerIndexLocked(index)
}

// forgetWorkerLocked drops every index edge touching a deleted room: the
// worker id out of its parent's list, and the parent key when it empties.
func (r *ConversationRepository) forgetWorkerLocked(roomID string) error {
	index, err := r.readWorkerIndexLocked()
	if err != nil {
		return err
	}
	dirty := false
	for parent, ids := range index {
		kept := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == roomID })
		if len(kept) == len(ids) {
			continue
		}
		dirty = true
		if len(kept) == 0 {
			delete(index, parent)
		} else {
			index[parent] = kept
		}
	}
	if dirty {
		return r.writeWorkerIndexLocked(index)
	}
	return nil
}
