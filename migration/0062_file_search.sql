-- Per-folder consent for meaning search over workspace files (#273), and
-- the chunk vectors it unlocks. root is the normalised absolute path of
-- the folder; a missing consent row means off — nothing is embedded until
-- the owner checks the folder. file_chunk_vectors holds one row per
-- embedded chunk: path and line span locate the passage, file_hash and
-- model decide whether the row is still valid, and the vector is
-- little-endian float32, as the thread-message, board-ticket, and memory
-- stores write them.
CREATE TABLE IF NOT EXISTS file_search_consent (
    root    TEXT PRIMARY KEY,
    enabled INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS file_chunk_vectors (
    root       TEXT    NOT NULL,
    path       TEXT    NOT NULL,
    start_line INTEGER NOT NULL,
    end_line   INTEGER NOT NULL,
    file_hash  TEXT    NOT NULL,
    model      TEXT    NOT NULL,
    vector     BLOB    NOT NULL,
    PRIMARY KEY (root, path, start_line)
);
CREATE INDEX IF NOT EXISTS file_chunk_vectors_model ON file_chunk_vectors (root, model);
