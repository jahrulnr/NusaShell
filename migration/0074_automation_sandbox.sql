-- Sandboxed runs, per automation (#395): existing automations keep running
-- unconfined. A true value confines every run to the automation's project
-- folders (ADR-0019 §8); the room the run opens carries the mark.
ALTER TABLE automations ADD COLUMN sandboxed INTEGER NOT NULL DEFAULT 0;
