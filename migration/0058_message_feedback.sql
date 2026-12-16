-- A reply's rating by the owner: like or dislike, with an optional reason.
-- processed_at stays 0 until the nightly memory pass has read the reason.
CREATE TABLE message_feedback (
    conversation_id TEXT    NOT NULL,
    message_id      TEXT    NOT NULL,
    verdict         TEXT    NOT NULL CHECK (verdict IN ('like', 'dislike')),
    reason          TEXT    NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    processed_at    INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (conversation_id, message_id)
);
CREATE INDEX message_feedback_pending ON message_feedback (processed_at) WHERE processed_at = 0 AND reason <> '';

-- The nightly memory pass keeps one state row. attempted_day is the local
-- day (YYYY-MM-DD) of the last attempt; last_ok_at is when the last pass
-- that ran finished (Unix ms, 0 = never). Written by the pass, not here.
CREATE TABLE memory_maintenance (
    id            INTEGER PRIMARY KEY CHECK (id = 1),
    attempted_day TEXT    NOT NULL DEFAULT '',
    attempted_at  INTEGER NOT NULL DEFAULT 0,
    last_ok_at    INTEGER NOT NULL DEFAULT 0,
    last_status   TEXT    NOT NULL DEFAULT 'never' CHECK (last_status IN ('never', 'ok', 'skipped', 'failed')),
    last_error    TEXT    NOT NULL DEFAULT ''
);
INSERT INTO memory_maintenance (id) VALUES (1);
