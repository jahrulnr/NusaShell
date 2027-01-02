-- Model combos (ADR-0028): an ordered list of models that stand in for each
-- other. members is a JSON array, first to last; each entry names a provider
-- and a model with an optional effort, or an agent with its model and session
-- options. mode is ordered, round_robin, or random.
CREATE TABLE combos (
    id          TEXT    PRIMARY KEY,
    name        TEXT    NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    mode        TEXT    NOT NULL,
    members     TEXT    NOT NULL,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
