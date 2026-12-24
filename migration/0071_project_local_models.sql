-- Local models only, per project (#394): existing projects keep every
-- provider and agent they have. A true value keeps model calls that carry
-- the project's content on this machine; the rule is ADR-0021.
ALTER TABLE projects ADD COLUMN local_models_only INTEGER NOT NULL DEFAULT 0;
