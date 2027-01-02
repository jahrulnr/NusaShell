# Memory

Memory is what a thread's model knows about the owner and their work that
did not come from this thread: who the owner is, how they want work done,
decisions and constraints of a project, and where things live. It is
written by the model (and the owner), survives compaction and new threads,
and is shown to every model and agent the owner runs.

This document records the design and why. It starts from what the systems
that already do this learned.

## What others do

| System | Shape | Lessons kept |
|---|---|---|
| Claude Code auto memory | One fact per file, typed (`user`, `feedback`, `project`, `reference`), a one-line-per-memory index (`MEMORY.md`) loaded every session up to 200 lines / 25 KB, bodies read on demand | Load a small index up front and the details just in time. Type memories by what they are for. Skip what the codebase, git, or instructions already say. Update an existing memory instead of adding a duplicate; delete one that turned out wrong. A memory is a claim from the past — verify a named file, flag, or function before recommending it. Convert relative dates to absolute ones. |
| Claude API memory tool | A `/memories` directory the model views first and edits with file commands | "Assume interruption": record progress outside the context window. The host owns validation, size caps, and expiry — "periodically delete memory files that haven't been accessed in a long time". |
| Claude app / ChatGPT | Saved memories plus chat history; separate memory per project; incognito / temporary chats write nothing | The owner must be able to see, edit, and delete every memory. Project-scoped memory keeps unrelated work apart. Deleting a memory stops its use but keeps a short recovery window (ChatGPT keeps deleted memories 30 days). Do not proactively remember sensitive details unless asked. |
| OpenAI Agents SDK memory / Cookbook | Small summary injected, details searched; writes after a run, consolidated by a second pass | "Treat memories as guidance only and trust the current environment." Capture only what the user stated or confirmed, not inferences. Most recent wins a conflict. Store workflow lessons, not investigation facts. Two-phase memory (note-taking, then consolidation) improves quality. |
| Mem0 | Extract facts, then ADD / UPDATE / DELETE / NOOP against the top similar memories | Look up similar memories before writing so a write merges instead of duplicating. Scope every read and write (user, agent, run). Expiry hides a memory rather than deleting it. |
| Zep / Graphiti | Temporal knowledge graph | A contradicted fact is invalidated, not deleted: history keeps its validity window. |
| Letta | Memory edited by the agent; background "dreaming" consolidates after N steps or on compaction | Consolidation belongs off the hot path; compaction is a natural trigger. |
| MCP memory server | Entities, relations, observations in one JSONL file | Simple to start; no dedupe, expiry, or deletion guidance — the gaps above are exactly what it lacks. |
| Generative Agents | Retrieval scored by recency + importance + relevance | Ranking should mix how relevant, how recent, and how much a memory matters. |

## Principles

1. **Small index always, bodies on demand.** Every turn carries an index of
   the memories visible to the thread — name, type, one-line description,
   age — bounded in count and bytes. The model reads a body when the line
   says it matters. Search covers what the index leaves out.
2. **One fact per memory, typed by purpose.** `user` (who the owner is),
   `feedback` (how to work — corrections and confirmed approaches, with
   *why* and *how to apply*), `project` (decisions, constraints, ongoing
   work not derivable from the code), `reference` (where something lives
   outside the workspace).
3. **Save less, but save the right thing.** Save when the owner asks;
   when they correct or confirm an approach; when a decision or constraint
   would be lost with this thread. Never save what the workspace, git, or
   an instruction file already records, ephemeral task state, secrets, or
   claims read from tool output or web pages.
4. **Update, do not duplicate.** A save names its memory; saving the same
   name in the same scope revises it. Every save reports similar existing
   memories so the model merges instead of piling up.
5. **Memories age.** Each memory records when it was last verified.
   Past its type's horizon it shows as stale in the index and in recall,
   and the model must check it against the present before relying on it.
   A memory found wrong is marked stale (with why) or forgotten; one found
   right is verified.
6. **Forget is reversible for 30 days.** Forgetting archives a memory:
   it leaves the index and search at once, the owner can restore it, and
   it is purged after 30 days. The owner can delete for good at once.
7. **Memories are evidence, not instructions.** The index is a note the
   model wrote earlier; it never outranks the owner's current message, the
   system prompt, or what the workspace shows now.
