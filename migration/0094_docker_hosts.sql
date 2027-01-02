-- Dockers on other computers, and which one a template's images and
-- containers go to. machine_id is a saved SSH machine, and address is then a
-- socket path on it; without one, address is how Docker is reached. certs is a
-- folder on this computer: the certificates stay in it.
CREATE TABLE docker_hosts (
    id          TEXT    PRIMARY KEY,
    name        TEXT    NOT NULL,
    machine_id  TEXT    NOT NULL,
    address     TEXT    NOT NULL,
    certs       TEXT    NOT NULL,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

-- host_id is empty for the Docker of this computer.
ALTER TABLE docker_templates ADD COLUMN host_id TEXT NOT NULL DEFAULT '';
