-- The guard is a decision model now (ADR-0015 §4): its pick carries a confidence the audit row keeps beside the verdict.
ALTER TABLE guard_decisions ADD COLUMN confidence REAL NOT NULL DEFAULT 0;
