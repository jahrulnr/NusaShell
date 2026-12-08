-- A ticket's description carries its own attachments, stored the way a
-- comment's are: a JSON array of stored-file records (id, name, media type,
-- sha256, size).
ALTER TABLE board_tickets ADD COLUMN files TEXT NOT NULL DEFAULT '[]';
