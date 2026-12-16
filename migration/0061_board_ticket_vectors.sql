-- One embedding per live board ticket, for meaning search over the board
-- (#272). ticket_id is the ticket's id; the row's model decides whether it
-- is valid — a row for another model is re-embedded. Vectors are
-- little-endian float32, as the thread-message and memory stores write them.
CREATE TABLE IF NOT EXISTS board_ticket_vectors (
    ticket_id  TEXT    NOT NULL PRIMARY KEY,
    model      TEXT    NOT NULL,
    vector     BLOB    NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS board_ticket_vectors_model ON board_ticket_vectors (model);
