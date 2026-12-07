package repository

import "context"

// HostCredentials reads sign-in material that agent CLIs keep on this host.
type HostCredentials interface {
	// ReadFile returns a credential file; missing → not found; over 1 MiB → error.
	ReadFile(ctx context.Context, path string) ([]byte, error)
	// QuerySQLite runs one read-only query against an SQLite database a CLI
	// owns and returns the first row's columns as strings. A missing file or
	// no row is not found. It never creates or writes the database.
	QuerySQLite(ctx context.Context, path, query string, args ...any) ([]string, error)
}
