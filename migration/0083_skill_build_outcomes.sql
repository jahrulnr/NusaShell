-- What a skill builder room's submissions came to (#484). One row per room,
-- written when skill_manage answers a create; a room with no row submitted
-- nothing. It is not in the room's meta.json because the running turn
-- rewrites that record from its own copy.
CREATE TABLE skill_build_outcomes (
    room_id    TEXT    PRIMARY KEY,
    result     TEXT    NOT NULL CHECK (result IN ('installed', 'refused')),
    skill      TEXT    NOT NULL,
    reason     TEXT    NOT NULL DEFAULT '',
    change_id  TEXT    NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL
);
