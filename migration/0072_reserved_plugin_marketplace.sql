-- `nusashell-recommended` is the marketplace that ships with NusaShell. It is
-- read from the app itself and is never stored, so a row an owner added under
-- that name could no longer be listed, refreshed, or removed. Plugins installed
-- from it keep their files, their settings, and their recorded source.
DELETE FROM plugin_marketplaces WHERE name = 'nusashell-recommended';
