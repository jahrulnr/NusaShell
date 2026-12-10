-- Off (ADR-0015 §1): a contact or group can be switched off without losing
-- what it configures. Off is not Blocked — the record stays, the assistant
-- just stops answering. A group also gets updated_at, so a save can tell a
-- stale edit from a fresh one.
ALTER TABLE contacts ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE contact_groups ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE contact_groups ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0;
UPDATE contact_groups SET updated_at = created_at;
