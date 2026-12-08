package repoconversation

import (
	"context"

	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// mintGeneration issues a room incarnation identity — the scope every
// durable input record carries so an input accepted under one incarnation
// can never run under another, even when a deleted room id is reused
// (ADR-0006 §2, §4).
func mintGeneration() (string, error) {
	id, err := valueobject.NewID("g", "")
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// RoomGeneration returns the room's incarnation identity, minting and
// persisting one for a record that predates the field. The answer is
// stable for the life of the room directory: Save preserves it, Clear
// keeps it, and only a fork — a new room id — mints a different one.
func (r *ConversationRepository) RoomGeneration(ctx context.Context, convID string) (string, error) {
	if err := validID(convID); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	unlock, err := r.lockStore()
	if err != nil {
		return "", err
	}
	defer unlock()
	meta, err := r.readMeta(convID)
	if err != nil {
		return "", err
	}
	if meta.Generation != "" {
		return meta.Generation, nil
	}
	if meta.Generation, err = mintGeneration(); err != nil {
		return "", err
	}
	if err := r.writeMeta(convID, meta); err != nil {
		return "", err
	}
	return meta.Generation, nil
}
