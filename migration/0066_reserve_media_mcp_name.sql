-- The built-in media MCP server's name is reserved (#326). An owner server
-- that took the name before it was reserved is renamed so the built-in keeps
-- it: media-owner, or media-owner-<last six id characters> when media-owner
-- is taken too. Its id, so its secrets under mcp/<id>, is unchanged. Access
-- grants name servers, so a "media" grant follows the rename; with no owner
-- server named media, nothing changes.
CREATE TEMP TABLE media_rename AS
SELECT id,
       CASE WHEN EXISTS (SELECT 1 FROM mcp_servers WHERE name = 'media-owner')
            THEN 'media-owner-' || lower(substr(id, -6))
            ELSE 'media-owner' END AS new_name
  FROM mcp_servers WHERE name = 'media';

UPDATE mcp_servers
   SET name = (SELECT new_name FROM media_rename WHERE media_rename.id = mcp_servers.id)
 WHERE id IN (SELECT id FROM media_rename);

UPDATE access_policies
   SET rules = json_set(rules, '$.mcpServers', json((
       SELECT json_group_array(CASE WHEN je.value = 'media'
                                    THEN (SELECT new_name FROM media_rename)
                                    ELSE je.value END)
         FROM json_each(access_policies.rules, '$.mcpServers') AS je)))
 WHERE EXISTS (SELECT 1 FROM media_rename)
   AND EXISTS (SELECT 1 FROM json_each(access_policies.rules, '$.mcpServers') WHERE value = 'media');

UPDATE contacts
   SET access_override = json_set(access_override, '$.mcpServers', json((
       SELECT json_group_array(CASE WHEN je.value = 'media'
                                    THEN (SELECT new_name FROM media_rename)
                                    ELSE je.value END)
         FROM json_each(contacts.access_override, '$.mcpServers') AS je)))
 WHERE EXISTS (SELECT 1 FROM media_rename)
   AND access_override IS NOT NULL
   AND EXISTS (SELECT 1 FROM json_each(contacts.access_override, '$.mcpServers') WHERE value = 'media');

DROP TABLE media_rename;
