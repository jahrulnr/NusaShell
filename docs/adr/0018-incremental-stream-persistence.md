# ADR-0018: Incremental stream persistence — the pre-publication reply journal

## Status

**Partly replaced by [ADR-0030](0030-one-append-only-history.md) — 2027-01-02.**
There is no `stream.jsonl` any more: a reply streams into the room's own history.
ADR-0030 lists which parts below still hold.

**Accepted — 2026-12-19, ticket #302.** This decision composes with
ADR-0004, ADR-0005, and ADR-0008. It does not re-open ADR-0004's rejection
of a post-publication background journal: that design was wrong for the
guarantee examined here because it would publish first and persist later.
The durable unit below is synced **before** the event it carries may
publish.

ADR-0008 still owns conversation mutation ordering. The journal is not a
second writer to the room aggregate and does not make callbacks safe to
touch `Conversation`; it is a room-scoped evidence file written through
the repository port by the turn's serialized event path.

## Context

Before this change, assistant output committed at model-step boundaries.
Text, reasoning, media, plan entries, interaction resolutions, and agent
tool activity accumulated in memory while the client watched them stream;
a SIGKILL, power loss, or OOM mid-step lost everything since the previous
commit. A tool that streamed output after its model step had the same
problem at a smaller scale: its final output patch was durable, but chunks
already shown before the patch were not.

Two measurements shaped the design. For 1,000 chunks of 128 bytes on the
development host's ext4/NVMe storage, appending one record with one fsync
wrote about 150 KB in 1.06–1.10 s, while atomically rewriting the growing
snapshot after every chunk wrote about 75 MB in 2.44–2.52 s. The first
append-only implementation still re-validated the whole journal on every
append: 1,000 records cost about 105 MB of logical reads, and 10,000
records cost about 7.96 GB and 38.8–60.3 s. Caching the validated tail
under the repository lock reduced the hot path to about 1.2 KB of logical
reads at both sizes; writes stay roughly one compact record per event
(about 152 B in the benchmark), plus the unavoidable fsync cost.

The performance answer is therefore not "journaling is cheap". It is:
append-only records are small enough, but only if validation is linear and
the durability boundary stays explicit.

## Decision

### 1. The canonical transcript stays ordinary history

`active.jsonl` and sealed segments remain the only transcript readers,
search index input, export source, compaction input, and provider replay
source. A new per-room `stream.jsonl` is additive crash evidence, never a
parallel history that readers fold into the room. A missing journal means
nothing is pending. A present journal means the last process died or failed
before the canonical commit/clear sequence finished.

The journal file is private (`0600`) and lives beside the room's metadata.
Backup snapshots copy it under the same storage lock as the rest of the
room, and restore carries it with the room. Because the file is additive
and only exists in unreleased builds, no migration is owed.

### 2. One typed journal contract covers reply streams and tool previews

The first record carries a header plus the first transcript piece. In
reply mode the header reserves the reply message ID, author, and creation
time before any event publishes. The interrupted projection and the final
canonical reply use that same identity, so recovery after a crash between
canonical append and journal clear reconciles by ID instead of
duplicating the reply.

Subsequent pieces carry one transcript fact: text or reasoning fragments,
a plan replacement, media, a resolved approval or elicitation, a steer
fold, a tool-call introduction, tool output, or a tool verdict. Request,
status, clock, telemetry, usage, notice, title, and finished events do not
journal: they are control or diagnostic flow, not transcript data already
owed to history.

A provider tool preview uses the second mode. Its header names the already
canonical assistant message and origin tool call whose output is streaming,
and only output chunks for that call are valid pieces. The terminal verdict
and attachments are not journaled in this mode; the normal canonical
`UpdateToolCallOutput` patch is itself the durability boundary, and the
result event publishes only after that patch and journal clear succeed.

Direct resolution cards that are not part of a reply stream — provider
`ask_owner`'s elicitation part is the current case — use the stronger
canonical ordering instead: `AppendMessagePart` must succeed before the
resolved event may publish. A failure suppresses the publication; a
non-blocking question whose turn already moved on logs the storage failure
rather than retroactively failing that turn. A consumed non-blocking answer
may still ride the broker's injection inbox as model input: that delivery
path is not proof that the transcript card landed, and it must not be
rolled back merely because the card's persistence failed.

### 3. Persistence precedes publication, and failure is fail-closed

Every durable stream event is appended and fsynced before the event
handler may publish it. There is deliberately no post-publication batching
in this initial delivery. If a journal write fails:

- the affected event does not publish;
- later events stay suppressed;
- only the prompt/step attempt context is canceled, never the room's whole
  job context;
- rate-limit or transient retry branches do not run once reply output has
  journaled;
- the canonical commit for that attempt is refused rather than writing an
  unfiltered message; and
- the durable prefix remains in `stream.jsonl` for boot recovery.

Control events may pass before the journal starts, but once the recorder
has latched a storage error nothing further claims durability. Detached
contexts are used for journal I/O where cancellation of the turn must not
erase output the owner already watched.

### 4. Validation is linear on the hot path and strict on recovery

The repository validates the journal on a cache miss, then appends under
the room store lock and advances a validated file-stat cursor after each
successful fsync. A matching inode, size, and mtime prove that no write
outside this repository instance happened, because all repository writes
serialize through the same lock. Any detectable change revalidates the
whole file. External edits that preserve inode, size, and mtime remain
unsupported live-storage mutation.

