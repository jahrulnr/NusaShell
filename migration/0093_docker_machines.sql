-- Docker machines: what containers are made from, the containers threads work
-- in, and which Docker is used. settings is JSON (folder, limits, internet,
-- setup command, variables, names of secrets); the secrets' values live in the
-- vault. build is JSON: the last image that worked and the last failure.
CREATE TABLE docker_templates (
    id           TEXT    PRIMARY KEY,
    name         TEXT    NOT NULL,
    dockerfile   TEXT    NOT NULL,
    image        TEXT    NOT NULL,
    settings     TEXT    NOT NULL,
    build        TEXT    NOT NULL,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);

-- A container keeps the settings and image it was made with. made says Docker
-- was asked for it once, so one Docker does not have was deleted by somebody.
CREATE TABLE docker_containers (
    id           TEXT    PRIMARY KEY,
    name         TEXT    NOT NULL,
    template_id  TEXT    NOT NULL,
    endpoint     TEXT    NOT NULL,
    image        TEXT    NOT NULL,
    settings     TEXT    NOT NULL,
    setup        TEXT    NOT NULL,
    setup_log    TEXT    NOT NULL,
    made         INTEGER NOT NULL,
    created_at   INTEGER NOT NULL,
    used_at      INTEGER NOT NULL
);

-- endpoint: the Docker the owner chose. install: an installation that goes on
-- after a restart.
CREATE TABLE docker_state (
    name  TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
