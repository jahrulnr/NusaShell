-- Access policies are named, reusable grant sets a contact's policy id or
-- a group's ceiling points at (ADR-0015 §2). The built-ins (owner, trusted,
-- guest, blocked) live in code; this table holds the owner-defined ones.
-- contacts.access_override is the contact's per-field deviation from its
-- policy: {} inherits everything.
CREATE TABLE access_policies (
    id    TEXT PRIMARY KEY,
    rules TEXT NOT NULL CHECK (json_valid(rules))
);

ALTER TABLE contacts ADD COLUMN access_override TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(access_override));
