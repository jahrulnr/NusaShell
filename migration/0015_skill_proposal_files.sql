-- Exact-file edits of pending skill proposals. original_digest is the digest of
-- the rendered file as admitted and never changes; current_file holds the
-- owner's exact edited bytes (empty until the first edit); current_digest is
-- the compare-and-swap token PATCH and accept both check; accepted_digest is
-- the digest the accept recorded. Rows written before exact-file editing have
-- no digest to reconstruct here, so the columns permit emptiness on old rows;
-- every new admission stamps them through the application.
ALTER TABLE skill_proposals ADD COLUMN original_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_proposals ADD COLUMN current_file TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_proposals ADD COLUMN current_digest TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_proposals ADD COLUMN accepted_digest TEXT NOT NULL DEFAULT '';
