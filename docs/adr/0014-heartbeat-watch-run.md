# ADR-0014: The heartbeat runs outside NusaBoss's conversation

## Status

**Accepted — 2026-12-07.**

## Context

NusaBoss is one permanent thread that does two jobs: it serves the owner, and
it stands watch over the installation. Today both jobs share one history. Every
heartbeat (hourly) is an event turn in the NusaBoss thread, so:

- **It pays for the whole thread.** A heartbeat replays the full NusaBoss
  history. On 2026-12-07 that was about 835 messages, roughly 410k input
  tokens per heartbeat. A quiet heartbeat (`HEARTBEAT_OK`) is already dropped
  from replay (`Conversation.ModelReplay`). A heartbeat that reported, and
  every tool it ran, stay in the history forever.
- **It never reads the cache.** The owner runs a 5-minute prompt-cache TTL on
  purpose. An hourly heartbeat always arrives after the cache has expired, so
  its first request pays the whole prefix uncached. That is roughly 10M
  uncached tokens a day.
- **It dirties the owner's context.** Heartbeat tool runs, reports, and the
  rows cut by restarts sit between the owner's own exchanges. That costs the
  owner's turns too, and it is the noise the owner sees in the thread.
- **It competes with the owner.** A heartbeat that arrives while NusaBoss is
  busy is dropped. A heartbeat that runs blocks the owner's next message.

### What others do

- **Hermes Agent** has no heartbeat. A periodic check is an ordinary cron job.
  Each run gets a fresh session with no history. A run's output is not
  mirrored into chat history. A `[SILENT]` reply delivers nothing. A pre-run
  script can feed facts into the prompt, or replace the model (`no_agent`).
- **OpenClaw** started where NusaShell is now: the heartbeat ran in the
  agent's main session. It then added patches one by one:
  - filtering `HEARTBEAT_OK` turns out of the context;
  - `isolatedSession` and `lightContext`;
  - prompt-cache keep-warm requests;
  - cache-TTL pruning of old tool results;
  - a stop for heartbeat loops that "burn tokens".

  Finally it retired the heartbeat. A check became an ordinary automation job
  with an execution style: the main session, an isolated session, `current`
  (its own run session that reads a bounded tail of the conversation), or a
  named session. The default check is disabled until the owner turns it on,
  runs only when idle, and respects active hours. OpenClaw's docs also say
  that a condition a machine can check belongs in a deterministic trigger,
  "instead of paying for a model turn to rediscover that fact".

## Decision

### 1. A heartbeat runs in NusaBoss's watch room, not in NusaBoss

NusaBoss gets one companion room, its **watch room**. It is created by
`Ensure` beside NusaBoss and owned by it, the way a sidekick is owned by its
lead:

- It cannot be deleted.
- It is not listed among the owner's threads.
- It opens from the NusaBoss header, as "Heartbeat runs".

Every heartbeat is an event turn in the watch room. The NusaBoss thread no
longer receives heartbeat event lines or heartbeat tool calls.

Other events are unchanged: crash, `nusashell`, `threads`, `automation`, and
`watcher` events still go to NusaBoss. They are rare, they usually need the
owner, and the owner wants to talk about them in the main thread.

### 2. Each heartbeat starts fresh

The watch room's model replay starts at its latest heartbeat event line. A run
sees only:

- the system prompt;
- that event;
- the tools it runs.

Earlier runs stay in the room's history so the owner can inspect them, but
they are never replayed.

This is a domain rule on the room, next to the quiet-heartbeat rule in
`ModelReplay`, not a per-adapter filter. An agent-bound NusaBoss gets the same
behavior: each heartbeat starts a new agent session in the watch room.

### 3. Context comes in the event, bounded

`heartbeatBody` already gives each heartbeat a snapshot:

- the owner's local time;
- when the owner last wrote;
- when NusaBoss last spoke, and its last report;
- open incidents, watchers, and the checklist.

It now also carries a **bounded tail of the NusaBoss thread**: the last few
exchanges as plain text, without tool calls or tool output, capped at a fixed
budget. That is enough to follow up on what was just promised, without paying
for the whole history.

Anything a heartbeat must remember beyond that tail belongs in
`CHECKLIST.md`. The resident prompt already tells NusaBoss to keep it.

### 4. Only the result reaches NusaBoss

When a heartbeat ends:

- An exact `HEARTBEAT_OK` closes a quiet run. Its copy in NusaBoss is marked
  routine, never alerts the owner, and is excluded from model replay and
  budgeting. The transcript folds consecutive routine copies into a muted
  status line. No report file is written for quiet runs.
- A finding is appended to NusaBoss as a NusaBoss message, marked as coming
  from a heartbeat and linked to its run in the watch room. It carries a short
  summary and a link to the full Markdown report in the shared workspace.
  Alerts still use the existing paths (`alerts.Report`, `notify_owner`).

The owner sees the finding where they talk to NusaBoss, and can reply to it.
A later owner turn replays the finding text but not its tool runs.

### 5. A heartbeat no longer waits on the owner

Because it runs in its own room, a heartbeat runs while the owner talks to
NusaBoss. The "dropped while busy" rule now applies only to the watch room
itself: a heartbeat still running when the next one is due skips that one.

### 6. No model turn when the outcome is already known

Between 23:00 and 07:00 of the owner's local time, the harness skips the
model turn when no incident is urgent or new. The resident prompt already
asks for silence in those hours, so paying a model to answer `HEARTBEAT_OK`
buys nothing.

The skipped beat is recorded as `skipped_quiet`, so the heartbeat status shows
why nothing ran.

## Consequences

- A heartbeat costs the system prompt, the snapshot, and its own tools: tens
  of thousands of tokens instead of the whole thread. This is an estimate;
  measure it after the change.
- The NusaBoss thread holds only the owner's exchanges, event turns, and
  heartbeat reports. It grows more slowly, and so does the cost of the owner's
  own turns.
- A heartbeat that restarts NusaShell is cut in the watch room, not in front
  of the owner. The `heartbeatCut` row moves there with it.
- A heartbeat cannot see an old exchange that falls outside the tail. That is
  intended: the checklist holds what must last.
- The watch room's history grows without bound. It is not replayed, so it
  costs only disk. Old runs can be pruned like any history.

## Open questions

- ~~Should the watch room use the NusaBoss model, or its own?~~ Its own. It
  takes over the whole NusaBoss binding once, while it has none, so a pick for
  NusaBoss is enough for heartbeats to run. After that the two are
  independent, and the owner can give the heartbeat a cheaper model.
- Tail budget: start at the last 6 exchanges or 8k characters, whichever is
  smaller, then tune.
