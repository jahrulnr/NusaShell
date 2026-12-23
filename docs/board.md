# Project boards

Every project carries a ticket board: the work the owner and their threads
track against the project's folders. Tickets are numbered per project
(`#3`), have a kind (feature, bug, task), a status lane (backlog, todo,
in progress, review, done, canceled), a priority, free-form labels, and an
assignee — the owner or a thread. `canceled` is terminal like `done`:
`done` means the work finished, `canceled` that it was dropped, and
archiving stays a separate visibility state. The list filters and searches
by all of these, pages through long boards, and marks tickets with activity
the owner has not seen yet; opening a ticket clears that mark.

A ticket's detail is its record: the description, the comment thread, and
the activity log of what changed, who changed it, and when. The description
is written in a markdown editor — a toolbar for headings, lists, checklists,
code, links, and quotes, with a Write/Preview switch — and carries its own
files (attached on create or any time after; at most 20, 25 MiB each).
Comments carry files too (at most 10 per comment, 25 MiB each); all of them
download with safe
content handling — viewable types open inline in a sandbox, the rest are
attachments. Comments themselves are the record of discussion, so the
activity log does not repeat them.

## Assigning a new agent

`assignee: "new"` on create or update is a sentinel, never a stored value:
the server spawns a new project room — on the assigning thread's runtime,
or the owner's models.threads role when the owner assigns from the WebUI —
and the ticket's assignee becomes that room's label once it is admitted.
The room's first turn names the ticket and tells it to read the board
record before starting. The ticket's own change commits first; when the
spawn or the final assignment then fails, the answer still succeeds and
carries `newAgentError` — the ticket keeps its edit, just no assignee.
`new` is never a list filter: it names no existing actor.

## Watching and waking

A thread that files or is assigned a ticket watches it. When a watched
ticket changes — a comment, a field edit — the watching threads wake with a
board event, batched over about ten seconds so a burst of edits is one
wake, not ten. A thread never wakes itself: its own changes are already in
its context. Moving a ticket to done or canceled wakes nobody, and neither
does the block it lifts from the tickets that waited on it. The owner's
unread marks come from the same stream, so the board answers "what
happened while I was away" for both.

In the ticket detail, use **Add watcher** to pick a project thread, or click
**Remove watcher** on a watcher's chip to take it off. Adding or removing a
watch does not create ticket activity or wake any thread. Removing a watch
does not cancel a wake already batched for an earlier edit. It is not a
permanent opt-out: a later assignment to that thread can add the watch
again. Threads using `board_watch` or `board_unwatch` still change only
their own watch.

## When a thread is deleted

Deleting a thread drops its watches and clears its assignee claim on every
ticket that is not terminal — an in-progress ticket stays in progress, just
unclaimed. Statuses, the activity log, and reporter snapshots are never
rewritten, and archived tickets that are still open are cleaned too, since
archive is a visibility state rather than a terminal one; done and canceled
tickets keep their assignment as history. Assignment is by conversation id,
so a later thread reusing the deleted thread's label inherits nothing.

## Agent tools

Threads work the board through the built-in MCP tools — list, read,
create, update, comment, archive — the same operations the web UI uses,
with one deliberate exception: **delete is owner-only**. An agent can
archive a ticket but cannot destroy one.

## Lifecycle with the project

Deleting a project does not destroy its board: the tickets are kept and
restoring the project within thirty days brings the board back with it.
After thirty days deleted boards are purged.
