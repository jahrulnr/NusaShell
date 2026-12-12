-- Merge and delete proposals (#161): a merge consolidates several learned
-- skills into the survivor it names and removes the rest; a delete removes
-- one. sources is the JSON record of what the change removes — for a merge
-- every source but the survivor, for a delete the skill itself — each with
-- the name, manifest digest, and SKILL.md path it was read at, plus the
-- pre-image apply records before the filesystem write so a revert restores
-- it byte for byte. Rows from before these ops carry '' and read as no
-- sources, which is exactly what create and patch proposals are.
ALTER TABLE skill_proposals ADD COLUMN sources TEXT NOT NULL DEFAULT '';
