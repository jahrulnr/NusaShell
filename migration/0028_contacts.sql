-- Contacts replace the channels' allowlists and owner ids (ADR-0015). A
-- contact is one person; an identity is that person's address on one
-- channel (a WhatsApp JID without its device part, a Telegram user id), and
-- belongs to one contact at most.
CREATE TABLE contacts (
    id         TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL,
    notes      TEXT    NOT NULL DEFAULT '',
    -- owner, trusted, guest, or blocked.
    policy     TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
-- There is one owner.
CREATE UNIQUE INDEX contacts_one_owner ON contacts (policy) WHERE policy = 'owner';

CREATE TABLE contact_identities (
    channel     TEXT NOT NULL,
    external_id TEXT NOT NULL,
    contact_id  TEXT NOT NULL REFERENCES contacts (id) ON DELETE CASCADE,
    PRIMARY KEY (channel, external_id)
);
CREATE INDEX contact_identities_contact ON contact_identities (contact_id);

-- A group the assistant may answer in. Its members resolve to their own
-- contacts; ceiling bounds them (enforced from ADR-0015 phase 2) and
-- member_default admits a member who is not a contact.
CREATE TABLE contact_groups (
    channel        TEXT    NOT NULL,
    chat_id        TEXT    NOT NULL,
    name           TEXT    NOT NULL DEFAULT '',
    ceiling        TEXT    NOT NULL,
    -- refuse, ask, or guest.
    member_default TEXT    NOT NULL,
    created_at     INTEGER NOT NULL,
    PRIMARY KEY (channel, chat_id)
);

-- What a direct chat from someone who is not a contact gets, per channel:
-- refuse, ask, or guest. No row is refuse.
CREATE TABLE contact_channel_rules (
    channel        TEXT PRIMARY KEY,
    unknown_sender TEXT NOT NULL
);

-- Senders recently turned away, so the owner can make one a contact.
CREATE TABLE contact_requests (
    channel     TEXT    NOT NULL,
    external_id TEXT    NOT NULL,
    chat_id     TEXT    NOT NULL DEFAULT '',
    name        TEXT    NOT NULL DEFAULT '',
    is_group    INTEGER NOT NULL DEFAULT 0,
    first_at    INTEGER NOT NULL,
    last_at     INTEGER NOT NULL,
    count       INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY (channel, external_id, chat_id)
);
CREATE INDEX contact_requests_last ON contact_requests (last_at DESC);

-- ---- Carry 0.1.9 settings forward ----
--
-- WhatsApp kept ownerNumber, allowedNumbers (digits, or "*"), and
-- allowedGroups (group JIDs); Telegram kept ownerUserId, allowedUserIds
-- (digits, or "*"), and allowedGroupIds. They become, in order: one owner
-- contact holding both owner ids; one trusted contact per allowed person; a
-- guest rule for "*"; a group record per allowed group and per group a room
-- is already linked to. Then the old keys leave the documents.

CREATE TEMP TABLE m_people (
    channel     TEXT NOT NULL,
    external_id TEXT NOT NULL,
    policy      TEXT NOT NULL,
    name        TEXT NOT NULL DEFAULT '',
    contact_id  TEXT,
    PRIMARY KEY (channel, external_id)
);

INSERT INTO m_people (channel, external_id, policy)
SELECT 'whatsapp', json_extract(document, '$.ownerNumber') || '@s.whatsapp.net', 'owner'
FROM channel_settings
WHERE channel = 'whatsapp' AND json_valid(document)
  AND coalesce(json_extract(document, '$.ownerNumber'), '') <> '';

INSERT INTO m_people (channel, external_id, policy)
SELECT 'telegram', json_extract(document, '$.ownerUserId'), 'owner'
FROM channel_settings
WHERE channel = 'telegram' AND json_valid(document)
  AND coalesce(json_extract(document, '$.ownerUserId'), '') <> '';

-- The owner's own id on an allowlist stays the owner's: OR IGNORE keeps the
-- first row.
INSERT OR IGNORE INTO m_people (channel, external_id, policy)
SELECT 'whatsapp', j.value || '@s.whatsapp.net', 'trusted'
FROM channel_settings s, json_each(s.document, '$.allowedNumbers') j
WHERE s.channel = 'whatsapp' AND json_valid(s.document) AND j.value <> '*' AND j.value <> '';

INSERT OR IGNORE INTO m_people (channel, external_id, policy)
SELECT 'telegram', j.value, 'trusted'
FROM channel_settings s, json_each(s.document, '$.allowedUserIds') j
WHERE s.channel = 'telegram' AND json_valid(s.document) AND j.value <> '*' AND j.value <> '';

-- One id for the owner, shared by both channels; one per trusted person.
CREATE TEMP TABLE m_owner AS SELECT 'contact_' || upper(hex(randomblob(16))) AS id;
UPDATE m_people SET contact_id = (SELECT id FROM m_owner), name = 'Owner' WHERE policy = 'owner';
UPDATE m_people SET contact_id = 'contact_' || upper(hex(randomblob(16))) WHERE policy = 'trusted';

-- A trusted person's name: what the archive last saw them called, else
-- their direct chat's name, else the number or id itself.
UPDATE m_people SET name = coalesce(
    (SELECT c.sender_name FROM chat_messages c
      WHERE c.channel = m_people.channel AND c.sender_id = m_people.external_id AND c.sender_name <> ''
      ORDER BY c.at_ms DESC LIMIT 1),
    (SELECT l.display_name FROM channel_links l
      WHERE l.channel = m_people.channel AND l.is_group = 0 AND l.display_name <> ''
        AND (l.chat_id = m_people.external_id OR l.chat_id || '@s.whatsapp.net' = m_people.external_id)
      LIMIT 1),
    CASE WHEN channel = 'whatsapp' THEN '+' || replace(external_id, '@s.whatsapp.net', '') ELSE external_id END)
WHERE policy = 'trusted';

INSERT INTO contacts (id, name, notes, policy, created_at, updated_at)
SELECT contact_id, max(name), '', policy, unixepoch(), unixepoch()
FROM m_people GROUP BY contact_id, policy;

INSERT INTO contact_identities (channel, external_id, contact_id)
SELECT channel, external_id, contact_id FROM m_people;

INSERT INTO contact_channel_rules (channel, unknown_sender)
SELECT s.channel, 'guest' FROM channel_settings s
WHERE s.channel IN ('whatsapp', 'telegram') AND json_valid(s.document)
  AND EXISTS (SELECT 1 FROM json_each(s.document,
        CASE s.channel WHEN 'whatsapp' THEN '$.allowedNumbers' ELSE '$.allowedUserIds' END) j
      WHERE j.value = '*');

-- An allowed group admitted every member: they stay admitted, as guests
-- when they are not contacts.
INSERT OR IGNORE INTO contact_groups (channel, chat_id, name, ceiling, member_default, created_at)
SELECT s.channel, j.value,
       coalesce((SELECT max(l.display_name) FROM channel_links l WHERE l.channel = s.channel AND l.chat_id = j.value), ''),
       'trusted', 'guest', unixepoch()
FROM channel_settings s, json_each(s.document,
        CASE s.channel WHEN 'whatsapp' THEN '$.allowedGroups' ELSE '$.allowedGroupIds' END) j
WHERE s.channel IN ('whatsapp', 'telegram') AND json_valid(s.document) AND j.value <> '';

-- A group already linked to a room but never allowed answered only the
-- owner: it stays that way.
INSERT OR IGNORE INTO contact_groups (channel, chat_id, name, ceiling, member_default, created_at)
SELECT channel, chat_id, max(display_name), 'trusted', 'refuse', unixepoch()
FROM channel_links
WHERE is_group = 1 AND channel IN ('whatsapp', 'telegram')
GROUP BY channel, chat_id;

UPDATE channel_settings
SET document = json_remove(document, '$.allowedNumbers', '$.allowedGroups', '$.ownerNumber')
WHERE channel = 'whatsapp' AND json_valid(document);

UPDATE channel_settings
SET document = json_remove(document, '$.allowedUserIds', '$.allowedGroupIds', '$.ownerUserId')
WHERE channel = 'telegram' AND json_valid(document);

DROP TABLE m_people;
DROP TABLE m_owner;
