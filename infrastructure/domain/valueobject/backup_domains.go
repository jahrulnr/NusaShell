package valueobject

import (
	"encoding/json"
	"time"
)

// The Exported* types are the stable record shapes of the scoped backup's
// domain documents — the JSON files a partial backup writes under
// domains/ instead of copying nusashell.db. They carry exactly what each
// aggregate's accessors expose for rebuilding it with its own
// constructors and Restore, so restore can read them without importing a
// repository adapter. Times are RFC3339 UTC; optional times are absent
// when unset. Secrets never appear here: credential-bearing fields are
// either gated by the backup selection or reduced to key names.

// ExportedProject is one project record.
type ExportedProject struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Folders              []string `json:"folders"`
	Instructions         string   `json:"instructions"`
	Pinned               bool     `json:"pinned"`
	MemoryGlobalEnabled  *bool    `json:"memoryGlobalEnabled"`
	MemoryProjectEnabled *bool    `json:"memoryProjectEnabled"`
	// LocalModelsOnly is absent in backups written before #394 — absent
	// restores as off.
	LocalModelsOnly *bool     `json:"localModelsOnly,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

// ExportedSchedule is an automation's firing rule. At is set for a
// once schedule, Cron for a cron one; a webhook schedule carries neither.
type ExportedSchedule struct {
	Kind string     `json:"kind"`
	At   *time.Time `json:"at,omitempty"`
	Cron string     `json:"cron,omitempty"`
	Zone string     `json:"zone"`
}

// ExportedChatRef is the chat an automation notifies.
type ExportedChatRef struct {
	Channel string `json:"channel"`
	ChatID  string `json:"chatId"`
	Thread  string `json:"thread"`
}

// ExportedAutomationCheck is an automation's pre-run check definition —
// the same shape the API carries. Its state is never exported: a restored
// check starts as not run yet.
type ExportedAutomationCheck struct {
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	When    string `json:"when"`
	Pattern string `json:"pattern,omitempty"`
}

// ExportedAutomation is an automation's definition — never its runs.
// ConversationID is the kept thread's binding, part of the definition,
// not run history.
type ExportedAutomation struct {
	ID             string                   `json:"id"`
	Name           string                   `json:"name"`
	Prompt         string                   `json:"prompt"`
	AgentID        string                   `json:"agentId,omitempty"`
	ProviderID     string                   `json:"providerId,omitempty"`
	ModelID        string                   `json:"modelId,omitempty"`
	FusionID       string                   `json:"fusionId,omitempty"`
	Schedule       ExportedSchedule         `json:"schedule"`
	Events         []string                 `json:"events"`
	Thread         string                   `json:"thread"`
	ConversationID string                   `json:"conversationId,omitempty"`
	ProjectID      string                   `json:"projectId,omitempty"`
	Notify         *ExportedChatRef         `json:"notify,omitempty"`
	Next           string                   `json:"next,omitempty"`
	Gate           string                   `json:"gate"`
	Quiet          bool                     `json:"quiet"`
	Check          *ExportedAutomationCheck `json:"check,omitempty"`
	Sandboxed      bool                     `json:"sandboxed,omitempty"`
	ExpiresAt      *time.Time               `json:"expiresAt,omitempty"`
	Enabled        bool                     `json:"enabled"`
	NextRunAt      *time.Time               `json:"nextRunAt,omitempty"`
	CreatedAt      time.Time                `json:"createdAt"`
	UpdatedAt      time.Time                `json:"updatedAt"`
	Version        int64                    `json:"version"`
}

// ExportedMCPServer is one MCP server. Env and Headers carry values only
// when the backup selection includes credentials; without it the record
// carries EnvKeys and HeaderKeys — the names, never the values.
type ExportedMCPServer struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Transport  string            `json:"transport"`
	Command    string            `json:"command,omitempty"`
	Args       []string          `json:"args,omitempty"`
	URL        string            `json:"url,omitempty"`
	Enabled    bool              `json:"enabled"`
	Env        map[string]string `json:"env,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	EnvKeys    []string          `json:"envKeys,omitempty"`
	HeaderKeys []string          `json:"headerKeys,omitempty"`
	CreatedAt  time.Time         `json:"createdAt"`
	UpdatedAt  time.Time         `json:"updatedAt"`
}

// ExportedChannelSettings is one stored channel_settings row: the row's
// channel key and its opaque document, exactly as the store keeps it.
type ExportedChannelSettings struct {
	Channel  string          `json:"channel"`
	Document json.RawMessage `json:"document"`
}

// ExportedMemory is one memory. Embeddings and proposals are derived or
// pending state, not memory content, and are never exported; Status
// carries the archived flag.
type ExportedMemory struct {
	ID          string     `json:"id"`
	Scope       string     `json:"scope"`
	Machine     string     `json:"machine"`
	Type        string     `json:"type"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Body        string     `json:"body"`
	Source      string     `json:"source"`
	Origin      string     `json:"origin,omitempty"`
	Status      string     `json:"status"`
	Reason      string     `json:"reason,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	VerifiedAt  *time.Time `json:"verifiedAt,omitempty"`
	RecalledAt  *time.Time `json:"recalledAt,omitempty"`
	Recalls     int        `json:"recalls"`
	ArchivedAt  *time.Time `json:"archivedAt,omitempty"`
}
