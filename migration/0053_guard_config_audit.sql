-- The guard audit log also records configuration changes (ticket #126):
-- kind separates a checkpoint decision from an owner change to a policy's,
-- contact's, or group's guard; a change row carries the actor, the scope,
-- the before/after checkpoint sets, and whether a guard model was assigned
-- at that moment. Every column defaults, so the decisions already stored
-- keep their meaning and read as kind 'decision'.
ALTER TABLE guard_decisions ADD COLUMN kind TEXT NOT NULL DEFAULT 'decision'
    CHECK (kind IN ('decision','change'));
ALTER TABLE guard_decisions ADD COLUMN actor TEXT NOT NULL DEFAULT '';
ALTER TABLE guard_decisions ADD COLUMN scope_kind TEXT NOT NULL DEFAULT '';
ALTER TABLE guard_decisions ADD COLUMN scope_id TEXT NOT NULL DEFAULT '';
ALTER TABLE guard_decisions ADD COLUMN checkpoints_before TEXT NOT NULL DEFAULT '';
ALTER TABLE guard_decisions ADD COLUMN checkpoints_after TEXT NOT NULL DEFAULT '';
ALTER TABLE guard_decisions ADD COLUMN guard_assigned INTEGER NOT NULL DEFAULT 0;
