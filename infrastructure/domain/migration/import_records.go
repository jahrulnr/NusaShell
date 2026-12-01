package migration

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// SecretPayload is an opaque in-memory secret value. It deliberately has no
// exported string/byte accessor and JSON marshaling fails closed: secret
// material never enters control files, logs, or CLI output by accident.
type SecretPayload struct {
	value []byte
}

// NewSecretPayload copies secret bytes into an opaque payload. Ownership of
// the input remains with the caller, which must clear it when appropriate.
func NewSecretPayload(value []byte) SecretPayload {
	return SecretPayload{value: append([]byte(nil), value...)}
}

// MarshalJSON always fails. Migration control evidence must contain keyed or
// opaque ciphertext digests computed deliberately, never secret plaintext.
func (SecretPayload) MarshalJSON() ([]byte, error) {
	return nil, errors.New("secret payload cannot be marshaled")
}

// Reveal copies the plaintext out for the single consumer that must have it:
// the target writer storing the value into the target secret store. It is
// deliberately named so it never ends up in a log format string by accident.
func (p SecretPayload) Reveal() []byte {
	return append([]byte(nil), p.value...)
}

// Format keeps fmt reflection from printing the unexported secret bytes.
func (SecretPayload) Format(state fmt.State, verb rune) {
	_, _ = state.Write([]byte("[secret payload]"))
}

type NamedSecret struct {
	Name     string
	Value    SecretPayload
	HasValue bool
}

type AgentRecord struct {
	Source         SourceRef
	Name           string
	Slug           string
	Description    string
	Command        string
	Args           []string
	Env            []NamedSecret
	Cwd            string
	Icon           string
	Color          string
	Enabled        bool
	AutoStart      bool
	ApprovalPolicy string
	DefaultModel   string
	ConfigOptions  json.RawMessage
	Models         json.RawMessage
	Capabilities   json.RawMessage
	AuthMethods    json.RawMessage
	Status         string
	LastError      string
	LastProbeAtMs  int64
	CreatedAtMs    int64
	UpdatedAtMs    int64
}

type MCPServerRecord struct {
	Source      SourceRef
	Name        string
	Transport   string
	Command     string
	Args        []string
	Env         []NamedSecret
	URL         string
	Headers     []NamedSecret
	Enabled     bool
	CreatedAtMs int64
	UpdatedAtMs int64
}

type ProjectRecord struct {
	Source      SourceRef
	Name        string
	RootPaths   []string
	Pinned      bool
	CreatedAtMs int64
	UpdatedAtMs int64
}

type ConversationRecord struct {
	Source          SourceRef
	Title           string
	Label           string
	Agent           string
	Project         string
	Model           string
	ProviderID      string
	ConfigOptions   json.RawMessage
	Routing         json.RawMessage
	Plan            json.RawMessage
	Usage           json.RawMessage
	Metadata        json.RawMessage
	Cwd             string
	Pinned          bool
	Archived        bool
	CreatedAtMs     int64
	UpdatedAtMs     int64
	LastMessageAtMs int64
	// Messages is the room's full tail in seq order, embedded because the
	// target writes a room and its messages as one atomic object. The
	// messages surface itself is derived: message lines have no target
	// existence independent of the room file that digests them.
	Messages []MessageRecord
}

type MessageRecord struct {
	Source       SourceRef
	Conversation SourceRef
	Seq          int64
	Role         string
	Kind         string
	Text         string
	Content      json.RawMessage
	Metadata     json.RawMessage
	Status       string
	Channel      string
	ExternalID   string
	ACPMessageID string
	ToolCallID   string
	CreatedAtMs  int64
	UpdatedAtMs  int64
	// Attachments carries the upload rows the source links to this message
	// (uploads.message_id), resolved by the application while assembling the
	// payload. Target attachment URIs are derived from their deterministic
	// upload ids.
	Attachments []UploadRecord
}

type UploadRecord struct {
	Source       SourceRef
	Conversation *SourceRef
	Message      *SourceRef
	Name         string
	MediaType    string
	Size         int64
	RelativePath string
	SHA256       string
	CreatedAtMs  int64
}

