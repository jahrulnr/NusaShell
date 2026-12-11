-- Multi-file skill manifests (#82): a learned skill is SKILL.md plus
-- supporting files under references/, templates/, and scripts/. files is the
-- manifest the change wrote — JSON [{path,content}] — and previous_files is
-- the supporting-file pre-image a patch keeps so a revert can restore it,
-- in the same shape. Rows from before manifests carry '' in both, which reads
-- as a SKILL.md-only skill exactly as they were written.
ALTER TABLE skill_proposals ADD COLUMN files TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_proposals ADD COLUMN previous_files TEXT NOT NULL DEFAULT '';
