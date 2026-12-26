-- How NusaShell signs in to an SSH machine (#441): local, private_key, or
-- password. The key and password themselves live in the secrets vault.
ALTER TABLE ssh_targets ADD COLUMN auth TEXT NOT NULL DEFAULT 'local';
