-- Off per channel (ADR-0015 §1, #447): the channels a contact is Off on, as a
-- JSON list. Every stored contact starts with none, so nobody's answer changes.
ALTER TABLE contacts ADD COLUMN off_channels TEXT NOT NULL DEFAULT '[]';
-- The owner can be Off from this version on. Before it an owner row was always
-- read as On, whatever it stored, so a stored Off keeps meaning On.
UPDATE contacts SET enabled = 1 WHERE policy = 'owner' AND enabled = 0;