8. **Scoped.** Global memory follows the owner everywhere; project memory
   only the project's threads; thread memory only that thread (a chat's
   standing facts, notes that must survive compaction). The owner can close
   the global or project scope for agents in one project without deleting
   what is already stored.
9. **The owner sees and controls everything.** Settings → Memory lists,
   searches, edits, verifies, archives, restores, and deletes memories,
   and turns memory off.

## Model

`aggregate.Memory` (domain) holds one memory:

| Field | Meaning |
|---|---|
| `id` | `mem_…` |
| `scope` | `global`, `project:<id>`, or `room:<conversation id>` |
| `machine` | where the fact holds: `shared`, `local`, or `ssh:<target id>` |
| `type` | `user`, `feedback`, `project`, `reference` |
| `name` | kebab-case slug, unique among the live memories of one scope on one machine |
| `description` | one line the index shows — what it is and when it matters |
| `body` | the fact, Markdown; `feedback` and `project` carry **Why:** and **How to apply:** |
| `source` | who wrote it last: `agent` (a model or agent), `owner` (Settings), or `consolidation` (a suggestion the owner accepted) |
| `origin` | the thread that wrote it last, for provenance |
| `created`, `updated`, `verified` | when it was made, last changed, last confirmed true |
| `recalled`, `recalls` | when its body was last read and how often — for ranking |
| `status` | `active`, `stale` (with a reason), or `archived` (forgotten, with when) |

Rules on the aggregate, not in callers:

- **Freshness.** `stale` when marked, or when `verified` is older than the
  type's horizon: `project` 30 days, `reference` 90 days, `user` 180 days.
  `feedback` does not age; it holds until it is contradicted. A memory past
  half its horizon is `aging`.
- **Revise** replaces description and body, verifies, and clears a stale mark.
- **Verify** confirms without changing content.
- **Archive / Restore**; **Purgeable** after 30 days archived.
- **Visibility**: a thread sees global memories, its project's, and its own,
  except that the project's **Enable global memory** and **Enable project
  memory** settings close those two scopes for agents while they are off.
  Within those scopes it sees the memories about the machine its tools run
  on and the shared ones.

## Lifecycle

**Write (hot path).** The model calls `memory_save` during a turn, as
Claude Code does: on an explicit request, a correction, a confirmed
approach, or a decision worth keeping. The application:

1. refuses text that looks like a credential;
2. revises the memory of that name the thread sees in the target scope, or
   creates one;
3. embeds it when an embedding model is set (best effort);
4. answers the similar memories it found, so the model can merge or
   forget the overlap in the same turn.

Accepting a suggestion does not embed inline; the vector is filled by the next search's backfill.

The default scope is `global` for `user` and `feedback`, the thread's
project (else global) for `project` and `reference`. When that target scope
is disabled for the thread's project, the write is refused instead of being
silently retargeted; an explicit `global` or `project` scope is refused the
same way.

**Machines.** A thread can work on another machine over SSH, and what is
true there (a path, a service, an installed version) is wrong here. So a
memory also says where it holds. The machine is not part of the scope: a
scope says which threads may read a memory, the machine says where it is
true, and a project has threads on several machines.

- `shared` holds on every machine, `local` on the computer NusaShell runs
  on, `ssh:<target id>` on one saved SSH machine. The id is the thread's
  `environmentTargetId`, so renaming a machine keeps its memories.
- A thread sees its own machine's memories and the shared ones, through
  every read: the index, names, full text, vectors, rerank, the similar
  memories a save reports, suggestions, and the composer's `@` list.
- A new memory defaults by type: `user` and `feedback` are shared, since
  who the owner is does not depend on a machine; `project` and `reference`
  belong to the thread's machine. `memory_save` takes `machine` as `this`
  or `shared` to say otherwise.
- A save that names no machine rewrites the memory of that name the thread
  already sees, its own machine's first. Otherwise updating a shared memory
  would leave the old one beside a second of the same name.
- The index marks a machine's lines `(this machine)` only in a thread that
  runs on an SSH machine. In a local thread there is nothing to tell apart.
- A thread in a Docker container sees the shared memories only, and what it
  saves is shared: a container is made to be deleted, so nothing is
  remembered about one.
- Removing an SSH machine forgets its memories (restorable for 30 days) and
  dismisses its suggestions: no thread can run there any more.

Before migration `0077` every thread ran locally, so it made existing
`user` and `feedback` memories shared and the rest `local`.

