-- Project instructions (#58): the owner's standing guidance for every thread
-- in the project. Empty means none; existing projects start empty.
ALTER TABLE projects ADD COLUMN instructions TEXT NOT NULL DEFAULT '';