A torn final line is crash debris and may be repaired or ignored according
to the existing tail rules. Damage on any earlier line is corruption: the
append fails closed and the file is not recreated. Recovery always reads
and validates the full journal afresh.

### 5. Canonical commit, outcome save, then clear

A successful provider step commits its assistant message through the
stream-aware persistence path. A journaled message adopts the reserved ID;
unjournaled messages keep the ordinary append path. The persistence
operation is idempotent by message ID and reconciles active/global count
metadata when a crash landed the history row but not its metadata. It
refuses inconsistent metadata rather than guessing.

For an ACP Prompt/Follow, the runtime still assembles its definitive
messages when the prompt returns. The last assistant message adopts the
journal's reserved ID; other messages append ordinarily. The journal is
cleared only after both the canonical message commit and the outcome save
land. A crash at any earlier point leaves evidence for the next boot.

A tool preview clears only after its canonical output patch lands, and the
terminal tool-result event publishes after the clear. This ordering keeps
the published terminal state honest: once a client can see the result, the
shadow copy no longer exists. If any preview write fails — including the
synthesized settled-output chunk a one-shot tool emits after `Execute`
returns — the canonical patch is refused as well: the result was never
watched, so the failed tool call is left pending with its durable prefix
for recovery instead of settling ahead of the terminal publication path.

### 6. Boot recovery owns materialization

Startup recovery runs before #301 death-settle, continuation eligibility,
input drain, and request serving. `serve` refuses to start over a journal
that cannot be reconciled. A room that is live in the current process is
not recovered underneath itself.

Recovery of a reply journal materializes one interrupted assistant message
under the reserved identity. Text and reasoning concatenate in arrival
order; plan pieces keep their replacement semantics; media, approval,
elicitation, and steer parts project verbatim; tool activity folds onto
its call. A call with no journaled verdict is marked failed with the
interruption evidence so #301 can read the tail without re-executing it.
Reasoning-only partials recover too.

Recovery of a tool-preview journal reverse-resolves the exact owner
message and origin call named by the header. If canonical output already
exists, canonical truth wins untouched. Otherwise the journaled chunks are
patched onto that call as failed output with
`interrupted — nusashell died before this tool finished`. A missing owner,
wrong message, wrong call type, or inconsistent journal is corruption and
does not clear.

Both recovery paths are idempotent. Neither re-executes a tool, resumes a
provider stream, or asks the model to fill a gap.

### 7. Platform caveat

Each record is file-fsynced before publication on every supported build.
Journal creation and removal also fsync the room directory on Unix-like
platforms. Windows currently skips directory fsync because the Go file API
does not expose that operation there; consequently power-loss durability
of journal creation/removal is not established on Windows even though
record contents are still file-fsynced. This is a documented limit, not a
silent success claim.

## Consequences

### What improves

- A hard death no longer erases output the client already watched merely
  because the model step had not finished.
- A crash between canonical commit and journal cleanup cannot duplicate
  the reply: the reserved message ID makes the next boot reconcile rather
  than append a twin.
- Retry behavior becomes honest. An attempt that already published reply
  output is not replayed as though the owner had never seen it; attempts
  with no published reply keep the existing retry behavior.
- Auto-continue reads canonical interrupted evidence instead of inferring
  state from missing history.
- The repository hot path is linear in journal size. Validation cost is
  paid on first use or after detectable mutation, not per token.

### What it costs

- Streaming now pays one file write and fsync per durable record before
  the client sees it. On latency-sensitive or heavily fragmented streams
  this is measurable and intentional; batching after publication would
  break the guarantee.
- A corrupt journal can prevent startup. That is deliberate: silently
  dropping evidence would convert a storage fault into invisible transcript
  loss.
- The journal adds a second storage artifact operators and backup tooling
  must preserve. Backup does so automatically; manual live-storage edits
  remain unsupported.
- The Windows directory-sync caveat means the full power-loss guarantee is
  platform-limited until a native directory-sync mechanism exists.

## Non-goals

- The journal is not a websocket replay journal and does not replace the
  hub's in-memory live-turn replay.
- It does not make provider streams resumable, rerun interrupted tools, or
  reconstruct side effects outside the transcript record.
- It does not journal transient control, usage, telemetry, notices, titles,
  or unresolved request cards.
- It does not support live edits of storage outside the repository.
- It does not change the public websocket or export wire shape.

## Alternatives considered

### Rewrite the growing assistant message after every chunk

Rejected by measurement and ownership. Rewriting a 1,000-chunk snapshot
amplified writes to about 75 MB versus about 150 KB for append records in
the benchmark, and it makes every reader care about mutable history. The
existing immutable-message and compaction contracts are worth keeping.

### Publish first, journal in the background

Rejected again. That is the ADR-0004 shape and cannot satisfy this
ticket's guarantee: a crash in the publication/persistence gap loses
exactly the watched output the feature exists to preserve.

### Adopt an opencode-style durable projector for every event

Rejected for this delivery. It would be a broader event-sourcing rewrite
of the turn loop, hydration, replay, compaction, and websocket projection.
This change takes the smaller boundary: events that become transcript data
are journaled before publication, while ordinary history remains canonical.

### Journal control and telemetry too

Rejected as noise. Recovery needs transcript facts, not every transient
clock/status/usage update. Persisting them would amplify writes and create
new ownership questions without improving the owner's recovered transcript.
