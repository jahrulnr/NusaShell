-- Per-project memory scope access (#293): existing projects keep memory
-- enabled in both scopes. A false value only gates agent-facing memory use
-- in that project's threads; the owner's stored memories stay intact.
ALTER TABLE projects ADD COLUMN memory_global_enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE projects ADD COLUMN memory_project_enabled INTEGER NOT NULL DEFAULT 1;
