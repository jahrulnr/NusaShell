-- Chat intake (ADR-0015 §7): each channel's rule for a message that arrives while its room is busy.
ALTER TABLE contact_channel_rules ADD COLUMN intake TEXT NOT NULL DEFAULT 'queue' CHECK (intake IN ('queue','steer'));
