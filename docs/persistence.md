# Persistence and storage

Everything NusaShell writes to disk lives under one storage root and is owned
by `infrastructure/repository/` — the layer responsible for storage format,
hydration, atomic writes, and read projections (see
`infrastructure/repository/AGENTS.md`). This document describes what lands
on disk, in which shape, and why. It is aimed at engineers and agents
debugging a corrupted store, inspecting state by hand, or extending the
format — not at end users.

The guiding idea is that history is an append-only line stream and
everything else is a projection of it. Messages, tool-output patches, a
reply while it streams, and background finishes share one JSONL stream
per conversation, so the common write path is a single `O_APPEND` +
`fsync` and never rewrites stored bytes. The two exceptions — compaction
and edit — rewrite segment files atomically. That split is what makes the
store cheap on the hot path and still recoverable after a crash.

## Storage root

`Config.Storage.Dir` (`infrastructure/config/storage.go`) is the single
root every repository derives its paths from. It defaults to `./data` via
the `default:"./data"` struct tag and is set in the config file as
`storage.dir`. One root means a deployment moves, backs up, or inspects
all state in a single place — but a raw copy of a live root can be
inconsistent: WAL databases and conversation rooms change while they are
read. Back up through `nusashell backup` or the WebUI's Backup page,
which snapshots each unit consistently, or stop the server first.

The layout is wired at the composition root, split by lifecycle:
`admin.LoadBoot` opens `secrets.db` (and a `providers/` repository for
the management plane); `compose` (`cmd/nusashell/wire.go`) wires
`providers/`, `agents/`, `conversations/`, `logs/`, and the application
database `nusashell.db`. These are the real directory names, not
conventions:

```text
<storage.dir>/                  (default ./data)
├── providers/                  one <id>.json per API provider — dir 0700
├── agents/                     one <id>.json per ACP agent — dir 0700
├── conversations/              one subdirectory per conversation
│   └── <convID>/               e.g. c_US57K3ZKE7NJ4TKZOOHCHDBOF4
│       ├── meta.json           record + counters
│       ├── 0.jsonl, 1.jsonl …  sealed archive segments (only after Compact)
│       ├── active.jsonl        the live tail
│       ├── pending-selection.json  a pick parked for the next turn (absent when nothing waits)
│       ├── tool-output/        created on exec; full-output files only when result exceeds budget,
│                               media a tool made, a copy of each media file the model was shown
│                               (--tmp--shot.png for /tmp/shot.png)
│       └── history/            the thread as files an ACP agent can search (see "The history folder")
├── logs/
│   ├── active.jsonl            current diagnostic log
│   ├── 0.jsonl.gz, 1.jsonl.gz … compressed rotated archives
│   └── server-YYYY-MM-DD.log   the server's own log, one file per local day, last 7 kept
├── nusashell.db                application database (SQLite, WAL) — file 0600
├── backups/file-migrations/    pre-write copies a file step took before rewriting
│   └── <version>_<name>/<convID>/<file>   conversation files, by step
├── whatsapp.db                 WhatsApp device keys and sessions (whatsmeow) — created on first pairing
├── browser/<profile>/          a browser profile (Chrome user data: cookies, storage, history) — created on first use
├── browser-chats/<chat-…>/     the browser profile of one contact's chat (beside `browser.dir` when that is set) — never in a backup; delete a folder while the server is stopped to sign that chat out everywhere
├── terminal/history/<key>/     commands typed in the Terminal pane, one folder per project (or per folder outside a project), one file per shell — dir 0700; never in a backup
├── terminal/shell/             the startup files that point bash and zsh at that history
├── uploads/<id>/               a file the owner attached to a message (or a live-page mark's screenshot): the file and meta.json (name, media type, sha256)
├── picks/<id>.json             a mark made on a thread's live page, until a message carries it: descriptor, badge number, screenshot upload
├── secrets.db                  sqlite key-value store, values sealed — file 0600
└── secrets.key                 the AES-256 key that seals secrets.db — file 0600
```

### Cross-process storage lease

Storage-wide coordination uses sibling files **outside** the root, derived
from the canonical `<parent>/<leaf>` of `storage.dir`:

```text
<parent>/.<leaf>.nusashell.lock
<parent>/.<leaf>.nusashell.server.lock
<parent>/.<leaf>.nusashell.lock.holders/<holder-id>.json
```

The main sidecar is permanent: server, CLI, migration lifecycle, and
shutdown never unlink or rename it. Its kernel lock — not the file's
existence or contents — is authoritative. Each participating process also
creates and locks one holder record for diagnostics; that record is removed
on orderly release while the main lease is still held.

`serve` also holds the server sidecar exclusively for its whole life, so a
second server on the same storage fails with `STORAGE_LEASE_BUSY` before
opening secrets, SQLite, or any repository. The server sidecar is permanent
too.

`serve` and every CLI path that opens storage take a nonblocking shared
lease before opening secrets, SQLite, or any repository, then check the
generic migration marker before storage access. The migration API also
exposes a nonblocking exclusive lease; shared holders make that acquisition
fail promptly and the error names live holders verified through the lock on
their holder records, never through a PID or a port probe. On shutdown the
storage handles close first and the lease is released last.

