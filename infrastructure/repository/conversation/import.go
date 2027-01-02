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
	"slices"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	drepo "github.com/jahrulnr/nusashell/infrastructure/domain/repository"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ErrRoomImportConflict reports an existing room whose stored content differs
// from the imported record under the same deterministic ID.
var ErrRoomImportConflict = errors.New("room import conflicts with existing target object")

// ImportedUsage and ImportedRoom are the domain port's types; the aliases
// keep this package's callers — the offline migration writer above all —
// on the same shape the live import seam publishes.
type ImportedUsage = drepo.ImportedUsage
type ImportedRoom = drepo.ImportedRoom

// importedMeta projects an imported room onto its record with the same
// fields and encoders metaFor uses, so a room written by either path reads
// back identically. Generation stays empty here: Import preserves whatever
// a re-import finds, and ImportLive mints a fresh incarnation inside the
// store lock.
func importedMeta(room ImportedRoom) metaRecord {
	m := metaRecord{
		ID:                  room.ID,
		Title:               room.Title,
		Label:               room.Label,
		AgentID:             room.AgentID,
		ProjectID:           room.ProjectID,
		Workspace:           room.Workspace,
		ProviderID:          room.ProviderID,
		ModelID:             room.ModelID,
		Environment:         room.Environment,
		EnvironmentTargetID: room.EnvironmentTargetID,
		Pinned:              room.Pinned,
		Sandboxed:           room.Sandboxed,
		Studio:              room.Studio.String(),
		Usage:               usageRecord{InputTokens: room.Usage.InputTokens, CacheReadTokens: room.Usage.CacheReadTokens, CacheWriteTokens: room.Usage.CacheWriteTokens, OutputTokens: room.Usage.OutputTokens},
		MessageCount:        len(room.Messages),
		ActiveCount:         len(room.Messages),
		SealedSegments:      0,
		CreatedAt:           room.CreatedAt,
		UpdatedAt:           room.UpdatedAt,
	}
	if room.Routing != nil {
		m.Routing = &routingRecord{ReplyToOrigin: room.Routing.ReplyToOrigin, MirrorFinal: room.Routing.MirrorFinal, NotifyApprovals: room.Routing.NotifyApprovals}
	}
	if o := room.StudioOptions; !o.IsZero() {
		m.StudioOptions = &mediaOptionsRecord{Endpoint: o.Endpoint(), Options: o.Values(), ProviderOptions: o.ProviderOptions()}
	}
	if p := room.StudioParams; !p.IsZero() {
		m.StudioParams = &studioParamsRecord{
			AspectRatio: p.AspectRatio(), Size: p.Size(), Resolution: p.Resolution(),
			Count: p.Count(), Duration: p.Duration(), GenerateAudio: p.GenerateAudio(),
		}
	}
	m.AgentOptionsByModel = importAgentOptionsByModel(room)
	return m
}

func importAgentOptionsByModel(room ImportedRoom) map[string]valueobject.ConfigSelections {
	if len(room.AgentOptionsByModel) > 0 {
		out := make(map[string]valueobject.ConfigSelections, len(room.AgentOptionsByModel))
		for k, v := range room.AgentOptionsByModel {
			out[k] = slices.Clone(v)
		}
		return out
	}
	if len(room.AgentOptions) == 0 {
		return nil
	}
	base, _ := valueobject.ParseAgentModelID(room.ModelID)
	return map[string]valueobject.ConfigSelections{base: slices.Clone(room.AgentOptions)}
}

// importedActive encodes the message tail exactly as Import always has —
// one message envelope per line — so both import paths write identical
// history bytes for identical input.
func importedActive(messages []entity.Message) ([]byte, error) {
	var active bytes.Buffer
	for _, msg := range messages {
		line, err := json.Marshal(lineRecord{Type: lineMessage, Data: messageEnvelope(msg)})
		if err != nil {
			return nil, err
		}
		active.Write(line)
		active.WriteByte('\n')
	}
	return active.Bytes(), nil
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
	metaRaw, err := json.Marshal(importedMeta(room))
	if err != nil {
		return err
	}
	active, err := importedActive(room.Messages)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.forgetTail(room.ID)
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
		if bytes.Equal(existingMeta, metaRaw) && bytes.Equal(existingActive, active) {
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
	if err := writeFileAtomic(filepath.Join(staging, activeFile), active, 0o600); err != nil {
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
