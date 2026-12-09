-- Turned-away senders carry the group's title as the channel last
-- reported it, so Settings → Contacts can name the group a request came
-- from instead of printing its chat id. Empty in a direct chat or when
-- the channel never named the group.
ALTER TABLE contact_requests ADD COLUMN chat_name TEXT NOT NULL DEFAULT '';
