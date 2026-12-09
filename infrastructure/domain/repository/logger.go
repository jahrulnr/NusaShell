package repository

import (
	"context"
	"encoding/json"
	"time"
)

// Logger is the write side of the diagnostic sink — verbose by design
// (raw provider payloads belong here). One JSONL record per Append; kind
// tags the entry for grep ("provider.response", "send.error"). Rotation,
// buffering, and retention are implementation concerns. The read side is
// LogReader.
type Logger interface {
	// Append serializes entry as one JSONL record under kind.
	Append(ctx context.Context, kind string, entry any) error
	// Close flushes and releases the underlying file.
	Close() error
}

// LogRecord is one decoded diagnostic-log line: its timestamp, kind tag,
// and raw payload (already scrubbed at write time).
type LogRecord struct {
	At   time.Time
	Kind string
	Data json.RawMessage
}

// LogQuery filters a diagnostic-log read. Kind matches exactly, or as a
// prefix when it ends in "." (e.g. "provider."). Text is a
// case-insensitive substring of the raw line. Before reads strictly
// older records (zero is the newest page). Limit defaults to 100 and is
// clamped to 500.
type LogQuery struct {
	Kind   string
	Text   string
	Before time.Time
	Limit  int
}

// LogKindCount is one kind tag's retained-record count.
type LogKindCount struct {
	Kind  string
	Count int
}

// LogReader is the read side of the diagnostic sink: newest-first
// paging across the live file and its sealed archives.
type LogReader interface {
	// Read answers the newest-first page matching q.
	Read(ctx context.Context, q LogQuery) ([]LogRecord, error)
	// Kinds counts every retained record by kind, count descending.
	Kinds(ctx context.Context) ([]LogKindCount, error)
}
