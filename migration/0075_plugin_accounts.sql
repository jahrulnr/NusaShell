-- Accounts of account-scoped plugins (#432): one row per named account,
-- config holds the declared non-sensitive settings only, and password_ref
-- is the opaque vault key — plaintext never reaches this table.
CREATE TABLE plugin_accounts (
  plugin_id TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
  id TEXT NOT NULL,
  config TEXT NOT NULL CHECK (json_valid(config)),
  password_ref TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (plugin_id, id)
);

-- Email 1.0.0 shipped in NusaShell 0.2.1. Move its metadata to main and
-- point to the existing vault entry; the vault value never enters SQLite.
INSERT INTO plugin_accounts (plugin_id, id, config, password_ref)
SELECT id, 'main', config, 'plugin/email@nusashell-recommended/password'
FROM plugins
WHERE id = 'email@nusashell-recommended'
  AND json_extract(source, '$.kind') = 'builtin'
  AND version = '1.0.0';

UPDATE plugins SET config = '{}'
WHERE id = 'email@nusashell-recommended'
  AND EXISTS (SELECT 1 FROM plugin_accounts WHERE plugin_id = plugins.id AND id = 'main');
