package repoconversation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrRoomImportConflict reports an existing room whose stored content differs
// from the imported record under the same deterministic ID.
var ErrRoomImportConflict = errors.New("room import conflicts with existing target object")

// ImportedUsage is the usage accounting an imported room carries over.
type ImportedUsage struct {
	InputTokens      int
	CacheReadTokens  int
	CacheWriteTokens int
	OutputTokens     int
}

// ImportedRoom is one conversation's complete imported state: metadata with
// its exact source timestamps plus the full message tail in order. Import
// writes both files in one staging directory and swaps it in atomically, so a
// crash never leaves a half-written live room.
type ImportedRoom struct {
	ID, Title, Label, AgentID, ProjectID, Workspace, ProviderID, ModelID string
	Environment                                                          string
	Pinned                                                               bool
	AgentOptions                                                         valueobject.ConfigSelections
	Routing                                                              *valueobject.Routing
	Usage                                                                ImportedUsage
	CreatedAt, UpdatedAt                                                 time.Time
	Messages                                                             []entity.Message
}

// Import writes meta.json and active.jsonl for the room exactly as given: no
// label minting, no delete-sweep, no timestamp normalization. Re-importing
// identical content is a no-op; different content under the same ID is a
// conflict. The write is staged in a sibling directory and renamed into
// place, so the live location only ever holds complete rooms.
func (r *ConversationRepository) Import(ctx context.Context, room ImportedRoom) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validID(room.ID); err != nil {
		return err
	}
	m := metaRecord{
		ID:             room.ID,
		Title:          room.Title,
		Label:          room.Label,
		AgentID:        room.AgentID,
		ProjectID:      room.ProjectID,
		Workspace:      room.Workspace,
		ProviderID:     room.ProviderID,
		ModelID:        room.ModelID,
		Environment:    room.Environment,
		Pinned:         room.Pinned,
		AgentOptions:   room.AgentOptions,
		Usage:          usageRecord{InputTokens: room.Usage.InputTokens, CacheReadTokens: room.Usage.CacheReadTokens, CacheWriteTokens: room.Usage.CacheWriteTokens, OutputTokens: room.Usage.OutputTokens},
		MessageCount:   len(room.Messages),
		ActiveCount:    len(room.Messages),
		SealedSegments: 0,
		CreatedAt:      room.CreatedAt,
		UpdatedAt:      room.UpdatedAt,
	}
	if room.Routing != nil {
		m.Routing = &routingRecord{ReplyToOrigin: room.Routing.ReplyToOrigin, MirrorFinal: room.Routing.MirrorFinal, NotifyApprovals: room.Routing.NotifyApprovals}
	}
	metaRaw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	var active bytes.Buffer
	for _, msg := range room.Messages {
		line, err := json.Marshal(lineRecord{Type: lineMessage, Data: messageEnvelope(msg)})
		if err != nil {
			return err
		}
		active.Write(line)
		active.WriteByte('\n')
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	dir := r.convDir(room.ID)
	staging := dir + ".import-staging"
	// A crashed earlier import leaves only staging debris; drop it before
	// restaging. The live directory is never touched here.
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	if existingMeta, err := os.ReadFile(filepath.Join(dir, metaFile)); err == nil {
		existingActive, activeErr := os.ReadFile(filepath.Join(dir, activeFile))
		if activeErr != nil && !errors.Is(activeErr, os.ErrNotExist) {
			return activeErr
		}
		if bytes.Equal(existingMeta, metaRaw) && bytes.Equal(existingActive, active.Bytes()) {
			return nil
		}
		return fmt.Errorf("%w: conversation %s", ErrRoomImportConflict, room.ID)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if err := os.MkdirAll(staging, 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(staging, metaFile), metaRaw, 0o600); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(staging, activeFile), active.Bytes(), 0o600); err != nil {
		return err
	}
	if d, err := os.Open(staging); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	if err := os.MkdirAll(r.path, 0o700); err != nil {
		return err
	}
	if err := os.Rename(staging, dir); err != nil {
		return err
	}
	if d, err := os.Open(r.path); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// ImportDigest digests the stored room as sha256(meta.json bytes ||
// active.jsonl bytes) — any tampered metadata or message line changes it.
func (r *ConversationRepository) ImportDigest(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := validID(id); err != nil {
		return "", err
	}
	dir := r.convDir(id)
	metaRaw, err := os.ReadFile(filepath.Join(dir, metaFile))
	if err != nil {
		return "", err
	}
	activeRaw, err := os.ReadFile(filepath.Join(dir, activeFile))
	if errors.Is(err, os.ErrNotExist) {
		activeRaw = nil
	} else if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write(metaRaw)
	h.Write(activeRaw)
	return hex.EncodeToString(h.Sum(nil)), nil
}
