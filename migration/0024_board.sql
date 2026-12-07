-- Project ticket boards. A ticket lives in exactly one project and carries
-- its human number beside its durable id; board_counters keeps the next
-- number so deleting a ticket never makes its number available again.
CREATE TABLE board_tickets (
    -- An explicit rowid keeps the full-text index's row references stable
    -- across VACUUM.
    seq             INTEGER PRIMARY KEY,
    id              TEXT    NOT NULL UNIQUE,
    project_id      TEXT    NOT NULL,
    number          INTEGER NOT NULL,
    title           TEXT    NOT NULL,
    body            TEXT    NOT NULL,
    kind            TEXT    NOT NULL,
    status          TEXT    NOT NULL,
    priority        TEXT    NOT NULL,
    labels          TEXT    NOT NULL DEFAULT '[]',
    assignee_kind   TEXT    NOT NULL DEFAULT '',
    assignee_id     TEXT    NOT NULL DEFAULT '',
    assignee_name   TEXT    NOT NULL DEFAULT '',
    reporter_kind   TEXT    NOT NULL,
    reporter_id     TEXT    NOT NULL DEFAULT '',
    reporter_name   TEXT    NOT NULL,
    blocked         INTEGER NOT NULL DEFAULT 0,
    blocked_reason  TEXT    NOT NULL DEFAULT '',
    owner_unread    INTEGER NOT NULL DEFAULT 0,
    archived_at     INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    UNIQUE (project_id, number)
);
CREATE INDEX board_tickets_project ON board_tickets (project_id, archived_at, updated_at);

-- Comments are immutable; evidence files ride on them as a JSON array of
-- stored-file records (id, name, media type, sha256, size).
CREATE TABLE board_comments (
    seq         INTEGER PRIMARY KEY,
    id          TEXT    NOT NULL UNIQUE,
    ticket_id   TEXT    NOT NULL,
    author_kind TEXT    NOT NULL,
    author_id   TEXT    NOT NULL DEFAULT '',
    author_name TEXT    NOT NULL,
    body        TEXT    NOT NULL,
    files       TEXT    NOT NULL DEFAULT '[]',
    created_at  INTEGER NOT NULL
);
CREATE INDEX board_comments_ticket ON board_comments (ticket_id, seq);

-- Activity is append-only audit for the ticket timeline and the source of
-- watcher wake lines. from_value/to_value avoid SQLite's FROM/TO keywords.
CREATE TABLE board_activity (
    seq         INTEGER PRIMARY KEY,
    ticket_id   TEXT    NOT NULL,
    actor_kind  TEXT    NOT NULL,
    actor_id    TEXT    NOT NULL DEFAULT '',
    actor_name  TEXT    NOT NULL,
    kind        TEXT    NOT NULL,
    field       TEXT    NOT NULL DEFAULT '',
    from_value  TEXT    NOT NULL DEFAULT '',
    to_value    TEXT    NOT NULL DEFAULT '',
    at          INTEGER NOT NULL
);
CREATE INDEX board_activity_ticket ON board_activity (ticket_id, seq);

-- A thread watches a ticket once; the composite key makes Watch idempotent.
CREATE TABLE board_watches (
    ticket_id       TEXT    NOT NULL,
    conversation_id TEXT    NOT NULL,
    created_at      INTEGER NOT NULL,
    PRIMARY KEY (ticket_id, conversation_id)
);
CREATE INDEX board_watches_conversation ON board_watches (conversation_id, ticket_id);

-- next is the next unassigned ticket number of the project. It moves only
-- forward, including when the highest-numbered ticket is deleted.
CREATE TABLE board_counters (
    project_id TEXT    PRIMARY KEY,
    next       INTEGER NOT NULL,
    deleted_at INTEGER NOT NULL DEFAULT 0
);

CREATE VIRTUAL TABLE board_tickets_fts USING fts5(
    title,
    body,
    content = 'board_tickets',
    content_rowid = 'seq',
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER board_tickets_fts_ai AFTER INSERT ON board_tickets BEGIN
    INSERT INTO board_tickets_fts (rowid, title, body) VALUES (new.seq, new.title, new.body);
END;

CREATE TRIGGER board_tickets_fts_ad AFTER DELETE ON board_tickets BEGIN
    INSERT INTO board_tickets_fts (board_tickets_fts, rowid, title, body) VALUES ('delete', old.seq, old.title, old.body);
END;

CREATE TRIGGER board_tickets_fts_au AFTER UPDATE OF title, body ON board_tickets BEGIN
    INSERT INTO board_tickets_fts (board_tickets_fts, rowid, title, body) VALUES ('delete', old.seq, old.title, old.body);
    INSERT INTO board_tickets_fts (rowid, title, body) VALUES (new.seq, new.title, new.body);
END;

CREATE VIRTUAL TABLE board_comments_fts USING fts5(
    body,
    content = 'board_comments',
    content_rowid = 'seq',
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER board_comments_fts_ai AFTER INSERT ON board_comments BEGIN
    INSERT INTO board_comments_fts (rowid, body) VALUES (new.seq, new.body);
END;

CREATE TRIGGER board_comments_fts_ad AFTER DELETE ON board_comments BEGIN
    INSERT INTO board_comments_fts (board_comments_fts, rowid, body) VALUES ('delete', old.seq, old.body);
END;

CREATE TRIGGER board_comments_fts_au AFTER UPDATE OF body ON board_comments BEGIN
    INSERT INTO board_comments_fts (board_comments_fts, rowid, body) VALUES ('delete', old.seq, old.body);
    INSERT INTO board_comments_fts (rowid, body) VALUES (new.seq, new.body);
END;
