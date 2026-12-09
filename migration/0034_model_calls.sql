-- Telemetry: one row per model call — a provider request the harness
-- made, or one agent turn. Kept 90 days.
CREATE TABLE model_calls (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    at_ms             INTEGER NOT NULL,
    conversation_id   TEXT    NOT NULL DEFAULT '',
    runtime           TEXT    NOT NULL CHECK (runtime IN ('harness','agent')),
    runtime_id        TEXT    NOT NULL,
    model             TEXT    NOT NULL DEFAULT '',
    purpose           TEXT    NOT NULL CHECK (purpose IN ('turn','compact','title','guard','utility')),
    stream            INTEGER NOT NULL DEFAULT 0,
    failed            INTEGER NOT NULL DEFAULT 0,
    status_code       INTEGER NOT NULL DEFAULT 0,
    error_kind        TEXT    NOT NULL DEFAULT '',
    error             TEXT    NOT NULL DEFAULT '',
    finish_reason     TEXT    NOT NULL DEFAULT '',
    input             INTEGER NOT NULL DEFAULT 0,
    cache_read        INTEGER NOT NULL DEFAULT 0,
    cache_write       INTEGER NOT NULL DEFAULT 0,
    output            INTEGER NOT NULL DEFAULT 0,
    cost_usd          REAL,
    duration_ms       INTEGER NOT NULL DEFAULT 0,
    ttft_ms           INTEGER NOT NULL DEFAULT 0,
    request_bytes     INTEGER NOT NULL DEFAULT 0,
    messages          INTEGER NOT NULL DEFAULT 0,
    tools             INTEGER NOT NULL DEFAULT 0,
    tool_schema_bytes INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX model_calls_at ON model_calls (at_ms);
CREATE INDEX model_calls_conversation ON model_calls (conversation_id, at_ms);
