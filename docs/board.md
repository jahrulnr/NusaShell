# Project boards

Every project carries a ticket board: the work the owner and their threads
track against the project's folders. Tickets are numbered per project
(`#3`), have a kind (feature, bug, task), a status lane (backlog, todo,
in progress, review, done), a priority, free-form labels, and an assignee —
the owner or a thread. The list filters and searches by all of these, pages
through long boards, and marks tickets with activity the owner has not
seen yet; opening a ticket clears that mark.

A ticket's detail is its record: the description, the comment thread, and
the activity log of what changed, who changed it, and when. Comments carry
files (at most 10 per comment, 25 MiB each); they download with safe
content handling — viewable types open inline in a sandbox, the rest are
attachments. Comments themselves are the record of discussion, so the
activity log does not repeat them.

## Watching and waking

A thread that files or is assigned a ticket watches it. When a watched
ticket changes — a comment, a field edit — the watching threads wake with a
board event, batched over about ten seconds so a burst of edits is one
wake, not ten. A thread never wakes itself: its own changes are already in
its context. The owner's unread marks come from the same stream, so the
board answers "what happened while I was away" for both.

## Agent tools

Threads work the board through the built-in MCP tools — list, read,
create, update, comment, archive — the same operations the web UI uses,
with one deliberate exception: **delete is owner-only**. An agent can
archive a ticket but cannot destroy one.

## Lifecycle with the project

Deleting a project does not destroy its board: the tickets are kept and
restoring the project within thirty days brings the board back with it.
After thirty days deleted boards are purged.