type WorkspaceRecord struct {
	Source       SourceRef
	RelativePath string
	Size         int64
	SHA256       string
}

type SettingRecord struct {
	Source      SourceRef
	Key         string
	Value       string
	UpdatedAtMs int64
}

type LabelRecord struct {
	Source       SourceRef
	Conversation SourceRef
	Label        string
}

type AssetRef struct {
	RelativePath string
	Size         int64
	SHA256       string
}

type AutomationRecord struct {
	Source            SourceRef
	Name              string
	Prompt            string
	Agent             SourceRef
	Schedule          string
	Cron              string
	RunAtMs           int64
	Timezone          string
	SessionMode       string
	Conversation      *SourceRef
	ExpiresAtMs       int64
	Enabled           bool
	SourceNextRunAtMs int64
	NotifyChannel     string
	NotifyTarget      string
	CreatedAtMs       int64
	UpdatedAtMs       int64
}

type AutomationRunRecord struct {
	Source        SourceRef
	Automation    SourceRef
	ScheduledAtMs int64
	StartedAtMs   int64
	EndedAtMs     int64
	Conversation  *SourceRef
	SourceTurn    string
	Status        string
	Error         string
}

type ApprovalRuleRecord struct {
	Source       SourceRef
	Scope        string
	Agent        *SourceRef
	Conversation *SourceRef
	ToolName     string
	ToolKind     string
	Action       string
	CreatedAtMs  int64
}

type ChannelLinkRecord struct {
	Source       SourceRef
	Conversation SourceRef
	Channel      string
	ExternalID   string
	ThreadID     string
	DisplayName  string
	IsGroup      bool
	CreatedAtMs  int64
}

type ChannelHistoryRecord struct {
	Source     SourceRef
	Channel    string
	ChatID     string
	Sender     string
	SenderName string
	ChatName   string
	AtMs       int64
	FromMe     bool
	Group      bool
	Text       string
	Raw        json.RawMessage
	Live       bool
	Receipt    string
}

type BrowserHistoryRecord struct {
	Source      SourceRef
	Profile     string
	URL         string
	Title       string
	Visits      int64
	VisitedAtMs int64
}

type BrowserLoginRecord struct {
	Source      SourceRef
	Profile     string
	Origin      string
	Username    string
	Password    SecretPayload
	CreatedAtMs int64
	UpdatedAtMs int64
}

// BrowserRecordingRecord is one source recording: the decoded meta fields
// the writer must rewrite plus the manifest of every file the copy carries.
// Contents never ride in memory — events.jsonl can be arbitrarily large, so
// the writer streams from SourceDir and hashes while copying.
type BrowserRecordingRecord struct {
	Source       SourceRef
	SourceDir    string
	SessionID    string
	Conversation *SourceRef
	Profile      string
	Status       string
	Env          string
	Manifest     []AssetRef
}

type WhatsAppDeviceRecord struct {
	Source           SourceRef
	Asset            AssetRef
	WhatsmeowVersion string
	CleanSnapshot    bool
}

type ImportedObject struct {
	Source SourceRef
	Target TargetRef
	Digest string
	State  string
}

type RunStart struct {
	Source        SourceDescriptor
	Target        TargetDescriptor
	Selection     Selection
	PlanDigest    string
	Fingerprint   SourceFingerprint
	SchemaVersion int
	Lease         MigrationLease
}

type RunState struct {
	MigrationID string
	Receipt     Receipt
	IDMap       IDMap
	Ledger      []LedgerEntry
}

type SurfaceInput struct {
	Surface SurfaceID
	Payload SurfacePayload
}

type ConversationMessages struct {
	Conversation SourceRef
	Messages     []MessageRecord
}

