-- Channel replies (ADR-0015 §9): whether a chat gets only a turn's final reply or also what the assistant says while it works.
ALTER TABLE contact_channel_rules ADD COLUMN replies TEXT NOT NULL DEFAULT 'final' CHECK (replies IN ('final','progress'));
