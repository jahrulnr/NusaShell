-- Media of an archived message, read from its raw payload. VIRTUAL columns
-- hold no data and cost no backfill; Revoke clears raw, so they clear with it.
-- Order follows service/channel/whatsapp mediaParts: image, document, video,
-- video note, audio, sticker. A sticker is an image; a video note is a video.
ALTER TABLE chat_messages ADD COLUMN media_kind TEXT GENERATED ALWAYS AS (
    CASE
        WHEN NOT json_valid(raw) THEN NULL
        WHEN json_type(raw, '$.imageMessage') IS NOT NULL THEN 'image'
        WHEN json_type(raw, '$.documentMessage') IS NOT NULL THEN 'document'
        WHEN json_type(raw, '$.videoMessage') IS NOT NULL OR json_type(raw, '$.ptvMessage') IS NOT NULL THEN 'video'
        WHEN json_type(raw, '$.audioMessage') IS NOT NULL THEN 'audio'
        WHEN json_type(raw, '$.stickerMessage') IS NOT NULL THEN 'image'
    END) VIRTUAL;
ALTER TABLE chat_messages ADD COLUMN media_type TEXT GENERATED ALWAYS AS (
    CASE
        WHEN NOT json_valid(raw) THEN NULL
        WHEN json_type(raw, '$.imageMessage') IS NOT NULL THEN COALESCE(json_extract(raw, '$.imageMessage.mimetype'), '')
        WHEN json_type(raw, '$.documentMessage') IS NOT NULL THEN COALESCE(json_extract(raw, '$.documentMessage.mimetype'), '')
        WHEN json_type(raw, '$.videoMessage') IS NOT NULL THEN COALESCE(json_extract(raw, '$.videoMessage.mimetype'), '')
        WHEN json_type(raw, '$.ptvMessage') IS NOT NULL THEN COALESCE(json_extract(raw, '$.ptvMessage.mimetype'), '')
        WHEN json_type(raw, '$.audioMessage') IS NOT NULL THEN COALESCE(json_extract(raw, '$.audioMessage.mimetype'), '')
        WHEN json_type(raw, '$.stickerMessage') IS NOT NULL THEN COALESCE(json_extract(raw, '$.stickerMessage.mimetype'), '')
    END) VIRTUAL;
ALTER TABLE chat_messages ADD COLUMN quoted_message TEXT GENERATED ALWAYS AS (
    CASE WHEN json_valid(raw) THEN COALESCE(
        json_extract(raw, '$.extendedTextMessage.contextInfo.quotedMessage'),
        json_extract(raw, '$.imageMessage.contextInfo.quotedMessage'),
        json_extract(raw, '$.videoMessage.contextInfo.quotedMessage'),
        json_extract(raw, '$.ptvMessage.contextInfo.quotedMessage'),
        json_extract(raw, '$.audioMessage.contextInfo.quotedMessage'),
        json_extract(raw, '$.documentMessage.contextInfo.quotedMessage'),
        json_extract(raw, '$.stickerMessage.contextInfo.quotedMessage'))
    END) VIRTUAL;
ALTER TABLE chat_messages ADD COLUMN quoted_media_id TEXT GENERATED ALWAYS AS (
    CASE WHEN json_valid(raw) THEN COALESCE(
        CASE WHEN json_type(raw, '$.extendedTextMessage.contextInfo.quotedMessage') IS NOT NULL THEN json_extract(raw, '$.extendedTextMessage.contextInfo.stanzaID') END,
        CASE WHEN json_type(raw, '$.imageMessage.contextInfo.quotedMessage') IS NOT NULL THEN json_extract(raw, '$.imageMessage.contextInfo.stanzaID') END,
        CASE WHEN json_type(raw, '$.videoMessage.contextInfo.quotedMessage') IS NOT NULL THEN json_extract(raw, '$.videoMessage.contextInfo.stanzaID') END,
        CASE WHEN json_type(raw, '$.ptvMessage.contextInfo.quotedMessage') IS NOT NULL THEN json_extract(raw, '$.ptvMessage.contextInfo.stanzaID') END,
        CASE WHEN json_type(raw, '$.audioMessage.contextInfo.quotedMessage') IS NOT NULL THEN json_extract(raw, '$.audioMessage.contextInfo.stanzaID') END,
        CASE WHEN json_type(raw, '$.documentMessage.contextInfo.quotedMessage') IS NOT NULL THEN json_extract(raw, '$.documentMessage.contextInfo.stanzaID') END,
        CASE WHEN json_type(raw, '$.stickerMessage.contextInfo.quotedMessage') IS NOT NULL THEN json_extract(raw, '$.stickerMessage.contextInfo.stanzaID') END)
    END) VIRTUAL;
ALTER TABLE chat_messages ADD COLUMN quoted_media_kind TEXT GENERATED ALWAYS AS (
    CASE
        WHEN quoted_message IS NULL THEN NULL
        WHEN json_type(quoted_message, '$.imageMessage') IS NOT NULL THEN 'image'
        WHEN json_type(quoted_message, '$.documentMessage') IS NOT NULL THEN 'document'
        WHEN json_type(quoted_message, '$.videoMessage') IS NOT NULL OR json_type(quoted_message, '$.ptvMessage') IS NOT NULL THEN 'video'
        WHEN json_type(quoted_message, '$.audioMessage') IS NOT NULL THEN 'audio'
        WHEN json_type(quoted_message, '$.stickerMessage') IS NOT NULL THEN 'image'
    END) VIRTUAL;
ALTER TABLE chat_messages ADD COLUMN quoted_media_type TEXT GENERATED ALWAYS AS (
    CASE
        WHEN quoted_message IS NULL THEN NULL
        WHEN json_type(quoted_message, '$.imageMessage') IS NOT NULL THEN COALESCE(json_extract(quoted_message, '$.imageMessage.mimetype'), '')
        WHEN json_type(quoted_message, '$.documentMessage') IS NOT NULL THEN COALESCE(json_extract(quoted_message, '$.documentMessage.mimetype'), '')
        WHEN json_type(quoted_message, '$.videoMessage') IS NOT NULL THEN COALESCE(json_extract(quoted_message, '$.videoMessage.mimetype'), '')
        WHEN json_type(quoted_message, '$.ptvMessage') IS NOT NULL THEN COALESCE(json_extract(quoted_message, '$.ptvMessage.mimetype'), '')
        WHEN json_type(quoted_message, '$.audioMessage') IS NOT NULL THEN COALESCE(json_extract(quoted_message, '$.audioMessage.mimetype'), '')
        WHEN json_type(quoted_message, '$.stickerMessage') IS NOT NULL THEN COALESCE(json_extract(quoted_message, '$.stickerMessage.mimetype'), '')
    END) VIRTUAL;
