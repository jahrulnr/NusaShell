package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// sidekickIndexFile maps lead id → sidekick room id. It is storage's reverse
// index for a value the room record itself stores in the other direction
// (sidekick → lead); keeping it beside the rooms turns every lookup into one
// file read instead of a scan of every room.
const sidekickIndexFile = ".sidekicks.json"

type sidekickIndexRecord struct {
	Rooms map[string]string `json:"rooms"`
}

// Sidekick reads the indexed sidekick of one lead. A stale entry is not a
// sidekick: the room it names is gone or no longer points back at this lead,
// so the index forgets it before answering false.
func (r *ConversationRepository) Sidekick(ctx context.Context, leadID string) (drepo.ConversationInfo, bool, error) {
	if err := validID(leadID); err != nil {
		return drepo.ConversationInfo{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return drepo.ConversationInfo{}, false, err
	}
	defer unlock()

	index, err := r.readSidekickIndexLocked()
	if err != nil {
		return drepo.ConversationInfo{}, false, err
	}
	sideID := index[leadID]
	if sideID == "" {
		return drepo.ConversationInfo{}, false, nil
	}
	meta, err := r.readMetaUnvalidated(sideID)
	if err != nil || meta.SidekickOf != leadID || meta.SidekickDetachedAt != nil {
		if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return drepo.ConversationInfo{}, false, err
		}
		delete(index, leadID)
		if werr := r.writeSidekickIndexLocked(index); werr != nil {
			return drepo.ConversationInfo{}, false, werr
		}
		return drepo.ConversationInfo{}, false, nil
	}
	return infoForMeta(meta), true, nil
}

// DetachSidekick marks one live sidekick as detached without touching its
// history or tool output. The first timestamp is authoritative: a repeated
// detach of the same room only completes index retirement and never moves
// the deadline. The meta write lands before the index write; a lookup also
// treats a marked indexed room as stale, so a crash between the two cannot
// make the detached room live again.
func (r *ConversationRepository) DetachSidekick(ctx context.Context, id, leadID string, at time.Time) error {
	if err := validID(id); err != nil {
		return err
	}
	if err := validID(leadID); err != nil {
		return err
	}
	if at.IsZero() {
		return apperror.New(400, "sidekick detach time is required", nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	meta, err := r.readMeta(id)
	if err != nil {
		return err
	}
	if meta.SidekickOf != leadID {
		return apperror.New(409, "thread is not this lead's sidekick", fmt.Errorf("sidekick detach: room %s has lead %q, not %q", id, meta.SidekickOf, leadID))
	}
	if meta.SidekickDetachedAt == nil {
		detached := at.UTC()
		meta.SidekickDetachedAt = &detached
		if err := r.writeMeta(id, meta); err != nil {
			return err
		}
	}
	index, err := r.readSidekickIndexLocked()
	if err != nil {
		return err
	}
	if index[leadID] == id {
		delete(index, leadID)
		return r.writeSidekickIndexLocked(index)
	}
	return nil
}

// readSidekickIndexLocked reads the reverse index, rebuilding it once when an
// existing store has none yet. Callers hold both locks.
func (r *ConversationRepository) readSidekickIndexLocked() (map[string]string, error) {
	path := filepath.Join(r.path, sidekickIndexFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		index, err := r.rebuildSidekickIndexLocked()
		if err != nil {
			return nil, err
		}
		return index, r.writeSidekickIndexLocked(index)
	}
	if err != nil {
		return nil, err
	}
	var doc sidekickIndexRecord
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("sidekick index corrupt: %w", err)
	}
	if doc.Rooms == nil {
		doc.Rooms = map[string]string{}
	}
	return doc.Rooms, nil
}

// rebuildSidekickIndexLocked derives the first index from the room records.
// A corrupt room cannot answer the backwards pointer, so it contributes none;
// its own read still reports the corruption when someone opens that room.
// Duplicate legacy sightings keep the first directory order record — new
// duplicates are refused at Save, so this choice only shapes pre-index data.
func (r *ConversationRepository) rebuildSidekickIndexLocked() (map[string]string, error) {
	entries, err := os.ReadDir(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	index := map[string]string{}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == stagingRoot {
			continue
		}
		meta, err := r.readMetaUnvalidated(entry.Name())
		if err != nil || meta.SidekickOf == "" || meta.SidekickDetachedAt != nil {
			continue
		}
		if _, exists := index[meta.SidekickOf]; !exists {
			index[meta.SidekickOf] = meta.ID
		}
	}
	return index, nil
}

func (r *ConversationRepository) writeSidekickIndexLocked(index map[string]string) error {
	raw, err := json.Marshal(sidekickIndexRecord{Rooms: index})
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(r.path, sidekickIndexFile), raw, 0o600)
}

// claimSidekickLocked records roomID as leadID's sidekick, refusing a second
// sidekick for the same lead. It runs before the room meta write: a failed
// write can leave a harmless stale claim (the validating lookup drops it),
// while the reverse order could hide a live sidekick from every lookup.
func (r *ConversationRepository) claimSidekickLocked(roomID, leadID, previousLeadID string) error {
	index, err := r.readSidekickIndexLocked()
	if err != nil {
		return err
	}
	dirty := false
	if previousLeadID != "" && previousLeadID != leadID && index[previousLeadID] == roomID {
		delete(index, previousLeadID)
		dirty = true
	}
	if leadID == "" {
		if dirty {
			return r.writeSidekickIndexLocked(index)
		}
		return nil
	}
	if existing := index[leadID]; existing != "" && existing != roomID {
		existingMeta, readErr := r.readMetaUnvalidated(existing)
		stale := readErr != nil || existingMeta.SidekickOf != leadID || existingMeta.SidekickDetachedAt != nil
		if !stale {
			return apperror.New(409, "this lead already has a sidekick thread",
				fmt.Errorf("sidekick index: lead %s already maps to room %s; refusing %s", leadID, existing, roomID))
		}
		if readErr != nil && apperror.As(readErr).StatusCode() != apperror.StatusNotFound {
			return readErr
		}
		delete(index, leadID)
		dirty = true
	}
	if index[leadID] != roomID {
		index[leadID] = roomID
		dirty = true
	}
	if dirty {
		return r.writeSidekickIndexLocked(index)
	}
	return nil
}

// forgetSidekickLocked drops every index edge touching a deleted room: the
// key when the room was a lead, and the value when it was a sidekick.
func (r *ConversationRepository) forgetSidekickLocked(roomID string) error {
	index, err := r.readSidekickIndexLocked()
	if err != nil {
		return err
	}
	dirty := false
	if _, ok := index[roomID]; ok {
		delete(index, roomID)
		dirty = true
	}
	for lead, side := range index {
		if side == roomID {
			delete(index, lead)
			dirty = true
		}
	}
	if !dirty {
		return nil
	}
	return r.writeSidekickIndexLocked(index)
}
