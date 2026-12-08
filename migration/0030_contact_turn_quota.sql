CREATE TABLE contact_turn_usage (
    actor TEXT NOT NULL,
    day TEXT NOT NULL,
    turns INTEGER NOT NULL CHECK (turns >= 0),
    PRIMARY KEY (actor, day)
);
