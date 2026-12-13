package repository

import (
	"context"
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ImportedUsage is the usage accounting an imported room carries over.
type ImportedUsage struct {
	InputTokens      int
	CacheReadTokens  int
	CacheWriteTokens int
	OutputTokens     int
}

// ImportedRoom is one conversation's complete imported state: metadata
// with its exact source timestamps plus the full message tail in order.
// Studio, StudioOptions, and StudioParams carry a studio room's
// generation binding; they stay zero on every other room.
type ImportedRoom struct {
	ID, Title, Label, AgentID, ProjectID, Workspace, ProviderID, ModelID string
	Environment                                                          string
	Pinned                                                               bool
	AgentOptions                                                         valueobject.ConfigSelections
	Routing                                                              *valueobject.Routing
	Usage                                                                ImportedUsage
	Studio                                                               enum.ModelType
	StudioOptions                                                        valueobject.MediaOptions
	StudioParams                                                         valueobject.StudioParams
	CreatedAt, UpdatedAt                                                 time.Time
	Messages                                                             []entity.Message
}

// RoomImportVersion is the stored incarnation an ImportLive overwrite
// must still find: the generation identity plus the record timestamps
// and message count the caller previewed. A room that was cleared,
// rewritten, or recreated since the preview fails the check instead of
// being silently replaced.
type RoomImportVersion struct {
	Generation   string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	MessageCount int
}

// ConversationImporter publishes one complete room into the live store.
// ImportLive is the seam a chat-import use case calls: expected nil
// claims a free room id, nonnil replaces only the incarnation it names.
// Every refusal is coded — a stale version, a competing creation or
// handle, a protected room kind — so the caller can tell "try again
// from a fresh preview" apart from a storage failure.
type ConversationImporter interface {
	ImportLive(ctx context.Context, room ImportedRoom, expected *RoomImportVersion) error
}
