-- Per-contact and per-group brief and serving model (ADR-0015 phase 3).
-- The brief is the owner's free-text register note the model reads at
-- request time; it is stored here, rendered per turn, and never written
-- into message history. The model is a ServingModel JSON document: an
-- agent id, or a provider and model pair; '{}' is "not set" and falls
-- back to the Chat channels model.
ALTER TABLE contacts ADD COLUMN brief TEXT NOT NULL DEFAULT '';
ALTER TABLE contacts ADD COLUMN model TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(model));
ALTER TABLE contact_groups ADD COLUMN brief TEXT NOT NULL DEFAULT '';
ALTER TABLE contact_groups ADD COLUMN model TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(model));
