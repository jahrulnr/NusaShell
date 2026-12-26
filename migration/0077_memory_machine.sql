-- The machine a memory is about (#434): 'shared' holds everywhere,
-- 'local' on the computer NusaShell runs on, 'ssh:<target id>' on one SSH
-- machine. Until now every thread ran locally, so what a memory says about
-- the work is about this computer; who the owner is and how they work
-- holds everywhere.
ALTER TABLE memories ADD COLUMN machine TEXT NOT NULL DEFAULT 'shared';
UPDATE memories SET machine = 'local' WHERE type IN ('project', 'reference');
DROP INDEX memories_live_name;
CREATE UNIQUE INDEX memories_live_name ON memories (scope, machine, name) WHERE status <> 'archived';
CREATE INDEX memories_machine ON memories (machine);

ALTER TABLE memory_proposals ADD COLUMN machine TEXT NOT NULL DEFAULT 'shared';
UPDATE memory_proposals SET machine = COALESCE(
    (SELECT m.machine FROM memories m WHERE m.id = memory_proposals.target_id),
    CASE WHEN type IN ('project', 'reference') THEN 'local' ELSE 'shared' END);
DROP INDEX memory_proposals_key;
CREATE INDEX memory_proposals_key ON memory_proposals (scope, machine, name, op);