The server also refuses to open its own database files through a plain file
handle. `nusashell.db`, `secrets.db`, `whatsapp.db`, and their
`-wal`/`-shm`/`-journal` companions are registered in-process when SQLite
opens them; workspace file access, host file previews, the agent's media
sniffer, and web artifact respills consult that registry first and are
refused rather than opening the file — `/api/files` answers
`409 live_database_file`, the file tools return the same refusal, and
`search` skips them silently. POSIX record locks belong to the (process, inode)
pair, so closing any handle on those files would drop every lock SQLite
holds, including the WAL dead-man-switch lock whose loss lets a later
process unlink the live `-wal` and `-shm` (ticket #317). Inspect them with
the `nusashell` CLI or API instead.

A valid `<storage.dir>/migrations/in-progress.json` blocks normal reads and
writes even after every process holding the migration lease has crashed.
Only the originating validated migration lifecycle may complete or recover
that target; there is no force-clear path in ordinary server or CLI startup.
A malformed marker fails closed as corrupt.

Storage may live on any filesystem where the OS file lock works. On tmpfs
it is lost at reboot, and on a network share two machines can open it at
once if the share does not enforce locks. The protocol
cannot detect an older lock-unaware NusaShell binary, a direct SQLite
client, a backup/restore tool, or another external writer that ignores the
sidecar; those are outside its guarantee and are never inferred by probing
`:10994` or any other port.

Transcripts stay in per-conversation files: they are append-heavy, read
by range, and easy to inspect or back up one room at a time. Relational
state — accounts and sessions today; channels, projects, and automations
as they arrive — lives in `nusashell.db`.

Uploads, picks, and thread views are shared roots, not
per-conversation directories. Deleting one thread removes what is safely
attributable to the room — its pick records and the screenshot uploads
those picks own, its thread views, and its media descriptions — while ordinary message uploads stay:
drafts and other rooms may still reference them, so they leave only with
their retention or a safe global purge. Deleting **every** thread
(`DELETE /api/conversations`) first deletes each room (preempting a
running turn), then purges all three stores, so no artifact is left behind; a room that fails to delete aborts
the global purge and leaves the survivors' files intact.

Conversation and message IDs are minted as `<prefix>_<128-bit base32>`
(`valueobject.NewID` in `infrastructure/domain/valueobject/id.go`). Because
an ID becomes a path segment, every repository re-asserts
`valueobject.ValidID` at its own boundary — no `.`, `..`, or path
separators ever reach `filepath.Join`.

The JSON config file itself is *not* part of this tree. `resolveConfigPath`
(`delivery/cli/admin/admin.go`) takes an exported `CONFIG_PATH` first.
The binary at `~/.local/bin/nusashell` then defaults to
`$XDG_CONFIG_HOME/nusashell/config.json` or `~/.config/nusashell/config.json`
even when the file is missing and even when a `.env` in the working
directory names another path. A source build still lets that `.env` set
`CONFIG_PATH`. When `CONFIG_PATH` is still empty, the same user file is
used if it already exists. When no path is resolved, nothing is created
and `storage.dir` stays `./data`.
`admin.EnsureConfig` generates a file once — called by both `run` and
`serve`. For the user config path it writes `storage.dir` as an absolute
directory (`$XDG_DATA_HOME/nusashell` or `~/.local/share/nusashell`). Any
other path delegates to `setup.EnsureConfig`
(`application/setup/setup.go`), which writes a default-tagged file only
when the path is non-empty and nothing exists there. Read-only admin
commands never create a config. `storage.dir` inside the file selects
the root above. The same `.env` also feeds the `env:` credential
references described below.

When a non-empty config path is configured, loading fails on a missing,
unreadable, or malformed file. Defaults apply to fields absent from a valid
document, not to a failed document read.

## Conversations

A conversation is a directory under `conversations/` named by its ID. Two
file kinds live inside: `meta.json` for record-level state, and a JSONL
line stream split across `active.jsonl` (the live tail) plus any sealed
segments `N.jsonl` written by compaction. The logical history is the
sealed segments in numeric order followed by the live tail.

### `meta.json`

`metaRecord` (`infrastructure/repository/conversation/record.go`) is a
single JSON object holding both the conversation record and the derived
counters `Info` serves, so inspection never has to scan message files:

| Field | Meaning |
|---|---|
| `id` | conversation ID — also the directory name |
| `title`, `providerId`, `modelId` | display title, bound provider ID, bound model ID |
| `effort`, `upstream` | the reasoning effort and the aggregator backend the owner picked for the room, applied to every turn that does not name its own; absent = the model's configured effort / the provider decides |
| `environment`, `workspace` | execution-driver identity and that driver's bound workspace path; both survive resume |
| `agentId`, `agentSession` | bound external agent and its session handle; absent on provider rooms |
| `comboId` | the model combo the room's turns run on; `providerId`, `modelId`, and `agentId` are then the member that served last. Absent on a room with one model |
| `agentReadThrough`, `parkedAgentSessions` | on a combo with agents: the last message the bound agent's session has seen, absent when it saw them all; and, by agent id, the sessions `{id, readThrough}` of the combo's other agents, kept for their next turn |
| `fusionId`, `sidekickOf`, `criticOf` | the fusion a lead room runs, or the lead room id a fusion sidekick or critic belongs to; absent on ordinary rooms |
| `sidekickPrepared` | optional internal boolean marking a side room (sidekick or critic) an ACP fusion lead reserved before its first handoff; cleared in the same metadata write that accepts that handoff |
| `sidekickDetachedAt` | optional UTC timestamp marking a side room (sidekick or critic) detached by a fusion change/delete; present only after detachment and never cleared by later room saves |
| `lastRetainedSidekick`, `lastRetainedCritic` | optional small objects on the lead (`id`, `expiresAt`), each naming its newest detached room of that side and the room's retention deadline for standing context |
| `agentOptionsByModel` | the owner's picks of the agent's session options, keyed by the model id base from `ParseAgentModelID`; the active model's list is applied before each turn; cleared when the room binds another runtime |
| `projectId`, `pinned` | owning project (absent = none) and the pin flag |
| `label` | the room's `@handle` for chat channels (`/room @label`); unique across rooms, absent = none |
| `routing` | `replyToOrigin`, `mirrorFinal`, `notifyApprovals` for chat delivery; absent = defaults (true, false, true) |
| `tools` | bound tool catalog: `name`, `description`, `parameters` (raw JSON schema), `enabled`, `permission` (`system`/`agent`/`general`) |
| `usage` | accumulated `inputTokens`, `cacheReadTokens`, `cacheWriteTokens`, `outputTokens` |
| `messageCount` | total logical messages — sealed plus live |
| `activeCount` | messages in the live tail only — the range `Load` returns |
| `sealedSegments` | how many `N.jsonl` files are committed; also the index the next `Compact` writes |
| `head` | the room's committed system head — the joined standing-context sections (model notes, persona, project, skills, workspace) the model was given once; optional, absent = the next turn builds it |
| `announced` | per-section record of the text the model was last told — head section names to their text, plus named context records (`origin`, `mcp_inventory`, `builtin_inventory`, tool-context `name`+`input` keys); a change against it is what a `<system-reminder>` line announces; optional, absent = everything announces fresh |
| `createdAt`, `updatedAt` | timestamps; `updatedAt` is restamped on every meta write |

Two things are deliberately absent. There is no `systemPrompt` field — the
base prompt ships embedded in the binary, so it is applied in memory and never
persisted (`load.go` ignores stamped copies in old metas for the same
reason); `head` persists only the committed *sections*, which are derived
state the room must remember across restarts so a change is announced once,
not re-delivered. And there is no credential material: `providerId` is just the provider
ID, resolved through the provider repository at use time.

`environment` is required in the current format. A record without it fails
to load; `List` reports invalid metadata rather than silently hiding the
conversation. Existing records must be updated explicitly to a registered
environment before they can be used.

`Save` (`write.go`) upserts this file. It creates the directory on first
write and preserves record-level fields (`createdAt`, the counters) on
update, so a `Save` never disturbs the stream's accounting. The port
contract requires `Save` to precede `AppendMessage` — `AppendMessage`
fails with 404 on a conversation that has no meta.

A true `sidekickPrepared` is reservation state, not a runnable room. The directory exists so an ACP lead can attach the room store before the first handoff, but live `Load` hides it as 404 and `AppendMessage` accepts only a first-handoff line from the recorded lead; that accepted append clears the flag in the same metadata write as the message-count increment. Raw list and the side's live index still see the reservation so a second room of the same side cannot claim the lead, while owner projections omit it even if orphaned.

A nonzero `sidekickDetachedAt` is retention state, not deletion: the room
stops hydrating through live `Load` (410) and refuses further appends, while
`Info` and ranged history remain available to internal readers. The live
index of its side excludes it so a replacement may claim the lead. That index is
one file per side beside the rooms, `.sidekicks.json` and `.critics.json`
(`{"rooms": {leadId: roomId}}`), rebuilt from the room records when it is
missing. Ordinary
owner projections hide it immediately; for 24 hours the original lead's
conversation read/export tools may still use the exact id. The hourly
retention sweep hard-deletes the room once `sidekickDetachedAt + 24h` has
arrived, using the same artifact cleanup as an ordinary delete.

### The JSONL line stream

Every `*.jsonl` file is a sequence of `lineRecord` envelopes — one JSON
object per line. The line types share the stream so writes append without
rewriting earlier records, and ordering is literal:

```json
{"type":"message","data":{ …messageRecord… }}
{"type":"tool_output","callId":"call_…","output":"…","outputLatency":"12ms","attachments":[ … ]}
{"type":"delivery","messageId":"msg_…","attachments":[ … ],"receipt":"read"}
{"type":"message_part","messageId":"msg_…","part":{ … }}
{"type":"reply_stream","messageId":"msg_…","part":{"kind":"text","text":"…"}}
{"type":"tool_stream","messageId":"msg_…","callId":"call_…","output":"…"}
{"type":"completion","completion":{"source":"session","id":"…","status":"exited", … }}
{"type":"completion_read","receipts":[{"source":"session","id":"…"}]}
```

The last four are described under [A reply while it streams](#a-reply-while-it-streams)
and [Background finishes](#background-finishes). A `delivery`
line records a reply's trip to a linked chat on the message it carried:
the files sent with it (kept in the upload store) and the chat's receipt
(`delivered` or `read`). Delivery patches fold onto their message by
`messageId` at read time; files add up without repeats and a receipt
never moves back. A patch whose message is gone (rewritten away) stays
inert. A `tool_output` line carries the
patch fields (`callId`, raw `output`, `previewBytes`, `outputLatency`,
`attachments`) at the envelope level.
Patches resolve **globally by `callId`** at read time
(`messagesFromLines` in `conversation.go`), so a patch may target a call
sealed in an earlier segment — this is why they are append-only records
rather than in-place edits. A `message_part` line folds the same way by
`messageId` and carries one `part` — an agent's `plan`, `approval`,
`elicitation`, or `steer` record appended to a message that already landed;
it moves no message counter.

A `message` line's `data` is a `messageRecord`:

| Field | Notes |
|---|---|
| `id`, `role`, `content`, `createdAt` | `role` is `system`/`user`/`developer`/`assistant` |
| `userType` | `origin` (real user input), `system` (harness-injected), `compaction`, `relay` (another thread's words), `event` (a system event), `dispatch` (a prompt an automation or the project board sent), or `harness` (machine context the harness writes itself — an auto-continue nudge, the typed `owner_question_resolution` record a settled non-blocking `ask_owner` question injects, or a `<system-reminder>` context note announcing a change to standing context) |
| `origin` | where a user line's words came from: `web`, `channel`, `automation`, `conversation`, `board`, or `event` — the input's origin when it differs from the turn's own. Absent on records written before the field existed, and an unrecognized stored value reads as absent: both mean unknown, never the owner's own chat |
| `relay`, `event`, `handoff`, `dispatch`, `chat` | provenance records, each its own object and never text inside `content`: who relayed the prompt `{id, label, title}`; the system event `{key, source, severity, title}`; a fusion lead's brief `{kind, id, label, title}` (`first`/`next`/`update`, and the lead thread; the last three absent on older lines); the automation or board ticket `{source, id, name, ref, projectId, by}` (`source` is `automation` or `board`; empty fields omitted); the linked chat that delivered the line `{channel, sender, owner, quote, lost}`. The head or frame a model reads is rendered from them at request time |
| `bindingFallback` | a fallback turn's routing provenance `{reason, role, from, to}` on its own system line, or `{from, to, combo: {id, name, passed: [{agentId?, providerId?, modelId?, reason}]}}` when a model combo moved on — the notice clients draw from the record, never by parsing `content` |
| `guard` | a guard denial (ADR-0015 §4) on its own system line: `{decisionId?, checkpoint, verdict, reason, confidence?, withheld, misconfigured?, checkFailed?, messageId?}`. `content` is the feedback a model reads; a client draws the line from this record. `messageId` names the message judged — the contact's input line (`input`) or the withheld reply (`reply`) — and `verdict` is always `deny`; a record with any other checkpoint or verdict fails the load. `misconfigured` marks a deny that is a configuration gap, not a judgment: no guard model is assigned, so every checkpoint denies (fail-closed). `checkFailed` marks a deny where the guard could not return a judgment — its model call failed, its answer was unreadable, or it refused to judge; the verdict stays `deny` and it is never true together with `misconfigured` |
| `inputId` | on a line a client request submitted: the submitting request id (`turn.steer`'s requestId, or the durable acceptance id), or the line's own id when it was written at acceptance. It names the submission — never a join key, and never a claim the line was steered. Absent on a queued line |
| `author` | on an assistant reply: `agentId` or `providerId`, plus `modelId` — the runtime that wrote it; absent = not recorded |
| `finishReason` | `stop`/`tool_calls`/`length`/`content_filter` |
| `streamed` | on a reply that was written while it streamed: `{content, parts, tail}`, what the `reply_stream` lines before this one already hold — the first `content` bytes of the content and the first `parts` parts, the last of which goes on with `tail`. `content` and `parts` then hold only the rest, and a tool call may say `streamedInput` or `streamedOutput` (bytes) the same way. Readers resolve it, so nothing past the store sees it |
| `parts` | Ordered assistant text, reasoning, and tool-call positions, and an agent's records: `plan` (its JSON entries, the latest only — ACP v2's `plan_update` item variant replaces it too), `approval` (`{id, callId, title, action, input, options, optionId}`), `elicitation` (`{id, mode, message, url, action, resolvedBy, content?, answerType?, options?, allowCustom?, blocking?}` — the request and its outcome; an `accept` keeps the canonical answer content, and the part's own `toolCallId` ties an `ask_owner` question to its call), and `steer` (input the owner sent into the running agent turn, where the agent took it; its `steerInput` is the message id of the user line that input folded, so a transcript draws that line once at the fold position — absent on a part written before the key existed or folded with no stored line) |
| `toolCalls` | each with `id`, `name`, an optional `title` (the label an external agent gave a delegated call) and `kind` (the ACP kind it reported — both additive; display only, absent on every older line), `input`, raw `output`, `outputSet`, `outputLatency`, `outputBudget`, `outputAttachments`, `type` (`origin`/`delegated`), `callAt`, `optionalContent`. The activity description is not stored: it is projected on read |
| `attachments` | `uri` + `mediaType`, optional `name` and `sha256` pin — stored references (`file://`, `https://`), materialized by adapters at send time. Owner uploads point into `uploads/` |
| `references` | the owner's selections in `content`: `{kind, id, label, start, end}`, byte offsets; `kind` is `file`, `folder`, `skill`, `mcp`, `command`, `conversation`, or `project`. Checked against `content` on load; an edit of the text drops them |
| `annotations` | live-page marks the message carried: `{marker, comment, screenshot, descriptor}`; `descriptor.kind` is `element`, `region`, or `page`. Their kept screenshots are the last `attachments`, in order |
| `deliveryFailures` | the chats that refused this reply: `{channel, chat?, reason}` each — a lost message the room states rather than hides |
| `noReply` | `true` on an assistant reply that was a reserved word alone (`NO_REPLY`, or `HEARTBEAT_OK` in a chat turn): the assistant chose to send nothing. `content` keeps the word, which the model reads back; absent on every other message |
| `optionalContent` | adapter-namespaced extras like `completion.reasoning_content`; domain never interprets values |

Hydration (`decodeMessage`) goes through the public entity constructors
and setters — there is no reconstitute seam — and stored enum strings are
validated strictly. An unknown `role`, `userType`, `finishReason`, or tool
`type`/`permission` fails the load as corrupt or forward-incompatible
data rather than silently coercing.

Context delivery changed shape and the stored records migrated with it:
`head`/`announced` are optional meta fields (absent reads as "rebuild"),
and the `injection_to_reminder` file step rewrote every stored
`injection` tool-call record into the user-role `harness` line that
carries the same announcement today — same message id and position, one
`<system-reminder>` envelope per message, `tool_output`/`message_part`
patches of removed calls dropped with them. No `injection` type remains
in the enum, the decoders, or the encoders.

A steer part named no line until the `steer_part_identity` file step
(numbered 2) backfilled it: every assistant message's keyless `steer`
part is paired with the one unclaimed `steer: true` user record of
exact same `content` inside its stream — the numbered segments and the
live tail counted as one stream, each rewrite payload and parked segment
on its own — and that record's message id is written into the part's
`steerInput`. Only a unique one-to-one pair joins; an ambiguous or
unpaired part stays keyless and the transcript draws its text rather
than dropping it. Parts that already carry `steerInput` are never
overwritten, other fields round-trip untouched, and a rerun changes no
file.

Version 6 `agent_options_by_model` copies a released flat `agentOptions` list under the room's current model key and removes `agentOptions`.
Version 7 `dispatch_provenance` finds user lines a released version stored with `origin` `automation` or `board` and no sender (`userType` empty or `origin`, no provenance record), and sets `userType: dispatch` with `dispatch: {source}`. Those lines never held the automation's or ticket's name, so none is written.
Version 8 `worker_takeout` turns every released worker room into an ordinary thread: it removes `workerOf`, `workerGroup`, `workerEnvelope`, and `workerNotify` from the room's `meta.json`, sets `autoContinue` to `off` so an interrupted worker does not resume with full tools, and deletes the `.workers.json` index. Message files are not touched. The room's next turn tells the model that the `worker` record no longer holds.

Version 14 `one_history` moves what released versions kept beside the history into it: an unfinished `stream.jsonl` becomes `reply_stream` or `tool_stream` lines at the end of `active.jsonl`, unless its message or output is there already, and `completions.json` becomes `completion` lines for what still waits and one `completion_read` line for the rest. Both files are removed after the rewrite. A `stream.jsonl` damaged before its last line stops the step, as it stopped the released version.

Version 10 `skill_loop_takeout` retires what the removed skill review pass and skill builder left on disk: every room whose `meta.json` carries a `reviewOf` or a `build` object, the `skill-staging` folder, every hidden entry directly under `skills/` (the `.archive` the loop's reverts used, the reset quarantine, and anything else hidden), all moved into the step's backup directory by rename. Every other room and every learned skill stays untouched.

### Write mechanics

Two primitives cover everything (`conversation.go`):

- `appendLine` opens the file `O_APPEND|O_CREATE`, writes one marshaled
  line, and `fsync`s. This is the hot path — a message or a patch is
  durable in one syscall pair, and concurrent tool results racing to
  persist stay safe because nobody read-modify-writes a stored line.
  Before writing it mirrors `readLines`'s tolerance exactly: it drops a
  final record only when that line fails the same decode/type probe, and a
  complete record that lost its terminator — still decodable, so still a
  record to the reader — is kept, with the missing newline written instead.
  So a new line is never glued onto partial bytes and a tail readers would
  have tolerated is not left behind to turn interior.
- `writeFileAtomic` stages to `<path>.tmp`, `fsync`s, closes, renames over
  the target, then best-effort `fsync`s the directory. A crash mid-write
  leaves the old file or nothing — never a torn target. The file-level
  `fsync` before rename is load-bearing: without it a crash can resurrect
  the name with no contents, and a sealed segment that reads back empty is
  silent history loss rather than an error.

A `sync.Mutex` per repository serializes writers; the store assumes a
single process owns the directory. Every operation additionally holds an
advisory `flock` on `<storage>/conversations/.lock` for its whole
read-modify-write span, so a second instance or process pointed at the
same root serializes instead of tearing staged files or losing meta
updates. The lock is best-effort by platform: it is a real `flock` on
unix, a `LockFileEx` on Windows, and a no-op elsewhere — on those
platforms (or on filesystems like NFS where advisory locks don't bind)
the in-process mutex is the only guard, so the single-owner assumption
still holds.

### `AppendMessage` and `UpdateToolCallOutput`

`AppendMessage` (`append.go`) appends one `message` line to
`active.jsonl`, then bumps `messageCount`/`activeCount` in meta. It
returns `persisted=true` once the line itself is synced, even if the meta
rewrite afterwards fails — the message is already in history; the counter
is only a projection.

`UpdateToolCallOutput` (`updatetool.go`) appends a `tool_output` patch
line carrying raw output, fixed latency, and any media references. Because it is
a pure append with no read-modify-write, parallel tool calls completing
out of order are safe by construction, and a crash mid-batch leaves the
remaining calls honestly pending instead of losing every result.

`RecordDelivery` (`updatetool.go`) appends a `delivery` patch line the
same way; a rewrite that keeps the message re-encodes it with its
`sentFiles` and `receipt` in the `messageRecord`.
`RecordDeliveryFailure` (`updatetool.go`) patches the message's own
record in place instead — a refusal is part of the reply's shape, not a
later append — by decoding the stored line, amending it through the
entity, and rewriting `active.jsonl` atomically; the `deliveryFailures`
field it writes is part of `messageRecord`, so a rewrite that keeps the
message re-encodes it too, and a message that is gone from the live tail
reports not found.

### A reply while it streams

A reply goes into the history while it is being written
([ADR-0031](adr/0031-one-append-only-history.md)). The first `reply_stream`
line reserves the reply's id and names its author and start:

```json
{"type":"reply_stream","messageId":"msg_…","stream":{"author":{ … },"createdAt":"…"},"part":{"kind":"text","text":"Hello, "}}
{"type":"reply_stream","messageId":"msg_…","part":{"kind":"text","text":"here is the answer"}}
{"type":"reply_stream","messageId":"msg_…","call":{"id":"call_…","name":"exec", … }}
{"type":"reply_stream","messageId":"msg_…","callId":"call_…","output":"…"}
{"type":"reply_stream","messageId":"msg_…","callId":"call_…","result":false}
{"type":"message","data":{"id":"msg_…","role":"assistant","content":"","streamed":{"content":25,"parts":3}, … }}
```

Each line holds one piece: a `part`, a `call`, or a call's `output` or `result`
(`true` when it failed). Status, usage, telemetry, and requests that nobody
answered yet leave no line.

The `message` line closes the stream. It repeats nothing the stream holds, and
says how much that is in `streamed`. The writer reads the line back before it
writes it: when the result is not exactly the message, the message is written
whole. The reply's place in the history is its `message` line.

`tool_stream` lines record what a running tool prints, on the message that owns
the call. The call's `tool_output` line closes them, and `previewBytes` says how
much of the output they already hold. One call's recording stops at 64 KB and
ends with a note; its result is stored whole.

**When it is written.** Text, reasoning, tool output, and plans are shown at once
and written together, at most a second or 64 KB later (`streamFlushAfter`,
`streamFlushBytes` in `application/job/replystream.go`). A steer, an approval, an
answer to a question, and media are written before they are shown. So a killed
process or a power cut loses at most the last second of text. When a write fails,
the attempt ends and nothing more is shown.

**After a crash.** A stream without its closing line is invisible to readers.
Startup recovery turns it into an interrupted reply under the reserved id, or
into failed output on the call. Calls that had no result are marked interrupted
and never run again. Only rooms whose record says a turn was running are read
for this. A turn does the same before it reads its room, for a stream that a
storage failure left while the server went on. A room whose history is damaged
is logged and left alone, and opening it reports the damage.

On Windows the folder itself is not synced, because Go does not offer it there,
so a power cut right after a room's first line can lose the file's name.

### Background finishes

A command, a side room, or another background job that ends while nobody waits
for it appends one `completion` line. It waits until a `message` line carries its
receipt (`completionReceipts`) or a `completion_read` line names it; the key is
source, id, and occurrence. The same finish reported again adds nothing.

Nothing counts them on the side. The repository remembers how far it has read
`active.jsonl` and reads only what was appended since (`tail.go`). A sealed
segment is read once, and only when a finish arrives, to learn whether the room
heard of it before. `Compact` seals finishes that were read and keeps the others
in `active.jsonl`. An edit that drops a message keeps what it had read as read. A
copy of a room takes none along.

### `Compact` — sealing history

`Compact` (`compact.go`) is called after the model has produced a summary
of old context. It seals the first `dropBefore` message lines of
`active.jsonl` **verbatim** into `<sealedSegments>.jsonl`, together with
their patches, their stream lines, and the finishes already read. It then
rewrites `active.jsonl` as the summary line and everything else in the order
it had. Patches stay global, so a late output still reaches a call that was
just sealed.

The commit point is `meta.sealedSegments`: the segment file is written
first, then active is rewritten, then meta is bumped. That ordering is
chosen so the surviving bytes can be recovered — a segment file that exists
but is not counted is an orphan that normal readers reject; if the
active rewrite fails the orphaned segment is deleted (the prefix still
exists in the untouched active copy, so the orphan is a pure duplicate);
if only the meta write fails, the uncounted segment is left on disk as the
sole surviving copy of the dropped prefix, available for offline recovery.
Until metadata and numbered files agree, per-conversation reads and writes
fail rather than presenting a partial history or overwriting
an uncommitted era. Stop every NusaShell process using the store and back up
the conversation directory before recovery. Run
`nusashell conversation repair <id> --discard-duplicate` if the orphaned
segment's message lines still lead `active.jsonl` (the active rewrite did
not land). Run `nusashell conversation repair <id> --commit` if the prefix is
absent from active (the active rewrite landed); this validates the stream
and recalculates both message counters. The command refuses the wrong
action. It supports exactly one extra numbered segment; a missing segment
must be restored from backup. A partially overlapping orphan is not a
documented Compact crash window: neither repair action can safely choose
which copy of a message to keep. If the command rejects both actions, leave
the files unchanged and reconcile them manually from a backup. A
different crash window — an edit interrupted inside sealed history —
carries its own roll-forward verb; see `RewriteFrom` below.

`messageCount` grows by one (the summary is a message) and `activeCount`
shrinks to `activeCount - dropBefore + 1`.

### `RewriteFrom` — editing a message

`RewriteFrom` (`rewrite.go`) is the persistence counterpart of
`Conversation.RewriteFrom` — the `/edit` flow. Editing means replacing one
user message's content and discarding everything recorded after it, so the
caller can regenerate the turn. Two shapes:

- **Target in `active.jsonl`** — the common case. The file is truncated
  right after the edited line, whose `content` is patched in place. Every
  line that belongs to a dropped message goes with it, its patches and
  stream lines included. A patch of a message that stays is kept, and so
  are background finishes.
- **Target in sealed segment N** — repromotion. Segments `0..N-1` and N's
  surviving prefix are merged into the new `active.jsonl`, so the model
  regains the full pre-edit era verbatim. The numbered segments are then
  retired and `sealedSegments` resets to the re-globbed count — the next
  `Compact` starts again at `0.jsonl`. Compaction summaries covering later
  eras would lie about discarded content, so they go away with the old
  tail rather than being preserved.

  The merged stream and the retired eras live in different files, so no
  single rename can commit the edit. The protocol instead stages
  everything around a payload name. First the directory is swept of
  rewrite leftovers (`active.jsonl.rewrite`, `*.jsonl.rewrite-old`) — the
  archive just validated, so anything matching is debris, never something
  to publish. The merged stream is then written durable to
  `active.jsonl.rewrite`, each `k.jsonl` is *parked* as
  `k.jsonl.rewrite-old` — renamed, never deleted — with a directory
  fsync, and only then is `active.jsonl` rewritten with the merged
  bytes. That rename is the commit point: before it the canonical stream
  and every era are intact, after it the merged history is truth and the
  parked files are stale copies. A failure before the commit rolls the
  parking back and drops the payload once every canonical name is
  restored — if a rename-back itself fails, the payload stays because it
  is then the only roll-forward source. That leftover is diagnosed as an
  interrupted edit only when the parked set still has the protocol's shape —
  the contiguous prefix `0.jsonl.rewrite-old … j.jsonl.rewrite-old` with
  every surviving numbered segment an index above it. A gapped or otherwise
  wrong-side leftovers state is refused by `--finish-rewrite` (pinned by
  tests in `repair_test.go`) and needs manual reconciliation from a backup;
  only a properly shaped leftover may roll forward, committing an edit the
  user saw fail — no message is lost (the payload carries the merged stream),
  but the outcome is surprising. After it, `recountMeta` resyncs
  the counters (`sealedSegments` re-globs to zero — a parked name is not
  `*.jsonl`) and the payload and parked files are removed, best effort.

  Two states survive a crash inside that window. A payload plus an
  edit-shaped layout is an interrupted edit: every read fails and names
  the fix, `nusashell conversation repair <id> --finish-rewrite`. The
  failure is store-wide for listing, not just for that room: `readMeta`
  fails for it, so `List` — and with it `GET /api/conversations` — errors
  for the whole store and the sidebar stays empty until the room is
  repaired, the same blast radius the Compact-orphan window has. The
  layout is edit-shaped only when it is one the protocol can leave while
  a payload exists — fewer numbered segments than the metadata counts,
  *and* a parked set that is exactly the contiguous prefix
  `0.jsonl.rewrite-old … j.jsonl.rewrite-old` (segments are parked in
  ascending order and never skipped, so a crash mid-parking leaves a mix
  of parked and numbered files) with every surviving numbered segment an
  index above that prefix — or a payload already byte-identical to the
  live tail, where the publish landed and republishing it is a no-op. A
  payload plus a consistent archive is post-commit debris: invisible to
  readers, swept by the next sealed edit, never republished. The payload
  is only removed once the archive validates, so "inconsistent and no
  payload" is a state this code never produces. Any other mismatch — an
  extra segment, a missing numbered file, a gapped or wrong-side parked
  set, manual damage — is not this window; it keeps the mismatch's own
  recovery guidance.

  `--finish-rewrite` rolls forward, never back: it validates the payload
  (newline-terminated, every line a stream record), publishes it over
  `active.jsonl`, deletes every numbered and parked leftover, recounts
  the counters, and removes the payload. There is no abort — the merged
  stream already carries the only surviving copy of the parked eras, so
  publishing is the only safe completion. Run it with the app stopped; a
  second run, a run against a healthy room, or a payload sitting beside a
  mismatch the edit cannot leave refuses cleanly — under-diagnosis is the
  safe direction, since the only alternative is republishing stale bytes
  over live history.

Both paths re-run `entity.EditableMessage` on the stored
`(role, userType)` tuple — only real user messages (`role=user`,
`userType!=system`) are editable; anything else is a 400, and an ID that
is nowhere in history is a 404. After surgery `recountMeta` resyncs the
counters from the actual stream. There is no replay-record alternative by
design: an append-only "edit" line would leave the stale suffix visible to
the model.

### `Delete`

`Delete` (`delete.go`) is `os.RemoveAll` on the conversation directory —
meta, live tail, every sealed segment, `history/`, and `tool-output/` spill files go together.
Spill files are retained until the user deletes the conversation. A missing
directory is a 404.

### The history folder

`history/` holds the thread in a form that an ACP agent can search with its
own `grep`, `sed`, and `jq`. The message store stays the only source: the
folder is derived from it, and NusaShell never reads it back.

| File | Holds |
|---|---|
| `index.md` | which file covers which messages, and commands to search them |
| `part-NNN.md` | the dialogue, short: a `## seq N` heading per message, one line per tool call |
| `part-NNN.jsonl` | the same messages in full, one object per message and one per tool call |
| `checkpoint-NNN.md` | the summary one NusaShell compaction wrote |
| `files/` | a text, tool input, or tool output over 2,000 bytes, whole |
| `.state.json` | which messages each part covers, so the next write can go on from there |

A text over 2,000 bytes is cut in the `.jsonl` line, which then names the
file that has it whole, so one search hit stays small. An output that a tool
already saved under `tool-output/` is named there and not copied. A part ends
at a compaction, or at 96 KB of `.md` or 1 MB of `.jsonl`.

- **Written** before each prompt of the owner's ACP turn, up to the message
  that starts the turn. Only the newest part and the index are rewritten; a
  compaction that renumbers messages rebuilds the folder. A turn of a contact
  or under Always ask writes nothing and is told of no folder.
- **Named** in the agent session's standing instructions, and in the recap a
  fresh session gets. An agent that takes the instructions as its system
  prompt keeps them when it compacts its own context; one that does not gets
  them again after it reports a compaction.
- **Removed** when a message is edited or the thread is cleared, so words
  that left the thread leave the folder; the next agent turn writes it again.
  A branch, a duplicate, and a backup do not carry it.

An agent's own compaction writes no `checkpoint-NNN.md`, because NusaShell
does not store that summary. The dialogue around it is in the parts.

### Two read paths

The port (`infrastructure/domain/repository/conversation.go`) splits reads
by consumer:

- **`Load`** returns the aggregate a turn runs against: meta plus *only*
  `active.jsonl` — the live context the model actually sees. Sealed
  history stays on disk.
- **`Info` / `List` / `LoadAt`** are projections for UIs. `Info` is a
  meta projection with a sealed-filename consistency check; it parses no
  messages. `List` reads every
  conversation's meta, skips directories without a readable one, and
  sorts by `updatedAt` descending. `LoadAt(start, end)` slices the global
  logical history — sealed segments in numeric order, then the tail —
  with clamped indexes and negative-from-end semantics (`LoadAt(id, -10,
  0)` reads the latest 10), backing history browsers and pagination.

When a load includes sealed segments, only files numbered below
`meta.sealedSegments` qualify (`loadMessages`): because `Compact` writes
the segment file before bumping the count, a crash can leave a numbered
file whose prefix the intact active copy still holds — replaying it would
duplicate history, so meta is the authority on what is committed.

Torn-tail tolerance is the other recovery rule (`readLines`): a final
line that fails to decode or has no `type` is dropped, since that is the
signature of a crash mid-append. The writer mirrors that tolerance exactly,
not a narrower one: before appending, `appendLine` probes the true final
line with the same decode/type test. A line that fails it is dropped, but a
record that decodes and carries a `type` is kept even when its terminator
was lost — a missing terminator is not damage to the record, and `readLines`
would have kept it, so the file gains the newline instead of losing the
record. Only that final line is eligible, and the probe is not capped: a
long decodable line is exactly the tail the reader keeps, so the probe reads
it whole. A damaged tail left in place becomes interior corruption on the
next append, after which every read of the room fails; corruption earlier in
the file is reported, not swallowed.

## Providers

Providers are few and operator-configured rather than user-generated, so
`infrastructure/repository/provider/` stores one JSON document per provider
at `providers/<id>.json`. `Save` is atomic — unique temp file via
`os.CreateTemp` (two processes writing the same ID cannot truncate each
other's staged bytes), `fsync`, rename, dir sync — and `List` is a
directory glob. The directory is created `0700` and files `0600` because
records may carry credential references.

### Record format

`providerRecord` (`provider/record.go`):

```json
{
  "id": "openai",
  "name": "OpenAI",
  "style": "completion",
  "endpoint": "https://api.openai.com/v1",
  "apiKey": "secret:provider/openai/api_key",
  "stream": true,
  "models": [ … ]
}
```

`style` is the wire family (`completion`, `responses`, `messages`,
`generatecontent`).
`models` is the catalog; each `modelRecord` mirrors every `Model` field —
`id`, `providerId`, the wire-surface override `style` (empty = inherit the
provider's), the generation parameters (`temperature`, `topP`, `topK`,
`maxOutputTokens`, `presencePenalty`, `frequencyPenalty`, `seed`,
`stopSequences`, `effort`), and catalog metadata (`modelType`,
`contextWindow`, `usableContextWindow`, `outputLimit`, `maxImages`, `name`,
`canonical`, `aliasOf`, `supportedEfforts`, `pricing` with per-million
`inputPerM`/`outputPerM`/`cacheReadPerM`/`cacheWritePerM`,
`inputModalities`, `outputModalities`, `optionalContent`, `addedBy`,
`pricingSource`).
Numeric parameters serialize as pointers' values and are `omitempty` —
unset means "don't send", not zero. `usableContextWindow` is the owner's
usable window below the maximum: optional and omitted when unset, so a
record written before the field existed reads it as unset (an additive
field — no migration is owed). A hand-edited zero, negative, or
above-`contextWindow` value hydrates as unset too: the maximum still
budgets, instead of a total that would starve or overrun the allowance.
`addedBy` is the provenance flag — `owner` for a hand-entered entry,
`api` for one the provider catalog imported. Encoding always writes the
resolved value, so a record written before the field existed reads it as
`api`; that matches import-filled catalogs but also makes a hand-entered
pre-flag id eligible for pruning on the first successful refresh (the
removal is reported like any other), and typing it again stores `owner`.
The next save stores the flag explicitly; an unrecognized value fails
decode like any other enum. `pricingSource` is `owner` only when the
owner wrote the rate card through the provider write; absent means the
catalog's — records written before the field existed carry none and
count as catalog, so no migration is owed. A catalog refresh replaces a
stored card whenever the declared price differs unless the source is
`owner`, which keeps its rates and only gains a missing per-request
rate; a refresh whose prices are unchanged saves nothing. Hydration
again goes through constructors and setters with strict enum parsing,
so a catalog entry round-trips losslessly or fails loudly.

### Credentials are references, never plaintext

The `apiKey` field never holds raw key material once a record goes through
the normal write path. The scheme (`infrastructure/domain/valueobject/
keyref.go`) is two prefixes:

- `"env:NAME"` — resolved at `Load` time via `os.Getenv`. An unset
  variable fails the load rather than resolving to `""` — a silent empty
  key would surface as an upstream 401 with no local explanation. `.env`
  in the working directory feeds this, loaded at boot before config.
- `"secret:<key>"` — resolved through the injected `SecretStore`. The
  canonical key a provider's credential vaults under is
  `provider/<id>/api_key` (`drepo.ProviderSecretKey`), shared by the
  repository and the management plane so both write the same vault entry.

The vault entry's value has two shapes. `provider/<id>/api_key` holds an
api key string, or for an account sign-in one JSON object with
`"kind":"oauth"` and the token fields. A value that starts with `{` must
parse as that object; anything else is an api key.

The account sign-in object is:

```json
{"kind":"oauth","access_token":"...","refresh_token":"...","client_id":"...","expires_at":"<RFC 3339>","account_id":"...","email":"...","name":"...","revoked":true}
```

`client_id` is the issued OAuth client id, optional and omitted when empty;
`revoked` is absent when false; `expires_at` is absent when the vendor
never said. On read, a stored value that starts with `{` must parse as
this object — a malformed `{` value fails the load as a stored
credential error, naming the provider — and any other non-empty value is
an api key.

When a literal key is supplied — `nusashell provider add … --key-stdin`, or a
direct `Save` — the application vaults it under the canonical name and the
record stores only its `secret:` reference. With no `SecretStore` wired, a
literal is **refused** outright: persisting a key into JSON is treated as
a deployment defect, not a fallback. An already-formed `env:`/`secret:`
ref is persisted verbatim, and `""` clears the credential. The upsert
orders its writes vault-first, record-second — an orphaned vault value is
harmless garbage while a dangling `secret:` ref is a broken provider — and
deletes the canonical vault entry once a record stops naming it (a switch
to `env:` or a foreign ref would otherwise leak the old material).

`Delete` removes `<id>.json` plus the canonical vault entry. Conversations
that referenced the provider keep a dangling ID; resolution failure at send
time is the application's fallback.

### Reads: `Load` vs `Inspect`

Like conversations, providers have two read paths split by consumer:

- **`Load` / `List`** are the live path — the record hydrated with the
  credential *resolved* into key material, ready to send against. `List`
  skips records that fail to load (e.g. a dangling `secret:` ref) since it
  backs model pickers.
- **`Inspect` / `InspectList`** are the management-plane reads — the
  aggregate hydrated with *no* key material, plus `ApiKeyRef` carrying the
  raw stored value (a ref, a literal, or `""`). This is what lets an
  update carry the ref forward instead of pinning whatever it resolved
  to, and what lets `provider show` render a record whose credential is
  unresolvable — marked broken rather than hidden. A file that cannot even
  decode still surfaces as a snapshot with `Provider: nil` and a
  best-effort `ApiKeyRef`, so a repair upsert can clean up the vaulted
  material it points at. Only a truly absent ID is 404.

## Application database

`nusashell.db` is opened by `infrastructure/repository/store.Open`: one
connection, `busy_timeout` 5 s, `foreign_keys` on, WAL journaling, and the
file clamped to `0600` (the `-wal`/`-shm` sidecars inherit its mode). The
schema lives in `migration/NNNN_description.sql`, embedded into the binary.
`Open` applies every file whose number exceeds the database's
`PRAGMA user_version`, each in its own transaction, then records the new
version. A database whose version is newer than the binary knows is
refused rather than run against an unknown schema. A schema change is a
new numbered file; a shipped file never changes.

Data that lives in files rather than tables — the conversation rooms'
`meta.json` and `.jsonl` records — migrates by a numbered **file step**,
not SQL. A `migration/` SQL file creates the `file_migrations` ledger
(`version`, `name`, `applied_at`); at `serve` startup, after the storage
lease is held and before any request is served,
`infrastructure/repository/filemigration.Run` applies each pending step
in version order and records it only after the step returns success. A
ledger version newer than the binary knows is refused like a newer
database. Each step must be idempotent — a crash mid-step leaves no row,
so the next boot reruns it and already-converted files are skipped. A
step backs up every file it changes under
`<storage>/backups/file-migrations/<version>_<name>/<convID>/<file>`
before writing it atomically. Conversation steps live in
`infrastructure/repository/conversation` and are exported as
`FileMigrationSteps()`; `cmd/nusashell/wire.go` joins them into one list, so
admin CLIs that open the store directly never run them. An extend restore
merges rooms into an install whose ledger already names every step, so its
apply runs the same list over `extend/storage/` before anything is
published; a replace restore brings the archive's own ledger and leaves the
work to `Run`.

| Table | Contents |
|---|---|
| `owner` | one row: the bcrypt hash of the owner password |
| `sessions` | login sessions: SHA-256 of the cookie token, the CSRF token, created / last-seen / expiry times (unix seconds) |
| `projects` | projects: id, name, `folders` (JSON array of absolute paths, first = primary), pinned, instructions, `memory_global_enabled` / `memory_project_enabled` (integer booleans gating agent memory reach; migration `0065_project_memory_access.sql` defaults existing rows to enabled), `local_models_only` (integer boolean; migration `0071_project_local_models.sql` defaults existing rows to off), created / updated times (unix nanoseconds, compared exactly to refuse stale edits) |
| `channel_links` | which room a chat talks to: key (`channel`, `chat_id`, `thread_id`) → `conversation_id`, display name, group flag. A chat has one room; a room may have many chats |
| `channel_inbound` | (`channel`, `message_id`) of messages already taken, so a redelivered message runs once; pruned after a week |
| `channel_settings` | one JSON document per key: each channel's settings (group policy, receipts, pacing) and the Telegram update offset (`telegram.offset`). Who may talk is not here; it is the contact tables below |
| `contacts` | one person each (ADR-0015): `id`, `name`, `notes`, `brief` (the owner's register brief, rendered at request time only), `model` (serving-model JSON: an agent, or provider + model; `{}` = Chat channels model), `policy` (`owner`/`trusted`/`guest`/`blocked`; one `owner` at most), `enabled` (0 = Off everywhere), `off_channels` (JSON list of the channels an enabled contact is Off on; `[]` = none), created / updated times (unix seconds) |
| `contact_identities` | (`channel`, `external_id`) → `contact_id`: a person's address on a channel — a WhatsApp JID without its device part, a Telegram user id; one contact per address. Deleting a contact deletes its addresses |
| `contact_groups` | (`channel`, `chat_id`) of each group the assistant may answer in: `name` (mirrors the channel's group title: WhatsApp reports titles on connect, on a rename, and when a message's title is first fetched; Telegram on any group message whose title changed — whether or not the message is answered. Only registered groups are renamed), `brief` (the group's register brief), `model` (serving-model JSON as on `contacts`), `guard` (checkpoint toggles JSON: `input`/`tool`/`reply`; in a group these replace members' own), `ceiling` (a policy), `member_default` (`refuse`/`ask`/`guest`), created time |
| `access_policies` | owner-defined policies by `id`: `rules` (the grant set as JSON, including its `guard` block — checkpoints, the owner's instructions to the guard, and the sensitive MCP servers; a contact's `access_override` may replace that block whole) |
| `contact_channel_rules` | per channel, what a stranger's direct chat gets (`unknown_sender`) and what a message that arrives while the room's turn runs does (`intake`: `queue` — the default — or `steer`, ADR-0015 §7), and what a chat gets back from a turn it started (`replies`: `final` — the default — or `progress`, ADR-0015 §9); no row is `refuse`/`queue`/`final` |
| `contact_requests` | senders turned away: (`channel`, `external_id`, `chat_id`), `name`, `chat_name` (the group's title as the channel last reported it; empty in a direct chat), `is_group`, first / last time, `count`; the newest 200 are kept |
| `guard_decisions` | the guard's audit log (ADR-0015 §4): `id`, `at_ms`, `conversation_id`, `channel`, `contact_id`, `contact_name`, `checkpoint` (`input`/`tool`/`reply`), `decision` (`allow`/`deny` — binary, and a question the guard could not judge is a deny), `reason` (a mechanical summary with the pick's confidence — the decision model returns no prose), `failed` (fail-closed: no model, an error, the timeout, or a refusal), `confidence` (the pick's confidence, 0 when none), latency and token counts, and the guard `model` (`provider/model`). Migration 0037 rewrote older `escalate` rows as `deny` and dropped the `resolution` column: a verdict is final. Migration 0053 added the configuration-change kind (#126): `kind` (`decision` default | `change`), `actor`, `scope_kind` (`policy`/`contact`/`group`), `scope_id`, `checkpoints_before`/`checkpoints_after` (JSON `{input,tool,reply}`, `''` on decision rows), and `guard_assigned` — a change row leaves `checkpoint`/`decision` empty and commits in the same transaction as the owner save it records |
| `model_calls` | the telemetry ledger (migrations 0034, 0063, 0073, 0080, 0081, 0082, 0085, 0088, 0089, 0090, 0091): one row per model call — a provider request (`runtime` `harness`, `runtime_id` the provider) or one agent turn (`runtime` `agent`, `runtime_id` the agent; studio is never recorded). `at_ms`, `conversation_id`, `model`, `purpose` (`turn`/`compact`/`keepalive`/`title`/`hello`/`commit_message`/`enhance`/`memory`/`agent_search`/`guard`/`utility`/`image`/`video`/`speech`/`transcription`/`music`/`embedding`/`rerank`/`search` — one row per call, however many requests a batch or a video job took; speech on this machine has `runtime_id` `offline`, and a web search on a key has the service's name, `brave`, `serper`, or `tavily`), `stream`, `failed`, `status_code`, `error_kind`, `error` (public message, ≤500 runes), `finish_reason`, token counts (`input` uncached, `cache_read`, `cache_write`, `output`), `cost_usd` (NULL when no price is known — a harness call on a model with no price set and no catalog match, or an agent turn whose agent reports no cost; an agent row otherwise carries the agent-reported per-turn USD cost), `media_input` (the image and audio part of `input`), `images`, `characters`, `seconds`, `searches` (what the call is billed by where tokens are not the measure; 0 when it has none or nobody could measure it), `resolution` (the image or video size asked for), `cost_estimated` (1 when `cost_usd` is a public or API price rather than a charge), `estimate_eligible` (whether a public price may fill a missing cost, decided at send time), `service` (the billing service of the provider's endpoint at send time), `duration_ms`, `ttft_ms`, `output_estimated` (1 when `output` is an estimate), `model_ms` (the time the model had the work), `request_bytes`, `messages`, `tools`, `tool_schema_bytes`, and raw wire token counters (`raw_input`, `raw_cache_read`, `raw_cache_write`, `raw_cache_creation_input`, `raw_output`, `raw_total`). Each raw counter is NULL when the runtime did not report it — migration 0080 backfills nothing, so rows written before it read unknown — while a stored 0 is a reported zero; the normalized token counts, aggregates, and pricing remain the accounting values. Rows older than 90 days are pruned at start and daily. Read via `GET /api/telemetry/usage` and `/api/telemetry/calls` |
| `automations` | scheduled prompts: name, prompt, runtime (`agent_id` or `provider_id` + `model_id`), schedule (`schedule_kind` `once`/`cron`, `cron`, `run_at`, `timezone`), `thread` (`new`/`same`) and the kept `conversation_id`, `project_id`, result chat (`notify_channel`, `notify_chat`, `notify_thread`), `expires_at`, `enabled`, `next_run_at`, `version`, created / updated times. Times are unix nanoseconds, `0` = unset. `version` grows on every write and guards claims and saves against each other; `updated_at` changes only on owner edits and refuses an edit based on a stale read |
| `browser_logins` | logins saved in a browser profile: `profile`, `origin`, `username` (unique together), created / updated times. Passwords live in `secrets.db` under `browser-login/<id>` |
| `mcp_servers` | the owner's MCP servers: `name` (unique), `transport`, `command`, `args` (JSON), `url`, `enabled`, created / updated times. Environment and header values live in `secrets.db` under `mcp/<id>` |
| `approval_rules` | a room's "always allow" answers: `conversation_id`, `agent_id`, `action` (the tool action kind; unique with the room), created time. Deleting a room deletes its rules |
| `chat_messages` | messages a channel account saw or sent, for search: (`channel`, `chat_id`, `message_id`) unique, sender id and name, chat name, `at_ms`, from-me and group flags, `text`, `raw` (the channel's own payload, protojson for WhatsApp), `is_live` (a history-sync copy never replaces a live one), `explicit` (sent by `nusashell channel … send`; votes on such a poll reach the room as text), `receipt`. An integer `id` keeps the FTS5 index `chat_messages_fts` (over `text`, kept by triggers) stable. A revoke clears `text`/`raw`; `retentionDays` drops old rows daily |
| `automation_runs` | one row per firing: scheduled / started / ended times, the thread it ran in, `status` (`running`, `completed`, `failed`, `cancelled`, `interrupted`), and a note; the newest 100 per automation are kept, and they are deleted with their automation |
| `file_migrations` | the file-step ledger (migration 0055): `version` (the step's number, contiguous from 1), `name`, `applied_at` — one row per file migration that ran at `serve` startup; see the file-step paragraph above |

`at_ms` marks the model-call attempt start. `duration_ms` is one provider HTTP
request for harness rows, and the whole ACP prompt turn for agent rows; an
agent turn can include local tool execution and waits such as `sidekick_wait`.
`ttft_ms` is a harness stream's first payload, and for an agent row the wait
from the prompt write to the agent's first activity — which may be a tool call,
not text. A unary harness request has no TTFT sample.

An agent row carries only what the ACP update stream let NusaShell measure, and
says so. When the prompt result reports no output tokens, `output` is an
estimate — about four characters per token of the reasoning, tool input, and
answer the agent streamed, with each message and each call's input counted once
however often it is re-sent, the same heuristic as the conversation's context
estimate — and `output_estimated` is 1. Provider-reported output always wins and
keeps the flag 0, and the estimate is never written over it. It feeds a cost estimate only beside input the agent reported; a turn with no reported input has no cost. An estimate counts in the token totals — `output`
is a plain `SUM` — and in the charts exactly like a provider count; the row's own
flag is the only thing that says which it was, and only a `runtime: agent` row
can carry one. Input and cache counts are never estimated: the
stream hides the system prompt, compaction, and the agent's own internal model
calls, and `usage_update` reports are context-window occupancy, not call
accounting.

A call with no reported price gets a cost estimate, stored with `cost_estimated` 1. NusaShell reads two public price lists once a day, without a key and without sending anything about your calls: OpenRouter's model list for text, and the list the LiteLLM project keeps on GitHub for embedding, rerank, search, image, video, speech, transcription, and music models. It matches them by model name. Where only hosts that resell an open model publish a price, the cheapest one counts. An embedding is priced by its tokens; a media call by its tokens when the provider reported them, else by the image, second, or character its maker bills; a rerank or search by the query, and a search the thread's own model ran by that model's tokens.

The estimate is a list price, not a charge. A call on a ChatGPT plan carries the API price of the same call so the two can be compared, also when the price comes from the provider's own rate card, and a model on this machine the price of its public namesake. A reported cost is never overwritten. Migration 0090 rebuilt the table with the embedding, rerank, and search purposes and the unit columns, and made the plan calls that migration 0089 had left out estimable again. Migration 0091 rebuilt it once more so each one-shot text task records its own purpose (`hello`, `commit_message`, `enhance`, `memory`, `agent_search`); rows recorded before it keep `utility`.

`model_ms` is the time the model had the work, and `output / model_ms` is a
row's speed. A harness row's is its request. An agent row's is the turn less the
union of its tool runs and its questions to the owner: a call runs from the last
update that still changed its input, or its `in_progress`, to its terminal
status, and one still open when the model writes again counts as gone to the
background. The first-token wait stays in for both, because hidden reasoning is
in `output` and happens there; this is OpenRouter's definition of throughput.
It is 0, and no speed is shown, when unmeasured: agent rows from before
migration 0082, and turns whose agent reported fewer tokens than it visibly
streamed (Devin reports only the last model request of a turn).

An agent reply's text and reasoning parts are keyed the same way: a chunk
appends to the message it names and a whole-message `agent_message` /
`agent_thought` replaces that message's content, so one message keeps one part
and a reply streamed as chunks and later re-sent whole is never stored twice.
A replacement cannot retract deltas already sent: the live view keeps what
streamed, and the stored reply is what the room shows when the turn ends.

Project membership lives on each conversation's own `meta.json`
(`projectId`), not in this table: a room's record stays complete on its
own, and deleting a project rewrites only its members' metadata.
Deleting an automation keeps the threads its runs wrote; at start, runs
still `running` from a previous process become `interrupted`.

Channel credentials stay out of this database: the Telegram bot token is a
secret-store entry (`channel/telegram/token`), and WhatsApp keeps its
device identity in its own `whatsapp.db` (the whatsmeow store). Deleting a
room deletes its `channel_links` rows.

The session cookie's token itself is never stored, so a copied database
cannot be replayed as a login. Sessions slide: a request more than an hour
after the last renewal extends the expiry to 30 days from then.

## Secret store

`secrets.db` sits at the storage root and implements the `SecretStore`
port (`infrastructure/domain/repository/secret.go`) on SQLite via
`modernc.org/sqlite` — a pure-Go driver, so the binary needs zero cgo.
The schema is one table created at open
(`infrastructure/repository/secret/secret.go`):

```sql
CREATE TABLE IF NOT EXISTS secrets (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
)
```

`Set` upserts (preserving `created_at`), `Get` and `Delete` return the
apperror 404 for absent keys. The handle is capped at one connection and
runs `PRAGMA busy_timeout = 5000` so a short-lived writer like
`nusashell provider add --key-stdin` retries while the server's open store
holds the write lock instead of failing instantly with `SQLITE_BUSY`.
The file is `chmod 0600` — including a pre-existing looser-mode file, which
`New` fixes on open — inside a `0700` parent.

Values are sealed with AES-256-GCM. The 32-byte key sits base64-encoded in
`secrets.key` beside the database (created `0600` on first open, never
overwritten). Each value is stored as base64(nonce ‖ ciphertext) with the
entry's name as associated data, so a value copied onto another name does
not open. A value that does not open under the current key — written
before sealing, or under a lost key — reads as absent (404), so it is set
again like a missing one. The key and the database live side by side: sealing protects a
copied database or backup, not a reader of the whole storage directory.

An SSH machine's password, pasted private key, and passphrase are entries
named `ssh/<target id>/password`, `.../private_key`, and `.../passphrase`.
The `ssh_targets` row holds only which way the machine signs in (`auth`,
migration `0078`); the entries it no longer uses are deleted with the edit
that stops using them, or with the machine.

Model combos are rows of `combos` (migration `0095`): the name, the mode, and
`members`, a JSON array in order. Which member a round-robin combo starts
with next is counted in memory and starts over with the process.

A Docker template's secrets are entries named `docker/<template id>/env/<name>`
(`docker_templates`, `docker_containers`, and `docker_state`, migration
`0093`). The rows hold the names only. `docker_hosts` (migration `0094`) keeps
how other Dockers are reached: an SSH machine's id, or an address and the path
of the folder with its certificates, never the certificates. What is in a container is not in
NusaShell's storage and not in its backup: it lives in Docker, as a container
and a volume that carry NusaShell's label.

## Diagnostic log

`logs/` implements the `Logger` port — a write-only diagnostic sink for
provider traffic, kept deliberately separate from conversation history.
`infrastructure/repository/log/` reuses the segment pattern: a live
`active.jsonl` (mode `0600`) plus numbered compressed archives `0.jsonl.gz`,
`1.jsonl.gz`, ….

The same directory holds the server's own log, `server-YYYY-MM-DD.log`
(mode `0600`): `cmd/nusashell/serve.go` tees the default slog output and the
startup address lines there beside standard error, one file per local day.
A restart on the same day appends to the day's file; the file changes at
local midnight, and files older than today plus the six previous days are
deleted. Only names matching `server-YYYY-MM-DD.log` are pruned —
`active.jsonl` and any other file are left alone.

### Entry shape

Each line is a `record{ts, kind, data}` envelope — timestamp, a grep tag,
and the scrubbed payload. The completion adapter
(`infrastructure/service/core/text/completion/`) emits kinds
`provider.request`, `provider.response` (`request_id`, `model`),
`provider.error` (`status`, `request_id`), and `provider.stream`
(chunk count). Per-call metrics (usage deltas, duration, TTFT, finish
verdict, status/error) are no longer a diagnostic-log kind — they live
in the `model_calls` table of the application database, which the
telemetry pages read. Request/response/stream bodies are omitted before persistence.
Append failures are swallowed at the call site — diagnostics must
never break a send.

### The redact pipeline

Before anything reaches the file, `Append` marshals the entry to JSON and
unmarshals it back into `any` — normalizing means `json.RawMessage` or
struct payloads cannot bypass the scrubber — then applies a `Redact`
function per entry. The default is `redact.Value`
(`infrastructure/redact/redact.go`), which deep-walks maps/slices/strings
and replaces matches with `"***"`:

- map keys matching a credential pattern (case-insensitive, tolerant of
  separators): `api[-_]?key`, `access[-_]?token`, `auth[-_]?token`,
  `authorization`, `bearer`, `credential`, `password`, `secret`,
  `x-api-key`, `set-cookie`, `cookie`;
- secret-shaped strings anywhere: `Bearer …` header values, `sk-…` and
  `AIza…` API keys, and `-----BEGIN … PRIVATE KEY-----` PEM blocks.

On top of that, `cmd/nusashell/wire.go` installs a stricter redactor —
`redact.WithoutBodies`: `provider.request` entries are omitted entirely
(the normalized payload has no `body` key but would leak `messages`
content), `redact.Value` runs over the rest, then the `body`
key is deleted from map payloads, chunk lists collapse to `{"chunks": n}`, and
anything else becomes `{"omitted": true}`. The log retains event kinds
and counts without duplicating conversation content.

### Rotation and resume

`log.max_lines` (`LogConfig.MaxLines`, default 2000) rotates
`active.jsonl` once it holds that many records: the file is compressed to
the next numbered `.jsonl.gz` archive (`max+1`) and a fresh active file is opened.
`log.max_files` (`MaxFiles`, default 9) caps sealed archives — the oldest
are deleted past the cap. Zero selects the defaults; `Normalize` clamps
configured values to these maxima.

`New` resumes across restarts: it enumerates existing numbered segments so
numbering continues, and `prepareActive` scans the existing
`active.jsonl` before it is reopened — fail-stop, unlike the
conversation stream's torn-tail-only tolerance. The file is truncated at
the *first* line that is not a complete valid record, so a torn or
corrupt line drops itself and everything after it; the surviving prefix
is then counted so the rotation threshold accounts for prior runs. The
truncation is what lets `O_APPEND` reopen safely — a new record can
never be glued onto partial bytes — and for a diagnostic sink a lost
tail is cheaper than a misread stream. If rotation itself fails, the
logger reopens the active file rather than going permanently dead;
sealed segments stay intact.

The read side (`LogReader`, implemented on the same `*Logger`) serves
`GET /api/telemetry/diagnostics`: newest-first paging across
`active.jsonl` and the sealed `.jsonl.gz` archives (highest segment
first), filtered by kind (exact, or a `provider.`-style prefix), a
case-insensitive substring of the raw line, and a `before` timestamp
cursor. Undecodable lines are skipped, never fatal to the page. The
active file is read under the logger's mutex so a read cannot race a
rotation; sealed archives are immutable and read unlocked.

## Backup archives

`nusashell backup create` (and the WebUI's Backup page) writes one
archive file — a plain `.zip`, or a sealed `.nsbak` when a password is
given. The job builds it in a private `nusashell-backup-job-*` directory
under the OS temp dir — never under `storage.dir` or the repository —
and a succeeded archive waits 15 minutes for download before it is
discarded; crash leftovers are swept once they are an hour old.

The zip layout: `manifest.json` is written last; `config.json` sits at
the root (the config file lives outside `storage.dir`); everything else
mirrors the root as `storage/<path>` — `storage/nusashell.db`,
`storage/providers/…`, `storage/conversations/<id>/…`, and so on.
`manifest.json` records the app version, migration number, creation
time, the selected categories, the threads that were busy, whether an
owner password exists, and every payload file's entry name, category,
size, and SHA-256 — the per-file integrity list restore verifies.

A backup of all six categories is whole: `storage/nusashell.db` rides
along as a `VACUUM INTO` snapshot and `hasOwnerPassword` reports whether
it holds an owner row (the hash itself is never read out). Any partial
selection never copies the database — the DB-backed parts export as
`domains/*.json` documents instead: `projects.json`,
`automations.json`, `mcp_servers.json`, and `channel_settings.json`
under `settings`, `memories.json` under `memory`. Each is a
`{"<domain>": [...]}` record list in the shape
`valueobject.Exported*` defines; MCP env/header values appear only when
`credentials` is in the selection, otherwise the documents carry key
names alone, and automation run history, memory embeddings, and
proposals are never exported. Project records carry
`memoryGlobalEnabled`, `memoryProjectEnabled`, and `localModelsOnly`;
a document written before a field existed restores the released default
(memory enabled, local-models-only off). A memory record carries its
`machine`; one written before the field existed restores as shared for
`user` and `feedback` and `local` for the rest. `hasOwnerPassword`
stays false for a partial selection because no `nusashell.db` rides along.

A `.nsbak` is the zip sealed in the envelope
`infrastructure/repository/backup/seal.go` defines: magic `NSBAK\x00`,
scrypt parameters (N=2^15, r=8, p=1) and a 16-byte salt in a 32-byte
header used as GCM AAD, then the plaintext sealed in 64 KiB AES-256-GCM
chunks — each chunk's nonce carries a counter and a last-chunk flag, and
a final flagged chunk is always written even when empty, so a truncated
file fails rather than reading short. The password is never stored;
wrong password and damage report the same error.

## Restore staging

A confirmed restore waits beside the storage root at
`<storage.dir>.restore-staging/` (0700) — never inside the live tree —
until the restart applies it. `pending.json` is the apply marker; its
absence means the area is an interrupted intake and is swept at
startup. Inside it:

- `incoming.bin` / `archive.zip` — the raw upload and its validated
  plain zip; `archive.zip` is deleted once the extracted tree is
  staged, so no second plaintext copy outlives the confirm.
- `root/` + `config.json` — the replace mode's staged tree: the
  archive's whole `storage/**` plus its config document.
- `extend/storage/` — the extend mode's staged payload tree: the
  selected categories' file payloads (`conversations/`, `uploads/`,
  `picks/`, `logs/`, `providers/`, `agents/`, `browser/`
  profiles, `whatsapp.db`), laid out as `storage/<path>` under
  `extend/`. `StageArchiveCategories` always creates
  `extend/storage` — even for a selection that staged zero entries —
  and refuses any entry whose manifest category does not own its
  storage root. `recordings/` entries, which archives written by 0.2.0
  carry, are skipped in both modes: browser recording was removed.
- `extend/file-migrations/` — what the file steps backed up while they
  converted `extend/storage/`; it goes with the rest of staging.
- `extend/input/` — the extend mode's merge inputs, never published as
  files: `config.json`, the scoped `domains/*.json` documents, the
  whole-archive `storage/nusashell.db` when settings, memory, or the
  D9 opt-in needs it, and the credential pair
  `storage/secrets.db`/`secrets.key` when credentials are selected.
- `extend/work/` — the extend apply's private working copies, built
  before any live item moves: a clone of the live `nusashell.db` (with
  its `-wal`, never `-shm`) merged with the selected domain content and
  finalized single-file, and — only when credentials need it — a clone
  of the vault pair merged through the secret store. What publishes is
  `work/nusashell.db` → `nusashell.db`, `work/vault/secrets.db` →
  `secrets.db`, and `work/vault/secrets.key` → `secrets.key` only when
  the target had no key.
- `journal.jsonl` — the extend apply's write-ahead undo log: every
  `displace` (live path → pre-restore dir) and `place` (staged path →
  live path, with its staging-relative source) is appended and fsync'd
  before the move runs. Recovery replays it in reverse by filesystem
  facts — a torn final line is dropped because its operation never
  ran.
- `restore-previous-config.json` — the saved copy of the
  pre-restore config: for replace it is written during the apply, for
  extend during preparation when `settings` carries a config document,
  and a second copy lands in the pre-restore dir after a successful
  extend config write. Kept until the marker commits so every rollback
  retry can restore it; the extend marker's `configWritePending` /
  `configExisted` flags record the pending overwrite before it happens
  so recovery restores the previous bytes — or removes the file when
  none existed — idempotently.

`pending.json` itself carries `state` (`staged` → `applying`), `mode`,
`categories`, manifest facts, the D9 choice, the pre-restore dir name,
and — for extend — the room `renames` decided at confirm; it never
holds a password or secret. The commit point is removing
`pending.json` first: the journal and the rest of staging may only go
after the marker is gone, on success and on rollback alike.

On apply, replace renames the live root to
`<storage.dir>.pre-restore-<UTC timestamp>` — a name proven free and
recorded in the marker before the mark, so a foreign directory is never
read, written, or deleted — while extend parks each displaced original
under the same sibling at its storage-relative path and keeps it
whenever anything remains, reporting it as `preRestorePath` in
`restore-result.json` (written into the live root, cleared by
`DELETE /api/restore/result`). Extend's archive logs tree lands under
`logs/restored-<UTC timestamp>`, taking a `-1`, `-2`, … suffix when a
same-timestamp tree already exists. A replaced database's live
`-journal`/`-shm`/`-wal` sidecars are displaced ahead of its main file
in deterministic order, and the merged config document is written to
the configured path — never a path the archive named — with the
target's `storage.dir` and `server.*` preserved. Browser profiles whose
effective `browser.dir` resolves outside `<storage>/browser` are
skipped and reported by relative name in the result's `skipped`, never
written outside the storage lease.

## File permissions at a glance

| Path | Mode | Reason |
|---|---|---|
| `nusashell.db` | `0600` | password hash and session records |
| `agents/` and `agents/<id>.json` | `0700` / `0600` | launch environment references |
| `providers/` | `0700` | records may carry credential references |
| `providers/<id>.json` | `0600` | same |
| `conversations/<id>/` and its files | `0755` / `0644` | conversation content, no refs |
| `conversations/<id>/tool-output/*.log` | `0600` | conversation-owned full tool output |
| `conversations/<id>/history/` and its files | `0700` / `0600` | the thread's messages with tool inputs and outputs, for its own ACP agent |
| `logs/active.jsonl` | `0600` | may carry opted-in payloads |
| `logs/server-YYYY-MM-DD.log` | `0600` | server's own log, one file per local day |
| `secrets.db` | `0600` under `0700` parent | key material, sealed |
| `secrets.key` | `0600` | the sealing key |

## See also

- [Architecture](./architecture.md) — where repositories sit in the layering
- [Domain model](./domain-model.md) — the entities these records hydrate into
- [Adapters](./adapters.md) — who writes the diagnostic log
- [CLI guide](./cli-guide.md) — `provider add/set`, `/compact`, `/edit` from the operator side
- [Extending](./extending.md) — implementing the repository ports against a different backend
- [README](../README.md)
