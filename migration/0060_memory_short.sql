-- The owner's short memory: the topics they have been working on lately,
-- weighted by how often they come up. The nightly memory pass maintains
-- it; see docs/memory.md.
CREATE TABLE memory_short_topics (
    id         TEXT    PRIMARY KEY,
    label      TEXT    NOT NULL,
    summary    TEXT    NOT NULL,
    weight     REAL    NOT NULL,
    days_seen  INTEGER NOT NULL DEFAULT 0,
    -- The local date (YYYY-MM-DD) the topic last came up in a pass; '' = never.
    last_seen  TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX memory_short_topics_weight ON memory_short_topics (weight DESC);
