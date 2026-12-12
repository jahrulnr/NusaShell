-- Automations can run on a fusion: the automation's thread leads the pair,
-- and each run resolves the fusion's lead side at send time. The id is the
-- configured evidence a failed run names; deleting the fusion leaves it
-- here, so no foreign key.
ALTER TABLE automations ADD COLUMN fusion_id TEXT NOT NULL DEFAULT '';
