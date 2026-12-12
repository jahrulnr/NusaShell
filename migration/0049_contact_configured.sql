-- Configured (ADR-0015 §1): a contact or group records whether the owner ever
-- saved it. An imported default the owner never opened stays 0, so unlinking
-- its channel can forget it; anything the owner saved is 1 and is never
-- forgotten. A row that does not say otherwise counts as the owner's.
ALTER TABLE contacts ADD COLUMN configured INTEGER NOT NULL DEFAULT 1;
ALTER TABLE contact_groups ADD COLUMN configured INTEGER NOT NULL DEFAULT 1;
