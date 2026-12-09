-- The guard is binary now (ADR-0015 §4): an escalation is a deny, and no owner resolution exists.
UPDATE guard_decisions SET decision = 'deny' WHERE decision = 'escalate';
ALTER TABLE guard_decisions DROP COLUMN resolution;
