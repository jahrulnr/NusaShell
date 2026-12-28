# Logs and incidents

## Triage many log lines

1. Fix the window and the time zone. Logs, the panel, and the reporter often use
   different ones; write each time with its offset.
2. Count before reading. Group by status, path without IDs, upstream, and host:

   ```bash
   awk '{print $9}' access.log | sort | uniq -c | sort -rn | head   # combined format; check the field
   ```

3. Find the **first** occurrence and the rate before it. An error that was always
   there is not the cause of today's incident.
4. Follow one failing request end to end by its trace or request ID. Several lines
   with the same ID are one failure; keep the deepest service's line as the cause.
5. Give the raw rows with the conclusion, so the reader can check it. Say what the
   logs cannot show: sampling, rotation, a missing service.

Behind a proxy or CDN the remote address is the proxy. Use the client address that your
own trusted proxy recorded, such as nginx `real_ip` with `set_real_ip_from`. The sender
can forge everything left of it in `X-Forwarded-For`, so never block an address on that
alone. Mask tokens, phone numbers, and emails before sharing rows.

## While it is happening

- Restore service first: roll back the last change if it fits the timing. Save the
  evidence that a restart would destroy, then act.
- Keep a timeline as you go: time, what was seen or done, by whom.
- Update people at a fixed interval, even with no news: impact, what is being done,
  time of the next update. Do not promise a recovery time you cannot support.

## Report

```markdown
# <What failed, for whom> — <date>

**Impact:** who, what they could not do, from–to with time zone, and how many
**Status:** resolved | mitigated | open
**Summary:** two or three sentences a manager understands

## Timeline
14:02 WIB — first 502 (access log, web-1)

## Cause
The trigger, and the condition that let it cause harm. Evidence for each.

## What worked, what slowed us down

## Actions
| Action | Owner | Due | Prevents, detects, or limits |
```

- Separate the trigger ("deploy at 14:00") from the cause ("the pool had no
  limit"). Keep asking why until the answer is something that can be changed.
- Describe systems and decisions, not blame. "Human error" is not a cause: say what
  made the mistake easy.
- Label anything not proven "likely" and name the missing evidence.
- Every action has an owner and a date, and at least one would have detected this
  sooner. "Be more careful" is not an action.