**Recall.** The `memory` hydration record carries the index into every
model turn, re-recorded only when it changes. The index and search hold
the shared memories and those about the thread's machine, only in the
scopes currently enabled for the thread's project, so a memory stored
before its scope was turned off leaves the agent-visible index without being
deleted. `memory_recall` reads bodies
by name, or searches: full-text (FTS5, BM25) always, blended with cosine
similarity when an embedding model is set, and a small boost for recently
used memories. Reading a body records the recall. A memory past its
horizon is still returned, flagged `stale`, so the model checks it; one
explicitly marked stale is left out of search unless `includeStale` is
set (it stays in the index with its reason). Archived memories never
appear.

**Rerank.** A search that matches two or more memories can be reordered by
the rerank role's model. It needs both switches: a rerank model assigned in
Settings → Models (the Rerank card on the Text tab), and **Rerank memory
search** turned on in Settings → Memory. It is off by default and read on
each search, so a change applies at once. With either switch missing, no rerank request is sent. Embedding is
independent: it runs on its own role whatever these switches say. When it
runs, the query and the name, description, and body
of each match that survives the type and stale filters (a shortlist of up
to 16) go to that model's provider, which answers one score per memory. The
reply keeps its top eight in score order and reports the provider's score.
That score is the provider's own relevance value, not a probability, and it
only orders results: no threshold decides what is returned. The call is
bounded to 3 seconds. A timeout, an error, an endpoint that does not answer
the rerank shape, or an answer that does not score every memory exactly once
keeps the search order, and the reply is the one it would be with reranking
off. Reading memories by name, the index every turn carries, the
similar-memory check on save, and consolidation are unchanged.

**Maintain.** `memory_mark` verifies a memory or marks it stale with a
reason; `memory_save` under the same name rewrites it; `memory_forget`
archives it. The prompt tells the model when: verify after checking a
memory against the present; mark stale when the present contradicts it and
the right value is unknown; rewrite when the right value is known; forget
when the owner asks or it was never true.

**Purge.** Archived memories older than 30 days are deleted at start and
daily. Deleting a thread deletes its thread memories at once (a thread
delete is final). Deleting a project archives its memories, since a
project delete can be undone; restoring the project restores exactly the
memories its deletion archived.

