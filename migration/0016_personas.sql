-- Personas: standing instructions plus an optional model and effort a room
-- switches to when the owner picks it. A built-in persona (default, agent,
-- creator, researcher) ships in the binary; a row with its id is the owner's
-- rewrite of it, and deleting that row resets it. Any other id is a persona
-- the owner made. The suggested model is either an agent (agent_id, with the
-- model it reports in agent_model) or a provider route (provider_id +
-- model_id); all empty = no suggestion.
CREATE TABLE personas (
    id           TEXT    PRIMARY KEY,
    name         TEXT    NOT NULL,
    icon         TEXT    NOT NULL DEFAULT '',
    description  TEXT    NOT NULL DEFAULT '',
    instructions TEXT    NOT NULL DEFAULT '',
    agent_id     TEXT    NOT NULL DEFAULT '',
    agent_model  TEXT    NOT NULL DEFAULT '',
    provider_id  TEXT    NOT NULL DEFAULT '',
    model_id     TEXT    NOT NULL DEFAULT '',
    effort       TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);
