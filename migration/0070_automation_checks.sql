-- Pre-run checks for repeating automations (#393): a cheap TCP or URL check
-- that runs before the model and decides whether a due firing starts a run.
-- The definition lives on the automation; an empty check_kind means no check,
-- so existing rows keep starting every run.
ALTER TABLE automations ADD COLUMN check_kind    TEXT NOT NULL DEFAULT '';
ALTER TABLE automations ADD COLUMN check_target  TEXT NOT NULL DEFAULT '';
ALTER TABLE automations ADD COLUMN check_when    TEXT NOT NULL DEFAULT '';
ALTER TABLE automations ADD COLUMN check_pattern TEXT NOT NULL DEFAULT '';

-- Where the last check stood. It is not part of the automation's row, so a
-- check never touches the owner's edit guard (updated_at, version) and an
-- edit never overwrites a baseline. check_key names the exact definition the
-- state belongs to: state of another definition reads as "not checked yet".
CREATE TABLE automation_check_state (
    automation_id TEXT    NOT NULL PRIMARY KEY REFERENCES automations (id) ON DELETE CASCADE,
    check_key     TEXT    NOT NULL,
    status        TEXT    NOT NULL,
    detail        TEXT    NOT NULL DEFAULT '',
    baseline      TEXT    NOT NULL DEFAULT '',
    checked_at    INTEGER NOT NULL
);
