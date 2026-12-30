package repoconversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// sideIndexFile maps lead id → side room id for one role. It is storage's
// reverse index for a value the room record itself stores in the other
// direction (side → lead); keeping it beside the rooms turns every lookup
// into one file read instead of a scan of every room. One file per side
// role: a lead may hold a live room of each.
func sideIndexFile(role enum.RoomRole) string {
	return "." + role.String() + "s.json"
}

type sideIndexRecord struct {
	Rooms map[string]string `json:"rooms"`
}

// sideParentOf answers the lead a record's mark of role points at, "" when
// the record carries no such mark.
func sideParentOf(m metaRecord, role enum.RoomRole) string {
	switch role {
	case enum.RoomSidekick:
		return m.SidekickOf
	case enum.RoomCritic:
		return m.CriticOf
	}
	return ""
}

// SideRoom reads the indexed side room of one role for a lead. A stale
// entry is not a side room: the room it names is gone, detached, or no
// longer points back at this lead under this role, so the index forgets
// it before answering false.
func (r *ConversationRepository) SideRoom(ctx context.Context, leadID string, role enum.RoomRole) (drepo.ConversationInfo, bool, error) {
	if err := validID(leadID); err != nil {
		return drepo.ConversationInfo{}, false, err
	}
	if !role.WorksForLead() {
		return drepo.ConversationInfo{}, false, apperror.New(400, "not a fusion side role", fmt.Errorf("side room lookup: role %q works for no lead", role))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return drepo.ConversationInfo{}, false, err
	}
	defer unlock()

	index, err := r.readSideIndexLocked(role)
	if err != nil {
		return drepo.ConversationInfo{}, false, err
	}
	sideID := index[leadID]
	if sideID == "" {
		return drepo.ConversationInfo{}, false, nil
	}
	meta, err := r.readMetaUnvalidated(sideID)
	marks := meta.marks()
	if err != nil || marks.Role() != role || marks.Parent() != leadID || meta.SideDetachedAt != nil {
		if err != nil && apperror.As(err).StatusCode() != apperror.StatusNotFound {
			return drepo.ConversationInfo{}, false, err
		}
		delete(index, leadID)
		if werr := r.writeSideIndexLocked(role, index); werr != nil {
			return drepo.ConversationInfo{}, false, werr
		}
		return drepo.ConversationInfo{}, false, nil
	}
	return infoForMeta(meta), true, nil
}

// DetachSide marks one live side room as detached without touching its
// history or tool output. The first timestamp is authoritative: a repeated
// detach of the same room only completes index retirement and never moves
// the deadline. The meta write lands before the index write; a lookup also
// treats a marked indexed room as stale, so a crash between the two cannot
// make the detached room live again.
func (r *ConversationRepository) DetachSide(ctx context.Context, id, leadID string, role enum.RoomRole, at time.Time) error {
	if err := validID(id); err != nil {
		return err
	}
	if err := validID(leadID); err != nil {
		return err
	}
	if at.IsZero() {
		return apperror.New(400, role.String()+" detach time is required", nil)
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
	marks := meta.marks()
	if marks.Role() != role || marks.Parent() != leadID {
		return apperror.New(409, "thread is not this lead's "+role.String(), fmt.Errorf("side detach: room %s has lead %q under %q, not %q", id, marks.Parent(), marks.Role(), leadID))
	}
	if meta.SideDetachedAt == nil {
		detached := at.UTC()
		meta.SideDetachedAt = &detached
		if err := r.writeMeta(id, meta); err != nil {
			return err
		}
	}
	index, err := r.readSideIndexLocked(role)
	if err != nil {
		return err
	}
	if index[leadID] == id {
		delete(index, leadID)
		return r.writeSideIndexLocked(role, index)
	}
	return nil
}

// readSideIndexLocked reads the reverse index for role, rebuilding it once
// when an existing store has none yet. Callers hold both locks.
func (r *ConversationRepository) readSideIndexLocked(role enum.RoomRole) (map[string]string, error) {
	path := filepath.Join(r.path, sideIndexFile(role))
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		index, err := r.rebuildSideIndexLocked(role)
		if err != nil {
			return nil, err
		}
		return index, r.writeSideIndexLocked(role, index)
	}
	if err != nil {
		return nil, err
	}
	var doc sideIndexRecord
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("side index corrupt: %w", err)
	}
	if doc.Rooms == nil {
		doc.Rooms = map[string]string{}
	}
	return doc.Rooms, nil
}

// rebuildSideIndexLocked derives the first index from the room records.
// A corrupt room cannot answer the backwards pointer, so it contributes none;
// its own read still reports the corruption when someone opens that room.
// Duplicate legacy sightings keep the first directory order record — new
// duplicates are refused at Save, so this choice only shapes pre-index data.
func (r *ConversationRepository) rebuildSideIndexLocked(role enum.RoomRole) (map[string]string, error) {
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
		marks := meta.marks()
		if err != nil || marks.Role() != role || meta.SideDetachedAt != nil {
			continue
		}
		lead := marks.Parent()
		if lead == "" {
			continue
		}
		if _, exists := index[lead]; !exists {
			index[lead] = meta.ID
		}
	}
	return index, nil
}

func (r *ConversationRepository) writeSideIndexLocked(role enum.RoomRole, index map[string]string) error {
	raw, err := json.Marshal(sideIndexRecord{Rooms: index})
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(r.path, sideIndexFile(role)), raw, 0o600)
}

// claimSideLocked records roomID as leadID's side room of role, refusing a
// second live room of that role for the same lead. It runs before the room
// meta write: a failed write can leave a harmless stale claim (the
// validating lookup drops it), while the reverse order could hide a live
// side room from every lookup.
func (r *ConversationRepository) claimSideLocked(roomID string, role enum.RoomRole, leadID, previousLeadID string) error {
	index, err := r.readSideIndexLocked(role)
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
			return r.writeSideIndexLocked(role, index)
		}
		return nil
	}
	if existing := index[leadID]; existing != "" && existing != roomID {
		existingMeta, readErr := r.readMetaUnvalidated(existing)
		existingMarks := existingMeta.marks()
		stale := readErr != nil || existingMarks.Role() != role || existingMarks.Parent() != leadID || existingMeta.SideDetachedAt != nil
		if !stale {
			return apperror.New(409, "this lead already has a "+role.String()+" thread",
				fmt.Errorf("side index: lead %s already maps to room %s; refusing %s", leadID, existing, roomID))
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
		return r.writeSideIndexLocked(role, index)
	}
	return nil
}

// forgetSideLocked drops every index edge touching a deleted room across
// all side roles: the key when the room was a lead, and the value when it
// was a side room.
func (r *ConversationRepository) forgetSideLocked(roomID string) error {
	for _, role := range enum.SideRoles() {
		index, err := r.readSideIndexLocked(role)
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
			continue
		}
		if err := r.writeSideIndexLocked(role, index); err != nil {
			return err
		}
	}
	return nil
}
