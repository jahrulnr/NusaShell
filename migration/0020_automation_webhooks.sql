-- A webhook automation fires when an outside service posts to its hook, not
-- on a clock: schedule_kind 'webhook'. events is its filter, a JSON array of
-- "event" or "event.action" names; '' takes every event. A run records the
-- event that fired it; '' for a scheduled or manual run.
ALTER TABLE automations ADD COLUMN events TEXT NOT NULL DEFAULT '';
ALTER TABLE automation_runs ADD COLUMN event TEXT NOT NULL DEFAULT '';
