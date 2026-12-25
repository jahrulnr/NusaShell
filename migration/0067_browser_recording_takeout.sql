-- Browser recording is removed (#358). Two stored JSON documents carried a
-- recording reference: a thread's saved draft and an accepted owner input
-- waiting in the queue. Both lose the key. A queued input whose only content
-- was the recording keeps it as text, so the message it becomes is never
-- empty. Stored messages and the recordings/ folder are files: the numbered
-- file step browser_recording_takeout carries those.
UPDATE thread_views
   SET document = json_remove(document, '$.recording')
 WHERE CASE WHEN json_valid(document)
            THEN json_type(document, '$.recording') END IS NOT NULL;

UPDATE input_queue
   SET text = CASE
           WHEN trim(text) = ''
            AND json_type(payload, '$.attachments') IS NULL
            AND json_type(payload, '$.annotations') IS NULL
            AND COALESCE(json_extract(payload, '$.recording.ID'), '') <> ''
           THEN 'Browser recording ' || json_extract(payload, '$.recording.ID')
                || CASE WHEN COALESCE(json_extract(payload, '$.recording.Status'), '') = '' THEN ''
                        ELSE ' (' || json_extract(payload, '$.recording.Status') || ')' END
                || CASE WHEN trim(COALESCE(json_extract(payload, '$.recording.Summary'), '')) = '' THEN ''
                        ELSE char(10) || char(10) || trim(json_extract(payload, '$.recording.Summary')) END
           ELSE text END,
       payload = json_remove(payload, '$.recording')
 WHERE CASE WHEN json_valid(payload)
            THEN json_type(payload, '$.recording') END IS NOT NULL;
