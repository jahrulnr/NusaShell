-- The ledger for numbered file steps: data stored as files outside the
-- database (conversation meta.json and .jsonl records) migrates by a Go
-- step run once at serve startup, recorded here only after it succeeds.
-- version is the step's number, contiguous from 1 like the SQL files
-- themselves; name and applied_at are the audit trail.
CREATE TABLE file_migrations (
    version    INTEGER PRIMARY KEY,
    name       TEXT NOT NULL,
    applied_at TEXT NOT NULL
);
