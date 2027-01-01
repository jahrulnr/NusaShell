-- The exec sessions that are running now. A row goes when its session ends, so
-- the rows a starting server finds are the sessions the last one cut off: it
-- ends any process still alive and tells each thread. pid and process_start
-- stay empty for a process on an SSH machine.
CREATE TABLE exec_sessions (
    conversation_id TEXT    NOT NULL,
    session_id      INTEGER NOT NULL,
    label           TEXT    NOT NULL,
    wake            INTEGER NOT NULL,
    remote          INTEGER NOT NULL,
    pid             INTEGER NOT NULL,
    process_start   TEXT    NOT NULL,
    started_at      INTEGER NOT NULL,
    PRIMARY KEY (conversation_id, session_id)
);
