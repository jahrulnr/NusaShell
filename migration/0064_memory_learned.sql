-- The owner's learned profile: traits and style the nightly memory pass
-- keeps from the owner's own messages, each line with the owner words it
-- came from. Kinds are 'about' (who the owner is) and 'style' (how the
-- assistant should talk with them). No decay: a line stays until the
-- owner deletes it or a later pass updates or drops it.
CREATE TABLE IF NOT EXISTS memory_learned (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('about','style')),
    text TEXT NOT NULL,
    evidence TEXT NOT NULL,
    evidence_message_id TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS memory_learned_kind ON memory_learned (kind, updated_at);
-- learned_style opts a persona into the learned style block. The shipped
-- default persona has it on; the other builtins and owner-made personas
-- do not. The UPDATE keeps a released 'default' row on the shipped
-- behaviour; builtins without a row read the shipped definition instead.
ALTER TABLE personas ADD COLUMN learned_style INTEGER NOT NULL DEFAULT 0;
UPDATE personas SET learned_style = 1 WHERE id = 'default';
