# ADR-0032: The harness owns the system prompt, and no thread stores it

## Status

**Accepted — 2027-01-02.** In force for `application/job/roomheads.go`,
`application/job/head.go`, `application/job/hydration.go`, and the room record in
`infrastructure/repository/conversation`.

It changes one rule of the prompt cache in `AGENTS.md`: the front of a request is
frozen while the server runs, not for the life of the thread.

## Context

A thread's system prompt is its **head**: the base prompt that ships in the
binary, then sections such as persona, project, skills, memory, and workspace. It
was built once per thread, stored in `meta.json`, and sent from there ever after.
Beside it, `meta.json` held the text of each section a second time (`announced`),
to tell later what had changed, and the tool list, which every turn builds again
before it is read.

Two things were wrong with that.

- **Rules went stale.** Changed sections reach the model as notes, but the base
  prompt is code and was never compared. A thread kept the rules of the version
  that started it until its history was compacted or cleared, however many
  updates came after.
- **It was most of what a thread writes.** In a thread with the default tools the
  three parts were 66.6 of the 67 KB of `meta.json`, and the whole file is
  written about five times per message.

## Decision

### 1. Nothing of it is stored

`meta.json` has no `head`, `announced`, or `tools`. There is no other file for
them: everything in them can be built from the binary, the settings, and the
workspace.

### 2. The head is built after a start and then stands

The server keeps each thread's head and section texts in memory (`RoomHeads`).
The first turn of a thread after a start builds them. Until the server stops,
every turn sends the same head, and a changed section arrives as a note at the
end of the history, as before. So a message never breaks the cached prefix.

If nothing changed, the head comes out byte for byte the same, and a provider
that still has the prefix cached reads it from there. If something changed while
the server was down, or since the head was last built, the first request after the
start misses the cache once. That cost is accepted: a stale rule is worse than
one request at full price.

A head goes when its thread is cleared or deleted, when a compaction rewrites the
history, and when the thread has had no turn for 24 hours, the longest any
provider keeps a prefix. A fork starts with its source's head, because it
continues the same prefix.

### 3. The history says what the model was told

A new head needs three facts that the stored texts used to answer. All three are
read from the live history.

- **The turn's origin.** The last `origin` note is the baseline, so a start does
  not repeat it.
- **Notes about sections.** The history may still say that the workspace is `/b`
  while the new head says `/a`, when that changed back with the server down. If
  section notes stand in the history, the turn adds one note: the system prompt
  was built again and holds what applies now. It is added again only after a
  newer section note.
- **The note released versions gave a worker thread.** Workers are gone, and the
  note is withdrawn once, as before.

An edit that removes such a note from the history also ends the kept head, which
would otherwise count the model as told. Before, what the removed part had
announced, a new workspace or the turn's origin, was lost to the model.

### 4. What runs beside a turn builds its own

A compaction started right after a start builds the head a turn would send. It
does not for a confined thread, nor for one that someone other than the owner
writes in: a contact's turn can read the summary, and the owner's head must not
reach it. Choosing a combo's model counts the tools the turn will send.

### 5. Released threads move once

File migration 15 (`system_head_takeout`) removes the three members from every
`meta.json` and leaves every other byte. Each file is copied to
`backups/file-migrations/` first. Ignoring them until the next write would have
worked as well, since nobody reads them, but every list of threads would go on
parsing them, and texts from the owner's memory and profile would stay in threads
that are never opened again. A record that cannot be read is logged and left,
because nothing in it is needed.

An older version does not start on this storage, because the ledger names a step
it does not know.

## Consequences

Measured in a thread with the default tools, through the real server, as written
by the process and as bytes that reached the device (ext4):

| | Before | After |
|---|---|---|
| `meta.json` | 67 KB | 0.4 KB |
| Written to it per plain message | 328 KB | 2 KB |
| Written to it per message with one command | 451 KB | 3 KB |
| The device, per message with one command | 825 KB | 385 KB |

- A new version's rules are in every thread at its first message.
- Committing a head and announcing a change no longer write `meta.json`.
- What is left per message is mostly `nusashell.db`, and the blocks and journal
  entries that each synced write costs, however small.
- Each thread in use holds about 36 KB in memory, for a day after its last turn.
- A turn that starts before an MCP server has connected builds a head without its
  tools. They follow as a note, and that start misses the cache.

## Alternatives considered

- **A separate `head.json`, written only on a change.** It saves the same writes
  and keeps the rules stale.
- **Store the head with the version that built it.** An update would reach the
  thread, but a file, its migrations, and its backup would exist for something
  that is cheap to build.
- **Store a hash of each section.** It would tell whether an old note still
  holds. One line in the history does, and only when there is an old note.
- **A database.** One small synced write costs the same there.
