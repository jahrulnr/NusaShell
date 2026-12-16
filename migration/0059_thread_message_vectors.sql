-- One embedding per indexed thread message, for meaning search over thread
-- history (#271). conversation_id '' seq -1 is the sentinel row that records
-- when the embedding role was first seen; it is never a message vector.
-- Vectors are little-endian float32, as the memory stores write them.
CREATE TABLE IF NOT EXISTS thread_message_vectors (
    conversation_id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    model TEXT NOT NULL,
    vector BLOB NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (conversation_id, seq)
);
CREATE INDEX IF NOT EXISTS thread_message_vectors_model ON thread_message_vectors (model);