type SurfacePayload struct {
	Settings          []SettingRecord
	Agents            []AgentRecord
	MCPServers        []MCPServerRecord
	Secrets           []NamedSecret
	Projects          []ProjectRecord
	Workspace         []WorkspaceRecord
	Conversations     []ConversationRecord
	Messages          []ConversationMessages
	Labels            []LabelRecord
	Uploads           []UploadRecord
	Automations       []AutomationRecord
	AutomationRuns    []AutomationRunRecord
	ApprovalRules     []ApprovalRuleRecord
	ChannelLinks      []ChannelLinkRecord
	ChannelHistory    []ChannelHistoryRecord
	BrowserHistory    []BrowserHistoryRecord
	BrowserLogins     []BrowserLoginRecord
	BrowserRecordings []BrowserRecordingRecord
	WhatsAppDevice    []WhatsAppDeviceRecord
}

func (i SurfaceInput) Validate() error {
	if !IsSelectable(i.Surface) {
		return fmt.Errorf("%w: surface %q is not selectable", ErrSelectionConflict, i.Surface)
	}
	filled := 0
	correct := false
	mark := func(nonNil, match bool) {
		if nonNil {
			filled++
			correct = correct || match
		}
	}
	mark(i.Payload.Settings != nil, i.Surface == SurfaceSettings)
	mark(i.Payload.Agents != nil, i.Surface == SurfaceAgents)
	mark(i.Payload.MCPServers != nil, i.Surface == SurfaceMCP)
	mark(i.Payload.Secrets != nil, i.Surface == SurfaceSecrets)
	mark(i.Payload.Projects != nil, i.Surface == SurfaceProjects)
	mark(i.Payload.Workspace != nil, i.Surface == SurfaceWorkspace)
	mark(i.Payload.Conversations != nil, i.Surface == SurfaceConversations)
	mark(i.Payload.Messages != nil, i.Surface == SurfaceMessages)
	mark(i.Payload.Labels != nil, i.Surface == SurfaceLabels)
	mark(i.Payload.Uploads != nil, i.Surface == SurfaceUploads)
	mark(i.Payload.Automations != nil, i.Surface == SurfaceAutomations)
	mark(i.Payload.AutomationRuns != nil, i.Surface == SurfaceAutomationRuns)
	mark(i.Payload.ApprovalRules != nil, i.Surface == SurfaceApprovalRules)
	mark(i.Payload.ChannelLinks != nil, i.Surface == SurfaceChannelLinks)
	mark(i.Payload.ChannelHistory != nil, i.Surface == SurfaceChannelHistory)
	mark(i.Payload.BrowserHistory != nil, i.Surface == SurfaceBrowserHistory)
	mark(i.Payload.BrowserLogins != nil, i.Surface == SurfaceBrowserLogins)
	mark(i.Payload.BrowserRecordings != nil, i.Surface == SurfaceBrowserRecordings)
	mark(i.Payload.WhatsAppDevice != nil, i.Surface == SurfaceWhatsAppDevice)
	if filled != 1 || !correct {
		return fmt.Errorf("%w: surface payload must contain exactly the payload for %s", ErrStateConflict, i.Surface)
	}
	return nil
}

type SurfaceOutcome struct {
	Counts  Counts
	Issues  []Issue
	Objects []ImportedObject
	// Secrets counts secret values the owning surface wrote into the target
	// secret store; the application derives the secrets surface from it.
	Secrets int64
	// Derived carries counts for surfaces whose objects have no independent
	// target existence (messages inside rooms, labels on rooms). The
	// application copies them into the derived surface results.
	Derived map[SurfaceID]Counts
}

type RunOutcome struct {
	Status   string
	Verify   VerifyResult
	Surfaces map[SurfaceID]SurfaceResult
	Warnings []string
}

func DeterministicID(prefix string, canonical []byte) string {
	sum := sha256.Sum256(canonical)
	return prefix + "_" + hex.EncodeToString(sum[:])[:24]
}

func TargetPrefix(kind string) string {
	switch kind {
	case "agent":
		return "a"
	case "mcp":
		return "mcp"
	case "project":
		return "prj"
	case "conversation":
		return "c"
	case "message", "automation-run-message":
		return "m"
	case "upload":
		return "u"
	case "automation":
		return "au"
	case "automation-run":
		return "ar"
	case "approval-rule":
		return "rule"
	case "browser-login":
		return "bl"
	case "browser-recording":
		return "rec"
	default:
		return ""
	}
}
