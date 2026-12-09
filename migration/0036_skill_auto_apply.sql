-- Learned skills are applied by the loop and reverted by the owner. A patch
-- keeps the exact SKILL.md bytes it replaced, so a revert can put them back;
-- empty for a create and for rows applied before this file. reverted_at is
-- when the owner reverted an applied change, in unix milliseconds; 0 while it
-- stands.
ALTER TABLE skill_proposals ADD COLUMN previous_file TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_proposals ADD COLUMN reverted_at INTEGER NOT NULL DEFAULT 0;
-- Nothing waits for the owner any more: close every pending proposal as a
-- retirement, which holds no name and no refusal.
UPDATE skill_proposals
   SET status = 'dismissed',
       dismiss_reason = 'superseded: closed when learned skills began applying on their own',
       decided_open = 0,
       decided_at = CAST(strftime('%s', 'now') AS INTEGER) * 1000
 WHERE status = 'pending';
