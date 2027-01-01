-- Each one-shot text task records its model calls under its own purpose
-- (hello, commit_message, enhance, memory, agent_search) instead of the shared
-- 'utility', so Telemetry can answer what is using the quota. Title already
-- had its own. Rows recorded before this keep 'utility': nothing tells which
-- task wrote them. SQLite cannot alter a CHECK in place; the table is rebuilt
-- and every existing row copied across unchanged.
CREATE TABLE model_calls_next (
    id                       INTEGER PRIMARY KEY AUTOINCREMENT,
    at_ms                    INTEGER NOT NULL,
    conversation_id          TEXT    NOT NULL DEFAULT '',
    runtime                  TEXT    NOT NULL CHECK (runtime IN ('harness','agent')),
    runtime_id               TEXT    NOT NULL,
    model                    TEXT    NOT NULL DEFAULT '',
    purpose                  TEXT    NOT NULL CHECK (purpose IN ('turn','compact','keepalive','title','guard','critic','utility','image','video','speech','transcription','music','embedding','rerank','search','hello','commit_message','enhance','memory','agent_search')),
    stream                   INTEGER NOT NULL DEFAULT 0,
    failed                   INTEGER NOT NULL DEFAULT 0,
    status_code              INTEGER NOT NULL DEFAULT 0,
    error_kind               TEXT    NOT NULL DEFAULT '',
    error                    TEXT    NOT NULL DEFAULT '',
    finish_reason            TEXT    NOT NULL DEFAULT '',
    input                    INTEGER NOT NULL DEFAULT 0,
    cache_read               INTEGER NOT NULL DEFAULT 0,
    cache_write              INTEGER NOT NULL DEFAULT 0,
    output                   INTEGER NOT NULL DEFAULT 0,
    cost_usd                 REAL,
    duration_ms              INTEGER NOT NULL DEFAULT 0,
    ttft_ms                  INTEGER NOT NULL DEFAULT 0,
    request_bytes            INTEGER NOT NULL DEFAULT 0,
    messages                 INTEGER NOT NULL DEFAULT 0,
    tools                    INTEGER NOT NULL DEFAULT 0,
    tool_schema_bytes        INTEGER NOT NULL DEFAULT 0,
    output_estimated         INTEGER NOT NULL DEFAULT 0,
    model_ms                 INTEGER NOT NULL DEFAULT 0,
    cost_estimated           INTEGER NOT NULL DEFAULT 0,
    raw_input                INTEGER,
    raw_cache_read           INTEGER,
    raw_cache_write          INTEGER,
    raw_cache_creation_input INTEGER,
    raw_output               INTEGER,
    raw_total                INTEGER,
    estimate_eligible        INTEGER NOT NULL DEFAULT 0,
    service                  TEXT    NOT NULL DEFAULT 'unknown',
    media_input              INTEGER NOT NULL DEFAULT 0,
    images                   INTEGER NOT NULL DEFAULT 0,
    characters               INTEGER NOT NULL DEFAULT 0,
    seconds                  REAL    NOT NULL DEFAULT 0,
    searches                 INTEGER NOT NULL DEFAULT 0,
    resolution               TEXT    NOT NULL DEFAULT ''
);

INSERT INTO model_calls_next (
    id, at_ms, conversation_id, runtime, runtime_id, model,
    purpose, stream, failed, status_code, error_kind, error,
    finish_reason, input, cache_read, cache_write, output, cost_usd,
    duration_ms, ttft_ms, request_bytes, messages, tools, tool_schema_bytes,
    output_estimated, model_ms, cost_estimated, raw_input, raw_cache_read, raw_cache_write,
    raw_cache_creation_input, raw_output, raw_total, estimate_eligible, service, media_input,
    images, characters, seconds, searches, resolution)
SELECT
    id, at_ms, conversation_id, runtime, runtime_id, model,
    purpose, stream, failed, status_code, error_kind, error,
    finish_reason, input, cache_read, cache_write, output, cost_usd,
    duration_ms, ttft_ms, request_bytes, messages, tools, tool_schema_bytes,
    output_estimated, model_ms, cost_estimated, raw_input, raw_cache_read, raw_cache_write,
    raw_cache_creation_input, raw_output, raw_total, estimate_eligible, service, media_input,
    images, characters, seconds, searches, resolution
FROM model_calls;
DROP TABLE model_calls;
ALTER TABLE model_calls_next RENAME TO model_calls;
CREATE INDEX model_calls_at ON model_calls (at_ms);
CREATE INDEX model_calls_conversation ON model_calls (conversation_id, at_ms);
