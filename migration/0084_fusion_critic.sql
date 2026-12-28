-- An optional third side of a fusion (#460): a read-only critic that reviews
-- the lead's plan and the finished change. The columns mirror the other
-- sides; all empty means the fusion has no critic, which is what every
-- existing fusion gets.
ALTER TABLE fusions ADD COLUMN critic_agent_id TEXT NOT NULL DEFAULT '';
ALTER TABLE fusions ADD COLUMN critic_agent_model TEXT NOT NULL DEFAULT '';
ALTER TABLE fusions ADD COLUMN critic_provider_id TEXT NOT NULL DEFAULT '';
ALTER TABLE fusions ADD COLUMN critic_model_id TEXT NOT NULL DEFAULT '';
ALTER TABLE fusions ADD COLUMN critic_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE fusions ADD COLUMN critic_options TEXT NOT NULL DEFAULT '';
