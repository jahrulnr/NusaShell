# ADR-0031: A conversation has one append-only history, and streaming writes into it

## Status

**Accepted — 2027-01-02.** In force for
`infrastructure/repository/conversation`, `application/job/replystream.go`, and
`application/conversation` (boot sweeps).

It replaces these parts of [ADR-0018](0018-incremental-stream-persistence.md):
the separate file `stream.jsonl` (§1), the sync before every published token
(§3), the cached validation of that file (§4), the clear as a last step (§5),
and the refusal to start over one damaged room (§6). The rest of ADR-0018 still
holds: a reply reserves its id before its first piece, recovery never runs a tool
again, and a reply that could not be stored never passes for a whole one.

`meta.json` is rewritten as before and is out of scope here. It does not grow
with the thread, but it holds the tool list and the system head, about 67 KB in
a room with the default tools, so it is the next thing worth looking at.
[ADR-0032](0032-the-harness-owns-the-system-prompt.md) did.

## Context

A room kept three records of the same work. `active.jsonl` held the history.
`stream.jsonl` held a reply while it streamed, one synced line per token, and was
deleted once the reply was written again in full. `completions.json` held every
background finish the room ever heard of, and was rewritten whole for each one.

Measured on ext4, as bytes that reached the device:

| | Before |
|---|---|
| A reply of 8,000 characters in 2,000 tokens over 20 seconds | 17.6 MB |
| One finish in a room that has had about 700 | 122 KB |
| One finish in a room that has had about 3,700 | 354 KB |

The cost is not the text. A sync writes whole blocks and a filesystem journal
entry, about 8 KB for four characters, and the book of finishes grows forever.
Both wear out an SSD for data the history holds anyway.

## Decision

### 1. Everything is a line of the history

`active.jsonl` gets four kinds of line. None is ever changed in place.

| Line | Holds |
|---|---|
| `reply_stream` | pieces of a reply that is being written, under the reply's id |
| `tool_stream` | live output of one call, under the id of the message that owns the call |
| `completion` | one background finish, waiting to be read |
| `completion_read` | the finishes a turn read without a message to carry their receipt |

### 2. The message line closes the stream and does not repeat it

The reply's `message` line says how much of its text, parts, tool inputs, and
tool outputs the `reply_stream` lines before it already hold (`streamed`), and
carries only the rest. A `tool_output` line does the same for a call's
`tool_stream` lines (`previewBytes`). The writer reads its own line back and
compares it with the message. If they differ in anything, it writes the message
whole. So a reply stands where its message line stands, and a stream without one
is what a crash left.

### 3. Shown at once, written within a second

Streamed text, reasoning, tool output, and plans are shown at once and written
together, at most one second or 64 KB later. What the owner said or decided (a
steer, an approval, an answer to a question) and media are written and synced
before they are shown, as in ADR-0018.

A killed process or a power cut can therefore lose up to the last second of text
that was on the screen. The model's finished reply, tool results, and everything
the owner sent are not part of that second. One second was chosen because a
person does not notice it in a text they can ask for again, and because it makes
the cost depend on time, not on how finely a provider cuts its tokens.

When such a write fails, the attempt is canceled and nothing more is shown.

The recording of one call stops at 64 KB and says so. The call's result is
stored whole as before. Only a call that a crash cut shows the note.

### 4. A finish is related to the history, not counted beside it

A finish waits until a message carries its receipt or a `completion_read` line
names it. What waits and what is known are both read from the lines. The
repository remembers the end of `active.jsonl` it has read and then reads only
what was appended. Sealed segments never change, so each is read once, and only
when a finish arrives.

Compaction seals a finish that was read and keeps one that was not. An edit that
drops a message keeps the finishes that message had read as read.

### 5. A start reads only the rooms it must

Only a room whose record says that a turn was running can hold an unfinished
reply, and only a room with a fusion or side rooms can hold a finish that wakes
it. No other history is opened at start.

A room whose history cannot be read is logged and left as it is. It is not
continued, and opening it reports the damage. ADR-0018 kept the whole server from
starting, which took every other thread away as well.

A turn also clears an unfinished reply before it reads the room. That covers a
write that failed while the server went on running.

### 6. Released rooms move once

File migration 14 (`one_history`) turns both old files into lines, in one atomic
rewrite per room, and then removes them. Each file is copied to
`backups/file-migrations/` first. A version before this one cannot read a room
that was written since, because it refuses line types it does not know.

## Consequences

Same measurements, same machine, after the change:

| | Before | After |
|---|---|---|
| The 2,000-token reply | 17.6 MB | 1.1 MB |
| One finish after about 700 | 122 KB | 42 KB |
| One finish after about 3,700 | 354 KB | 42 KB |
| 5,000 finishes | 1,770 MB, 117 s | 208 MB, 5 s |

- Most of what is left per finish is the message that reports it and `meta.json`.
- A reply takes about a third less room in the history, because its text is
  stored once instead of in `content` and again in `parts`.
- A tool that reads `active.jsonl` directly finds a streamed reply's text in the
  `reply_stream` lines and not in its `message` line.
- Up to a second of shown text can be lost, where ADR-0018 lost none.

## Alternatives considered

- **Keep `stream.jsonl` and write it less often.** It fixes the tokens, but the
  reply is still written twice and a crash still leaves two files to reconcile.
- **One line per token in `active.jsonl`.** The sync is the cost, so this saves
  nothing, and the tokens stay in the history forever.
- **No sync while streaming.** The kernel writes back within about 30 seconds, and
  a power cut could then lose half a minute of a reply.
- **A database for the history.** It would end the segment files and the agents'
  `grep`, for a cost that is already down to appends.
