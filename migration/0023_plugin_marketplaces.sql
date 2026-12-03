-- Plugin marketplaces fetched into <storage>/plugins/marketplaces. Entries are
-- re-read from disk on hydration; this row is identity, origin, and freshness.
CREATE TABLE plugin_marketplaces (
    name         TEXT    PRIMARY KEY,
    source       TEXT    NOT NULL, -- JSON PluginSource
    install_path TEXT    NOT NULL, -- relative to <storage>/plugins
    revision     TEXT    NOT NULL DEFAULT '',
    added_at     INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);
