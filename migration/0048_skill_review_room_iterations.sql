-- Per-source-room review cadence (#97): the scope row's iterations counted
-- whichever room triggered last, so rooms overwrote each other's progress.
-- Counting now lives per (scope, source_room): a finished turn adds its own
-- tool calls to its own room's counter, any room crossing the cadence may
-- claim the scope's one pass, and the pass resets only the room it reviewed.
-- Live rows carry iterations = 0 today (verified on the owner's database),
-- so dropping the column loses nothing; the file comment records that rather
-- than inventing an attribution.
CREATE TABLE skill_review_room_iterations (
    scope            TEXT NOT NULL,
    source_room      TEXT NOT NULL,
    iterations       INTEGER NOT NULL DEFAULT 0,
    last_reviewed_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (scope, source_room)
);

ALTER TABLE skill_review_state DROP COLUMN iterations;
