-- Blocked-by links between tickets (#167). One row is one "waiting ticket is
-- blocked by blocker ticket" edge; rows are kept when the blocker completes —
-- completion only changes whether the edge still blocks, so the link history
-- stays readable. Both keys are the durable ticket ids; the human number is
-- resolved at read time. created_by_* records who drew the edge.
CREATE TABLE board_ticket_blockers (
    blocked_ticket_id  TEXT    NOT NULL REFERENCES board_tickets (id),
    blocker_ticket_id  TEXT    NOT NULL REFERENCES board_tickets (id),
    created_by_kind    TEXT    NOT NULL DEFAULT '',
    created_by_id      TEXT    NOT NULL DEFAULT '',
    created_by_name    TEXT    NOT NULL DEFAULT '',
    created_at         INTEGER NOT NULL,
    PRIMARY KEY (blocked_ticket_id, blocker_ticket_id),
    CHECK (blocked_ticket_id <> blocker_ticket_id)
);
CREATE INDEX board_ticket_blockers_blocker ON board_ticket_blockers (blocker_ticket_id);
