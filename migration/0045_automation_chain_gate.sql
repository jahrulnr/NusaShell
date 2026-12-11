-- Automation chains, post-run gate, and quiet runs (#77): an automation may
-- hand a successful run's final reply to one successor (`next_id`), a
-- `changed` gate suppresses only the reply's effect — the chat notification
-- and the chain — when the text matches the previous completed run, and a
-- quiet automation sends no chat message on success. The gate is evaluated
-- after the model call, so the run row keeps its completed status and marks
-- the suppression instead: `skipped` for the gate, `quiet` for the flag,
-- `final_hash` for the next comparison's baseline, and the cause/next run
-- ids that link a chain's rows both ways. Every column defaults to the
-- pre-feature behavior, so existing rows need no rewrite.
ALTER TABLE automations ADD COLUMN next_id     TEXT    NOT NULL DEFAULT '';
ALTER TABLE automations ADD COLUMN gate_when   TEXT    NOT NULL DEFAULT '';
ALTER TABLE automations ADD COLUMN quiet       INTEGER NOT NULL DEFAULT 0;

ALTER TABLE automation_runs ADD COLUMN quiet        INTEGER NOT NULL DEFAULT 0;
ALTER TABLE automation_runs ADD COLUMN skipped      INTEGER NOT NULL DEFAULT 0;
ALTER TABLE automation_runs ADD COLUMN final_hash   TEXT    NOT NULL DEFAULT '';
ALTER TABLE automation_runs ADD COLUMN cause_run_id TEXT    NOT NULL DEFAULT '';
ALTER TABLE automation_runs ADD COLUMN next_run_id  TEXT    NOT NULL DEFAULT '';
