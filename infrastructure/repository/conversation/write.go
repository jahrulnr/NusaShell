package repoconversation

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
)

// Save upserts meta.json — creates the conversation directory on first write
// and preserves record-level fields (counters, CreatedAt) on update.
//
// A room's handle is decided here, under the store lock that writes the
// record: a new room with no label is given the first animal no other room
// holds, and a label another room holds is refused (409). Allocating in the
// caller let two rooms created at the same moment read the same set of used
// labels before either had written its own and pick the same handle.
func (r *ConversationRepository) Save(ctx context.Context, conv *aggregate.Conversation) error {
	if err := validID(conv.ID()); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()

	// A room whose clear was interrupted is parked: put it back before the
	// directory is created, or an empty directory would take the name and the
	// old history would look like debris.
	if err := r.recoverRoom(conv.ID()); err != nil {
		return err
	}
	dir := r.convDir(conv.ID())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	m := metaFor(conv)
	// Preserve record-level fields on update.
	prev, prevErr := r.readMeta(conv.ID())
	fresh := prevErr != nil
	switch {
	case prevErr == nil:
		m.CreatedAt = prev.CreatedAt
		// Preparation is storage lifecycle state: AppendMessage clears it in
		// the same write as the first handoff, and no later aggregate save may
		// resurrect it. A still-prepared record likewise keeps the mark even
		// when the saving aggregate was built before the reservation.
		m.SidePrepared = prev.SidePrepared
		m.MessageCount = prev.MessageCount
		m.ActiveCount = prev.ActiveCount
		m.SealedSegments = prev.SealedSegments
		m.Generation = prev.Generation
	case apperror.As(prevErr).StatusCode() == apperror.StatusNotFound:
		m.CreatedAt = time.Now()
	default:
		return prevErr
	}
	// A detach mark is storage-owned terminal state: no aggregate save may
	// erase it, and a marked room never re-enters the live reverse index.
	// The live paths cannot load such a room, so reaching this is already
	// exceptional; preserving the mark is the safe write.
	detached := prev.SideDetachedAt
	if detached != nil {
		m.SideDetachedAt = detached
	}
	// The incarnation identity is minted once and preserved: a fresh room
	// gets one here, and a record predating the field heals on its next
	// save — before that, RoomGeneration mints it on first ask.
	if m.Generation == "" {
		if m.Generation, err = mintGeneration(); err != nil {
			return err
		}
	}
	if err := r.assignLabel(conv, &m, fresh, prev); err != nil {
		return err
	}
	if detached == nil {
		marks := conv.Marks()
		if role := marks.Role(); role.WorksForLead() {
			previousLead := ""
			if prevErr == nil {
				previousLead = sideParentOf(prev, role)
			}
			if err := r.claimSideLocked(conv.ID(), role, marks.Parent(), previousLead); err != nil {
				return err
			}
		}
	}
	return r.writeMeta(conv.ID(), m)
}

// SaveOutcome rewrites the stored terminal, failure, interruption,
// continuation chain, and completion hold of an existing room — the turn's
// outcome state, nothing else.
func (r *ConversationRepository) SaveOutcome(ctx context.Context, conv *aggregate.Conversation) error {
	if err := validID(conv.ID()); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return err
	}
	defer unlock()
	m, err := r.readMeta(conv.ID())
	if err != nil {
		return err
	}
	outcome := metaFor(conv)
	m.Terminal, m.Failure, m.Interruption, m.ContinueChain = outcome.Terminal, outcome.Failure, outcome.Interruption, outcome.ContinueChain
	m.CompletionHold = outcome.CompletionHold
	return r.writeMeta(conv.ID(), m)
}

// assignLabel gives a fresh room its handle or refuses one another room owns.
// Callers hold r.mu and the store lock, so the set read here cannot change
// before the record that claims a label is written.
func (r *ConversationRepository) assignLabel(conv *aggregate.Conversation, m *metaRecord, fresh bool, prev metaRecord) error {
	if m.Label == "" {
		if !fresh {
			return nil // the owner cleared the handle; an update keeps it cleared
		}
		used, err := r.labelsInUseLocked("")
		if err != nil {
			return err
		}
		labels := make(map[string]bool, len(used))
		for label := range used {
			labels[label] = true
		}
		// A room that named its role asks for that label and gets it
		// numbered when another room holds it; every other room draws an
		// animal from the pool the owner's own threads share.
		label := ""
		if base := conv.LabelBase(); base != "" {
			label = valueobject.UniqueLabel(base, labels)
		} else {
			label = valueobject.PickLabel(labels, rand.IntN)
		}
		if err := conv.SetLabel(label); err != nil {
			return err
		}
		m.Label = label
		return nil
	}
	if !fresh && prev.Label == m.Label {
		return nil // every later save carries the room's own handle
	}
	used, err := r.labelsInUseLocked(conv.ID())
	if err != nil {
		return err
	}
	if owner, taken := used[valueobject.NormalizeLabel(m.Label)]; taken {
		return apperror.New(409, "another thread already uses @"+m.Label,
			fmt.Errorf("label %q belongs to conversation %s", m.Label, owner))
	}
	return nil
}

// labelsInUseLocked maps every stored handle to the room holding it, skipping
// exceptID. A room whose record cannot be read holds no resolvable handle
// either — List refuses such a store — so it is left out. A parked copy
// whose live room is missing still holds its handle: recovery puts that
// room back.
func (r *ConversationRepository) labelsInUseLocked(exceptID string) (map[string]string, error) {
	entries, err := os.ReadDir(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	used := make(map[string]string, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == exceptID {
			continue
		}
		meta, err := r.readMetaUnvalidated(entry.Name())
		if err != nil || meta.Label == "" {
			continue
		}
		claimLabel(used, meta.Label, meta.ID)
	}
	if err := r.parkedLabelsLocked(exceptID, used); err != nil {
		return nil, err
	}
	return used, nil
}

// claimLabel records one owner for a handle. A later sighting of the same
// name does not replace that owner; the name stays taken either way.
func claimLabel(used map[string]string, label, id string) {
	label = valueobject.NormalizeLabel(label)
	if label == "" {
		return
	}
	if _, exists := used[label]; exists {
		return
	}
	used[label] = id
}
