-- Existing fusions retain the conservative five-minute target and the
-- progress-capable behavior. The target is in whole minutes.
ALTER TABLE fusions ADD COLUMN wait_target_minutes INTEGER NOT NULL DEFAULT 5;
ALTER TABLE fusions ADD COLUMN wait_unlimited_with_progress INTEGER NOT NULL DEFAULT 1;
