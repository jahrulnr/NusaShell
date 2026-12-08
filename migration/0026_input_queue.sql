-- ADR-0006 durable input acceptance: one row per accepted owner input,
-- FIFO-ordered inside a room incarnation (room_id + room_generation),
-- deduplicated by the caller's input_id. Terminal records keep their
-- dedupe identity (input_id + payload_hash) but drop the body; rows are
-- pruned after the 24h tombstone window.
CREATE TABLE input_queue (
    seq             INTEGER PRIMARY KEY,
    input_id        TEXT    NOT NULL UNIQUE,
    room_id         TEXT    NOT NULL,
    room_generation TEXT    NOT NULL,
    origin          TEXT    NOT NULL,
    target_turn_id  TEXT    NOT NULL DEFAULT '',
    room_seq        INTEGER NOT NULL,
    text            TEXT    NOT NULL,
    payload         TEXT    NOT NULL DEFAULT '',
    attachments     TEXT    NOT NULL DEFAULT '[]',
    payload_hash    TEXT    NOT NULL,
    accepted_at     INTEGER NOT NULL,
    status          TEXT    NOT NULL,
    claim_id        TEXT    NOT NULL DEFAULT '',
    claim_at        INTEGER NOT NULL DEFAULT 0,
    held_at         INTEGER NOT NULL DEFAULT 0,
    hold_reason     TEXT    NOT NULL DEFAULT '',
    resolved_at     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX input_queue_room ON input_queue (room_id, room_generation, status, room_seq);
CREATE INDEX input_queue_prune ON input_queue (status, resolved_at);
