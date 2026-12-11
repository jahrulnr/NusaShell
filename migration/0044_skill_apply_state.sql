-- Write-ahead apply state (#82): a change's pre-image and its "applying"
-- marker are stored before the first filesystem write, so a crash mid-write
-- leaves a row startup recovery can settle instead of a pending row with no
-- pre-image and debris no pass ever saw. An applying row is still open — its
-- decision has not committed — so the one-open-per-name index must cover it
-- beside pending, or a second proposal for the same name could be admitted
-- while the first is mid-write. SQLite cannot alter an index's WHERE clause,
-- so the index is rebuilt; the table itself is untouched.
DROP INDEX skill_proposals_one_pending;
CREATE UNIQUE INDEX skill_proposals_one_pending ON skill_proposals (name) WHERE status IN ('pending', 'applying');
