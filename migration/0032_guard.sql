-- The guard (ADR-0015 §4): its audit log, the guard block backfilled
-- onto stored owner-defined policies, and each group's checkpoint
-- toggles. A contact's access_override needs no column: an absent guard
-- block there inherits the policy's, as every other field does.
CREATE TABLE guard_decisions (
    id              TEXT    PRIMARY KEY,
    at_ms           INTEGER NOT NULL,
    conversation_id TEXT    NOT NULL DEFAULT '',
    channel         TEXT    NOT NULL DEFAULT '',
    contact_id      TEXT    NOT NULL DEFAULT '',
    contact_name    TEXT    NOT NULL DEFAULT '',
    checkpoint      TEXT    NOT NULL,
    decision        TEXT    NOT NULL,
    reason          TEXT    NOT NULL DEFAULT '',
    failed          INTEGER NOT NULL DEFAULT 0,
    latency_ms      INTEGER NOT NULL DEFAULT 0,
    input_tokens    INTEGER NOT NULL DEFAULT 0,
    output_tokens   INTEGER NOT NULL DEFAULT 0,
    model           TEXT    NOT NULL DEFAULT '',
    resolution      TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX guard_decisions_at ON guard_decisions (at_ms DESC);
CREATE INDEX guard_decisions_contact ON guard_decisions (contact_id, at_ms DESC);

-- Owner-defined policies stored before the guard existed guard every checkpoint, like the non-owner built-ins.
UPDATE access_policies
SET rules = json_set(rules, '$.guard', json('{"input":true,"tool":true,"reply":true}'))
WHERE json_type(rules, '$.guard') IS NULL;

ALTER TABLE contact_groups ADD COLUMN guard TEXT NOT NULL
    DEFAULT '{"input":true,"tool":true,"reply":true}' CHECK (json_valid(guard));
