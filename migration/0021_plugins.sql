-- Plugins installed from other harnesses' packages. The files live under
-- <storage>/plugins/cache; this row is identity, source, and state.
CREATE TABLE plugins (
    id           TEXT    PRIMARY KEY, -- name@marketplace
    version      TEXT    NOT NULL,
    source       TEXT    NOT NULL,    -- JSON PluginSource
    install_path TEXT    NOT NULL,    -- relative to <storage>/plugins
    enabled      INTEGER NOT NULL DEFAULT 0,
    installed_at INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);
