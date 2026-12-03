-- Non-sensitive user-config values for installed plugins. Sensitive values
-- live in the secret store, never in this row.
ALTER TABLE plugins ADD COLUMN config TEXT NOT NULL DEFAULT '{}';