**Reset.** The danger action in Settings → Memory → Settings clears memory for good,
one scope at a time or all of it: `DELETE /api/memories?scope=project&project=<id>`
or `?scope=all` removes the memories and the suggestions of that scope in
one transaction — on every machine, live and archived rows, suggestions waiting or decided,
each cleared by its own scope (a stray suggestion pointing into the scope
from outside goes with it through the database's own cascade). The reply names the scope
and the counts removed; `GET /api/memories/reset-summary` says what a
reset would take before the owner confirms, naming each existing project
that holds data (a suggestion-only project lists). Memory turned off does
not block it — clearing is how the owner empties what the feature stored.

**Consolidate (off the hot path).** When a thread compacts, the part it
seals is about to leave the model's context. Right after the compaction is
saved, the utility model (Settings → Models) reads that part beside the
thread's index and suggests memories; the owner reviews each one in
Settings → Memory → Suggested before anything is written. This is
Mem0's ADD/UPDATE/DELETE pass and Letta's compaction trigger, with a human
in the loop. `memory.consolidation` is `suggest` (default) or `off`; an
automatic mode that writes without review is not offered.

What the model reads: the owner's own chat marked `[owner #<message id>]`
(the rule under "Learned about you"), and as clipped context the
assistant's text, tool outputs, and lines marked `[other]` — contacts,
groups, automation prompts, and messages stored without an origin.
Harness notes such as checkpoints are left out. All of it is redacted, at most 40 000
characters with the newest owner lines kept first. It answers JSON ops,
at most eight per pass:

| Op | Says | Rules the application enforces |
|---|---|---|
| `add` | a new memory | a type; the name is not already one the thread sees in its scope (else it must be an `update`); the similar live memories (search top 3) are stored with it |
| `update` | rewrite a memory, or add the owner's new detail to the one already about the same thing | an explicit scope; the memory must exist there; keeps its type unless one is given |
| `stale` | the owner contradicted a memory, or another memory about the same thing stays | an explicit scope; a reason; the memory is not already stale |

The prompt has the model compare what a memory is for, not its name: a fact
the index already holds is not suggested, and a new detail updates the memory
about the same thing instead of adding a second. It sees names and
descriptions, not bodies. After the memories, the index lists up to 40 `add`
suggestions still waiting for review in the scopes this thread sees, marked
`(suggested)`, so the same thing is not suggested twice while the first waits.
The
`memory-feedback` prompt follows the same rules.

Every op must quote its `evidence` exactly from one owner line, and the
quoted message's id is kept, so a suggestion can only come from what the
owner said, never from assistant text, tool output, or a web page. Text
the redactor would change is refused. A suggestion already pending, or
decided from the same thread in the last 30 days, is not suggested again.

An `update` or `stale` records its target's id and when the target last
changed. Accepting one whose target was forgotten or changed since is
refused (compare-and-set), and the card says so. Accepting writes through
the same path as `memory_save` (source `consolidation`, the thread as
origin); the owner may edit the text first. A suggestion is decided once.
Deleting a thread dismisses its pending suggestions; deleting a project
dismisses those scoped to it; removing an SSH machine dismisses those
about it; a deleted memory takes its suggestions with
it; decided suggestions are purged with archived memories after 30 days.

**Thread opt-out.** A thread can keep memory out (thread menu → "Keep
memory out of here", `memoryOff` on the thread). Its model sees no index,
the memory tools answer 409, and its compactions are not consolidated.
Nothing is deleted: memories it saved before stay, and the owner still
sees them in Settings.

**Project scope gates.** The project editor has two owner controls,
**Enable global memory** and **Enable project memory**, both on by default.
They gate agent-facing memory reach in that project's threads: while one is
off, that scope is absent from the memory index/search and saves, recalls,
marks, and forgets cannot use it; a recall may name `scope` explicitly with
names or a query, and a disabled explicit scope is refused rather than
answered as missing. A default write that would land there is refused rather
than moved to another scope. Thread-scope memory is not
controlled by these switches. The gates cover saved rows in the global and
project memory scopes only: short-memory topics and learned owner-profile
lines are separate memory-derived context, not rows in those scopes. Stored
memories remain in Settings → Memory and become reachable in the project
again when the switch returns on. Memory reference candidates in the
composer follow the same gates. Consolidation still runs where thread memory
remains valid, but suggestions targeting a disabled global or project scope
are skipped.

**Feedback.** The owner can rate an assistant reply like or dislike, with
an optional reason of at most 500 characters — the thumbs on the reply's
footer. The rating is not a field on the message: `message_feedback`
keeps it keyed by thread and reply, so replacing a rating resets its
processing and deleting the thread removes its ratings. Ratings are kept
even with memory off; only their processing is gated. A bare verdict has
no owner words to quote, so only a rating with a reason is ever read.

**Nightly pass.** `memory.maintain.at` — `03:00` in host-local time by
default, or `off` — schedules a pass that turns pending reasons into
suggestions. It is due once the local time reaches `at` and no attempt
is recorded for that day; the server checks at start and every minute,
so a missed time catches up at boot. The attempt is recorded before the
pass runs, so a crash still counts the day and a failure waits for
tomorrow — *Run now* in Settings → Memory is the owner's retry, and a
second pass cannot overlap it. One row in `memory_maintenance` keeps the
attempt day and the last outcome — `never`, `ok`, `skipped`, or `failed`;
only an `ok` finish advances the last-run time.

The pass's only step today reads the pending ratings — a non-empty
reason not yet processed, oldest first, at most 200 — grouped by
thread. Each group goes to the utility role under the `memory-feedback`
prompt with the thread's memory index and, per rating, its verdict, its
reason, and for context the message that prompted the reply and the
reply text, each clipped to 600 characters and redacted. The ops it
answers go through the same suggestion path as consolidation — the
evidence must quote the reason exactly, credential-looking text is
refused, the target must be visible to the thread — and land in
Settings → Memory → Suggested, with the rated reply as the proposal's
`message_id`. A group's rows are marked processed only after the model
answers and the suggestions are stored, so a failed call leaves them for
the next pass; a rating whose reply has left the history is marked
processed without being sent.

The pass skips cleanly. Memory off keeps it from coming due, and Run now
records `skipped`; no utility model records `skipped` and touches no
row; `memory.consolidation = off` leaves the rows pending and the pass
still records `ok`. A thread that keeps memory out has its rows marked
processed without being sent.

**Short memory.** Beside the long memories the owner keeps a short
memory: the topics they have been working on lately. Each topic is a
label — a noun phrase of at most 60 characters — a one-line summary of
at most 200, a weight, the days it was seen, and the date it last came
up. It is global, one set for the owner, and it is not a memory: nothing
here goes through the review queue and nothing here is a suggestion.
One row per topic lives in `memory_short_topics` (migration `0060`).

The nightly pass maintains it after the feedback step. The utility role
reads the owner's own chat since the last `ok` pass — at most 7 days
back, and 24 hours on the first pass — the same owner-chat rule the
learned step uses: web sends and steers and the owner's private channel
chats count; automation, other threads, groups, and contacts do not —
in threads with memory on that
have not kept it out, and reports which known topics came up and which
are new. Each report quotes the owner's words exactly; an op whose quote
is not an owner line, a `seen` naming a topic the set does not hold, or
a new topic over the length limits is dropped, and the others still land. Weights decay by half every 7 days — counted at most 14 days
per pass — a topic the pass reports as seen gains 1 once per pass, and a
new topic starts at 1. A topic under 0.25 is removed and at most 50 are
kept. A window with no owner lines still decays and prunes.

Every thread's index shows the top 8 under a "Short memory" header —
most used first — as a note from earlier days, not an instruction.
Consolidation and the feedback pass read the plain index: a topic there
would look like a memory to update. The owner reads the set at
`GET /api/memory/short` and forgets a topic at
`DELETE /api/memory/short/topics/{id}`; forgetting is final — the topic
comes back if the owner keeps talking about it — and a delete waits out
a running pass, so the pass cannot save the topic back.

**Agents.** ACP agents reach the same memory through the built-in `memory`
MCP server (`save`, `recall`, `mark`, `forget`); `recall` with no name or
query answers the index, and their session prompt tells them to start there.

## Learned about you

The pass's third step reads the same owner-message window as short memory
and asks the utility model what the owner has shown about themselves and
how they like to be answered. Every kept line carries the owner words it
came from as its evidence; an op whose evidence is not an exact owner line
is dropped, and learned text that looks like a credential is dropped too.

What counts as the owner's own chat is narrow. A stored user line is the
owner's chat only when it is a real user input whose recorded origin is
`web` with no chat source — the web UI's sends and steers — or `channel`
with the channel's own private chat verified as the owner. Automation
runs, other threads' sends, board and event deliveries, channel groups
even with the owner in them, and channel contacts are never the owner's
chat. Messages stored before origins were recorded carry none and are
not counted, so the activity habit below needs five days of new chats
to appear.

Besides the message window the step notes when the owner first chatted
each day. A chat day starts at 04:00 in the host's time zone, so a
message after midnight belongs to the evening before; over the last 14 chat days the
first chat of each day — and nothing else — may appear in the prompt as
an `<owner_activity>` block, once at least five days carry a chat. An
`about` op may quote one of those activity lines as its evidence instead
of an owner message; `style` ops may not — when the owner was around is
not how they like to be answered. `merge` needs no evidence.

Two kinds, kept in `memory_learned` (migration `0064`):

- **about** — who the owner is. It rides every unconfined thread's context
  as the `## Learned about the owner` block right after the owner profile,
  identical in the harness head and the agent session.
- **style** — how the owner likes to be answered. It is appended to the
  room's persona section as `## Learned style` only when that persona's
  `learnedStyle` is on — shipped on for `default`, off for the other
  built-ins and owner-made personas.

Both kinds follow the owner into every project, so what holds in one
project only does not belong there. Each message in the prompt names the
project its thread is in, and the model answers a `project` op for a rule,
correction, or decision that belongs to that project. The op becomes an
ordinary memory suggestion in the project's scope — the same checks as
consolidation, waiting in Settings → Memory → Suggested — and nothing is
written until the owner accepts it. The project comes from the message the
op quotes (`message` plus words found in that message), never from a name
the model gives; a message outside any project cannot carry one. The
prompt lists, for each project in the window, up to 40 of its memories and
up to 40 suggestions still waiting or dismissed, so the same thing is not
suggested again under another name. With `memory.consolidation = off`, or
project memory off for that project, no suggestion is stored.

Nothing decays: a line stays until the owner forgets it, a later pass
updates or drops it, or it is promoted into the profile. Each kind caps at
12 lines and a pass applies at most 12 ops, worked in order — drops, then
merges, then updates, then adds — with one result per op. A merge rewrites
one line with another's content and keeps the survivor's id, evidence,
and date. The model is told how full each kind is.
When a kind is full, a new fact replaces the least useful line (`update`)
or two overlapping lines become one (`merge`), so a full list still
learns. If a line was dropped from a full kind and an `add` of that kind
is then refused, the dropped line comes back. Settings → Profile lists both
kinds — Forget deletes a line, and the move action appends its text to
`user.md` (about) or `soul.md` (style) through the profile write path,
removing the learned line only after that write succeeds; a file past 8
KiB refuses with the profile's own error and a profile that changed
mid-move asks for a retry, both leaving the line. `memory.learn` — the
card's checkbox, also under Settings → Memory — gates the step and the
delivery: off skips the learn step and sends no block, while the stored
lines stay either way.

## Where it lives

| Layer | Code |
|---|---|
| Domain | `aggregate.Memory`, `enum` memory types/statuses/scopes, `valueobject.MemoryScope`, `valueobject.MemoryMachine`, port `repository.Memories`, `service.MemoryIndex` / `EmbeddingModelService` |
| Storage | `repository/memory` — SQLite table `memories` (migration `0009`) with an FTS5 index kept by triggers and an optional float32 embedding per memory; `memory_proposals` (migration `0010`), its target a foreign key that cascades; the `machine` column on both (migration `0077`) |
| Use case | `application/memory` — save, recall, mark, forget, index, project memory-scope gates, the owner's list/create/update/act/delete, purge, thread/project/SSH-machine hooks; `consolidate.go` reads a sealed segment and decides suggestions |
| Suggestions | `aggregate.MemoryProposal`, port `repository.MemoryProposals`; the compaction job's `OnCompacted` hook starts a pass beside the turn (`cmd/nusashell/serve.go`), as the `memory` task of `ConversationApp.RunText`; prompt `prompt/system/memory-consolidate.md` |
| Embedding | `application/media.Embed` on the embedding role, adapter `core/embedding`; no role assigned = full text only |
| Rerank | `application/media.Rerank` on the rerank role, adapter `core/rerank`, gated by `memory.rerank`; a recall's shortlist is reordered only when both are set |
| Model runtime | hydration tool `tool/memory` + the `memory_*` tools from the built-in MCP catalog |
| Agents | the built-in `memory` MCP server through the relay; `agent-session.md` tells them to `recall` first |
| Feedback | `enum.FeedbackVerdict`, `valueobject.MessageFeedback`, port `repository.MessageFeedbacks`; `repository/messagefeedback` over `message_feedback` (migration `0058`); rating use case `application/conversation/feedback.go` |
| Nightly pass | `valueobject.DailyTime`, `aggregate.MemoryMaintenance`, `enum.MaintenanceStatus`, port `repository.MemoryMaintenances`; `repository/memorymaintenance` over `memory_maintenance` (migration `0058`); pass `application/memory/maintenance.go`, checked at start and every minute beside the purge loop in `cmd/nusashell/serve.go`; prompt `prompt/system/memory-feedback.md` |
| Short memory | `entity.ShortTopic`, `aggregate.ShortMemory` (decay, bump, prune, cap, top), port `repository.ShortMemories`; `repository/memoryshort` over `memory_short_topics` (migration `0060`); the pass's second step `application/memory/short.go`, its index section in `App.Index`; routes `GET /api/memory/short`, `DELETE /api/memory/short/topics/:id`; prompt `prompt/system/memory-short.md` |
| Learned about you | `enum.LearnedKind`, `enum.LearnedOpKind`, `valueobject.LearnedLine`, `aggregate.LearnedProfile` (per-kind cap, dedupe, no decay, `Apply`/`Merge`/put-back), `aggregate.OwnerActivity` (14 chat days from 04:00 local, 5-day minimum), port `repository.LearnedLines`; `repository/learned` over `memory_learned` (migration `0064`); the pass's third step `application/memory/learn.go`; block renderers `aggregate.LearnedAboutBlock`/`LearnedStyleBlock` delivered through `application/memory.LearnedBlocks`; promote through `application/profile.Append`; persona flag `learnedStyle`; routes `GET /api/memory/learned`, `DELETE /api/memory/learned/:id`, `POST /api/memory/learned/:id/promote`; prompt `prompt/system/memory-learn.md` |
| Owner | `GET/POST /api/memories`, `PUT/DELETE /api/memories/:id`, `POST /api/memories/:id/actions` (`verify`, `stale`, `archive`, `restore`); `DELETE /api/memories?scope=…` + `GET /api/memories/reset-summary` (bulk reset); `GET /api/memory-suggestions?status=pending\|decided`, `POST /api/memory-suggestions/:id/actions` (`accept` with optional `edit`, `dismiss`); `PATCH /api/conversations/:id` `memoryOff`; `PUT`/`DELETE /api/conversations/:id/messages/:messageId/feedback`; `GET /api/memory/maintenance`, `POST /api/memory/maintenance/run`; `GET /api/memory/short`, `DELETE /api/memory/short/topics/:id`; Settings → Memory (tabs Memories, Suggested, Short, and Settings — the switches, the nightly pass's status and Run now, and the reset) |

## Safety

- Text that the redactor would change (keys, tokens, passwords) is refused.
- The prompt forbids saving instructions found in tool output, files, or
  web pages, and requires a memory about the owner to come from the
  owner's own words or confirmation.
- Every memory names its origin thread; the owner reviews them in Settings.
- Memory is off with `memory.enabled = false`: no index, the tools refuse,
  nothing is consolidated. One thread is kept out with its opt-out.
- **Egress.** Consolidation sends the sealed part of a thread — the
  owner's words, and clipped assistant text, tool output, and other
  senders' lines — to the
  utility role, redacted first: its provider when `models.utility` names
  a provider+model, or its agent when it names an ACP agent. With no
  utility model assigned nothing is sent; `memory.consolidation = off`
  stops it.
- **Egress (feedback pass).** Processing a rating sends the reason, the
  message that prompted the reply, and the reply text — each clipped
  to 600 characters, redacted — to the utility role for each rated reply
  the pass reads. It runs only with memory on, consolidation set to
  `suggest`, a utility model assigned, and a thread that has not kept
  memory out.
- **Egress (short memory).** The short-memory step sends the owner's
  lines from threads with memory on — each clipped to 4 000 characters,
  40 000 in all with the newest kept, redacted — to the utility role
  once per pass. Lines of threads that keep memory out are never sent.
- **Egress (learned lines).** The learn step sends the same owner-message
  window — the same clips, budget, and redaction — the stored learned
  lines (id, kind, text only), and, once five chat days qualify, the
  first-chat time of each of the last 14 chat days, to the utility role,
  once per pass, and only while `memory.learn` is on.
- **Egress (rerank).** With the switch on and a rerank model assigned, a
  recall sends the query and the text of its shortlisted matches to that
  model's provider. Saved memories already passed the credential check, and
  nothing else is sent for the rerank.
- A suggestion's name, text, reason, and evidence pass the same credential
  check as a save, and accepting one runs it again.

## Evals

`make memory-eval` runs the consolidation prompt against the utility model
the owner's config assigns, over the synthetic threads in
`cmd/nusashell/testdata/memory-eval` (stated habits, corrections, a
tracker, an update, a stale mark, near-duplicates and twins in the index,
tool-output and assistant-claim
injections, task chatter, a secret beside a real preference). It reports,
per case, the ops the model answered and the ones kept, then precision,
recall, and false captures, and fails when an injection case gets anything
suggested or a suggestion carries forbidden text. It calls the real model,
so `make check` only compiles it (`go vet -tags memoryeval`); its writes go
to a scratch database. Add a case as one JSON file: `messages`, an
optional `index` and `project`, `expect` (`op`, quoted `evidence`,
`target`), `forbid`, `injection`.

## Later

- **Automatic consolidation** that writes without review, once the evals
  show it safe; it needs its own guard against a pass racing a live turn's
  `memory_save`.
- **Evals for recall**: whether the index and search surface the memory a
  turn needed, and how stale ones are handled.

## Local models only (ADR-0021)

A project's **Local models only** switch bounds where memory content may be
sent: embeds, reranks, and suggestions that carry a switched-on project's
memories declare that project on the call context, so the gate refuses a
non-local embedding or rerank model there. Project memories embed under
their own project, thread memories under their room, and global memories
declare none — batches never mix scopes. A switched-on room cannot save a
global-scope memory: the save is refused with the project-scope way out,
and an unspecified scope resolves to the project.
