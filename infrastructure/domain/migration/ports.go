package migration

import "context"

type MigrationLease interface {
	Path() string
	Identity() StorageIdentity
	Close() error
}

type MigrationLeaseAcquirer interface {
	Acquire(ctx context.Context, storageRoot string) (MigrationLease, error)
}

type MigrationSourceReader interface {
	Read(ctx context.Context, root string, effective []SurfaceID) (SourceSnapshot, error)
}

type MigrationTargetRepository interface {
	ResolveConfig(ctx context.Context, storageRoot, configPath, sourceName string) (TargetConfig, error)
	Inspect(ctx context.Context, storageRoot string, identity StorageIdentity) (TargetInspection, error)
	PlanWorkspacePaths(ctx context.Context, workspaceChild string, relativePaths []string) ([]string, error)
}

type MigrationPaths interface {
	Canonical(path string) (string, error)
	IsRoot(path string) bool
	PathsEqual(a, b string) bool
	PathsOverlap(a, b string) bool
}
