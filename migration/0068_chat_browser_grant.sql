-- The browser grant now works below the owner policy (#365): it opens a
-- browser profile kept for the sender's chat. Until this version the grant
-- was stored but did nothing there, so an owner-defined policy or a contact
-- override may hold one nobody turned on knowingly. Those are removed; the
-- owner grants the browser again in Settings > Contacts. A contact on the
-- owner policy keeps its override unchanged.
UPDATE access_policies
   SET rules = json_set(rules, '$.tools', json((
       SELECT json_group_array(je.value)
         FROM json_each(access_policies.rules, '$.tools') AS je
        WHERE je.value <> 'browser')))
 WHERE EXISTS (SELECT 1 FROM json_each(access_policies.rules, '$.tools') WHERE value = 'browser');

UPDATE contacts
   SET access_override = json_set(access_override, '$.tools', json((
       SELECT json_group_array(je.value)
         FROM json_each(contacts.access_override, '$.tools') AS je
        WHERE je.value <> 'browser')))
 WHERE policy <> 'owner'
   AND EXISTS (SELECT 1 FROM json_each(contacts.access_override, '$.tools') WHERE value = 'browser');
