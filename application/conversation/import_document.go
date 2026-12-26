package appconversation

import (
	"time"

	"github.com/jahrulnr/nusashell/infrastructure/domain/entity"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
)

// ImportDocument is one decoded thread export — the `{exportedAt,
// conversation, messages}` document GET /api/conversations/{id}/export
// serves, hydrated into domain values. It is the input the import use
// case (#180) previews and publishes through the room repository's
// Import; this chapter only defines and decodes it.
//
// The metadata subset mirrors repository ImportedRoom: identity, title,
// label, binding references, routing, usage, and the source timestamps.
// ExportedAt is provenance only — it never becomes a message or room
// timestamp. Live-state projections the export carries (lifecycle,
// pending picks, resident/worker/fusion bindings, sessions, channel
// links, counts) are transport facts, not importable state, and are
// deliberately absent here.
type ImportDocument struct {
	// ExportedAt is when the export was produced; metadata only.
	ExportedAt time.Time

	ID         string
	Title      string
	Label      string
	ProjectID  string
	AgentID    string
	ProviderID string
	ModelID    string
	Workspace  string

	Environment enum.Environment
	// EnvironmentTargetID is the exported execution target's id — an SSH
	// target's. Empty on every non-SSH room and on an SSH room exported
	// before targets existed; such a room stays SSH but refuses
	// execution until a target is bound.
	EnvironmentTargetID string
	// Runtime is the exported binding kind. The store derives it again
	// from AgentID at write time; the decoder keeps the exported word so
	// the caller can refuse a document whose binding cannot be honored.
	Runtime enum.Runtime
	Pinned  bool

	// Studio is the media kind a studio room generates; empty on every
	// other room. StudioOptions are the model's capability-checked
	// generation defaults and StudioParams the call-owned request fields
	// — the same triple the export's studio/studioOptions/studioParams
	// fields carry. They stay zero outside a studio room.
	Studio        enum.ModelType
	StudioOptions valueobject.MediaOptions
	StudioParams  valueobject.StudioParams

	// Sandboxed is the room's confinement mark (#395): a marked room's
	// turns stay inside the project's folders, so the mark must cross an
	// export/import with the history it protects. Absent = unconfined.
	Sandboxed bool

	Routing *valueobject.Routing
	Usage   valueobject.Usage

	CreatedAt time.Time
	UpdatedAt time.Time

	Messages []entity.Message
}
