-- Skill review cadence state (#83): one row per review scope — a project
-- id, or "conv:<id>" for a room outside any project. iterations counts the
-- source room's tool calls since the last finished pass; in_flight_until is
-- the cross-restart one-pass guard (a live claim blocks a second launch, an
-- expired one lets the next trigger retry). last_result is one of
-- applied | none | rejected | unavailable; last_change_id names the applied
-- change a pass produced, so the Skills page can link it.
CREATE TABLE skill_review_state (
    scope            TEXT PRIMARY KEY,
    label            TEXT NOT NULL DEFAULT '',
    iterations       INTEGER NOT NULL DEFAULT 0,
    last_pass_at     INTEGER NOT NULL DEFAULT 0,
    last_result      TEXT NOT NULL DEFAULT '',
    last_reason      TEXT NOT NULL DEFAULT '',
    last_change_id   TEXT NOT NULL DEFAULT '',
    room_id          TEXT NOT NULL DEFAULT '',
    in_flight_until  INTEGER NOT NULL DEFAULT 0
);
