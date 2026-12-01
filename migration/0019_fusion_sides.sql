-- Each side of a fusion runs with its own settings, which the fusion owns:
-- a provider side takes a reasoning effort (lead_effort, sidekick_effort;
-- empty = the model's configured one), and an agent side takes its session
-- options as a JSON [{id, value}] list in apply order (lead_options,
-- sidekick_options; empty = none).
ALTER TABLE fusions ADD COLUMN lead_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE fusions ADD COLUMN lead_options TEXT NOT NULL DEFAULT '';
ALTER TABLE fusions ADD COLUMN sidekick_options TEXT NOT NULL DEFAULT '';
