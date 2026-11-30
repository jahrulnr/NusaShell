-- Fusions: a lead and a sidekick paired in one thread. Each side is an agent
-- (agent_id, with the model it reports in agent_model) or a provider route
-- (provider_id + model_id); exactly one of the two forms is set per side.
-- sidekick_effort rides a provider sidekick only.
CREATE TABLE fusions (
    id                   TEXT    PRIMARY KEY,
    name                 TEXT    NOT NULL,
    description          TEXT    NOT NULL DEFAULT '',
    lead_agent_id        TEXT    NOT NULL DEFAULT '',
    lead_agent_model     TEXT    NOT NULL DEFAULT '',
    lead_provider_id     TEXT    NOT NULL DEFAULT '',
    lead_model_id        TEXT    NOT NULL DEFAULT '',
    sidekick_agent_id    TEXT    NOT NULL DEFAULT '',
    sidekick_agent_model TEXT    NOT NULL DEFAULT '',
    sidekick_provider_id TEXT    NOT NULL DEFAULT '',
    sidekick_model_id    TEXT    NOT NULL DEFAULT '',
    sidekick_effort      TEXT    NOT NULL DEFAULT '',
    created_at           INTEGER NOT NULL,
    updated_at           INTEGER NOT NULL
);
