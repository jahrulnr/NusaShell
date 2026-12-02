package migration

import "context"

type MigrationLease interface {
	Path() string
	Identity() StorageIdentity
	WriteMarker(marker MigrationMarker) error
	CloseMarker(marker MigrationMarker) error
	Close() error
}

type MigrationLeaseAcquirer interface {
	Acquire(ctx context.Context, storageRoot string) (MigrationLease, error)
}

type MigrationSourceReader interface {
	Read(ctx context.Context, root string, effective []SurfaceID) (SourceSnapshot, error)
	Projects(ctx context.Context, root string) ([]ProjectRecord, []Issue, error)
	Agents(ctx context.Context, root string) ([]AgentRecord, []Issue, error)
	MCPServers(ctx context.Context, root string) ([]MCPServerRecord, []Issue, error)
	Conversations(ctx context.Context, root string) ([]ConversationRecord, []Issue, error)
	ConversationMessages(ctx context.Context, root string, conversation SourceRef) ([]MessageRecord, []Issue, error)
	Uploads(ctx context.Context, root string) ([]UploadRecord, []Issue, error)
	WorkspaceFiles(ctx context.Context, root string) ([]WorkspaceRecord, []Issue, error)
	Settings(ctx context.Context, root string) ([]SettingRecord, []Issue, error)
	Automations(ctx context.Context, root string) ([]AutomationRecord, []Issue, error)
	AutomationRuns(ctx context.Context, root string) ([]AutomationRunRecord, []Issue, error)
	ApprovalRules(ctx context.Context, root string) ([]ApprovalRuleRecord, []Issue, error)
	ChannelLinks(ctx context.Context, root string) ([]ChannelLinkRecord, []Issue, error)
	ChatHistory(ctx context.Context, root string) ([]ChannelHistoryRecord, []Issue, error)
	BrowserHistory(ctx context.Context, root string) ([]BrowserHistoryRecord, []Issue, error)
	BrowserLogins(ctx context.Context, root string) ([]BrowserLoginRecord, []Issue, error)
	BrowserRecordings(ctx context.Context, root string) ([]BrowserRecordingRecord, []Issue, error)
	WhatsAppDevice(ctx context.Context, root string) ([]WhatsAppDeviceRecord, []Issue, error)
}

type MigrationTargetRepository interface {
	ResolveConfig(ctx context.Context, storageRoot, configPath, sourceName string) (TargetConfig, error)
	Inspect(ctx context.Context, storageRoot string, identity StorageIdentity) (TargetInspection, error)
	PlanWorkspacePaths(ctx context.Context, workspaceChild string, relativePaths []string) ([]string, error)
	StartRun(ctx context.Context, input RunStart) (RunState, error)
	ImportSurface(ctx context.Context, input SurfaceInput) (SurfaceOutcome, error)
	FinishRun(ctx context.Context, outcome RunOutcome) error
	VerifyRun(ctx context.Context, storageRoot string) (VerifyResult, error)
}

type MigrationPaths interface {
	Canonical(path string) (string, error)
	IsRoot(path string) bool
	PathsEqual(a, b string) bool
	PathsOverlap(a, b string) bool
}
