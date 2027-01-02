# WebSocket protocol — turn transport

**Status: implemented.** All six commands are live: `turn.send` and
`turn.edit`/`turn.resume` open server-scoped turns on the hub's own context;
`turn.steer` submits steering input into an exact live turn's mailbox
and `turn.steer_recall` withdraws one still-pending input;
`turn.cancel` cancels an exact live turn by `turnId` (never the
room-wide worker interrupt); `turn.watch` replays the bounded journal
under the hub lock and attaches for live frames, answering
`turn.resync_required` when the journal can't satisfy the window. A
`conversation.activity` notice is broadcast to every socket when a
room gains or loses a live turn; `plan.usage` is broadcast when a
subject's cached subscription-usage reading changes. The
OpenAPI spec in [`openapi.yaml`](./openapi.yaml) covers only the HTTP
upgrade — it does not define frames.

## Connection

- **Endpoint:** `GET /api/ws`, upgraded to
  `ws://127.0.0.1:<port>/api/ws` or another configured `server.hosts`
  alias. The default port is `10994`; default aliases are `127.0.0.1`
  and `localhost`.
- **Security:** the handshake must satisfy the same rules as unsafe HTTP
  methods — `Host` and `Origin` must match a configured host alias with
  the configured port. Violations are rejected `403` *before* the socket
  opens; there is no in-band auth for web clients.
- **One user, many tabs:** the server accepts multiple concurrent
  sockets (the browser may hold several tabs). Turn events are delivered
  to the socket that owns the turn plus any socket that has attached via
  `turn.watch` — turn streams are never broadcast room-wide. Room-wide
  notices are unsequenced and unjournaled, sent to every socket:
  `conversation.activity` when a room gains or loses a live turn, so a
  second tab discovers the activity (a new room, an attachable turn, a
  settled room) without re-opening it; and `conversation.queued`
  (`{conversationId, waiting, inputs?}`) whenever a room's queue depth
  or durable input queue changes — a message accepted from another
  thread, the queue draining back to zero, or an input accepted, held,
  resumed, recalled, or persisted. `waiting` is the worker's queue
  depth read when the frame is
  emitted, never a counter kept beside it, and the frame belongs to no
  turn: it carries no `seq` and never appears in a `turn.watch` replay,
  so it is a nudge, not the record: a tab that missed it reads the
  current depth from the room projection (`waiting` on detail and list
  items) rather than replaying old counts. `plan.usage` is likewise
  unsequenced, but belongs to no room either: it carries the changed
  usage reading as its payload, and a tab that missed it reads
  `GET /api/usage`. `resource.changed` is the
  same kind of nudge for stored resources that change outside a turn:
  broadcast to every socket with a payload naming what changed —
  `{kind, id, projectId?, commentChange?, deleted?}`. `kind` is
  `conversation` (a room's stored history changed — a reply delivered
  to a linked chat, a receipt), `ticket` (a project
  board ticket; `projectId` names its project, and a comment edit or
  deletion also carries `commentChange: {id, deleted}` — a client
  fetches an edited comment by ID if it is loaded, or removes a deleted
  one, without re-reading older pages), `provider` (a provider
  record — a save, a catalog import merge, or a removal), `memory`
  (a stored memory — a save, an edit, a forget, a delete, a scope or
  archive sweep — or a learned line: a forget or a promote names the
  line's `id` with `deleted`, the nightly pass's whole-set save
  carries no `id`; a memory reset emits it with no `id`),
  `memory-suggestion` (a memory suggestion — added, decided, dismissed
  in bulk, or purged), `automation` (an automation — created, edited,
  enabled or disabled, deleted, a check baseline or run saved, a run
  starting or finishing; a run prune or interrupt sweep carries no
  `id`), or `watcher` (a watcher — a collection write carries no `id`,
  while a check starting or finishing names its `id`). The remaining
  kinds are `persona`, `fusion`, `combo`, `agent` (an agent's record, not its
  model catalog), `mcp-server`, `contact` (a group, a join request, a
  channel rule, or an access policy carries no `id`), `plugin` (the
  plugin's id, also for its accounts; a marketplace carries no `id`),
  `project`, `skill` (any skill file, level, or suggestion; never an
  `id`), `setting` (the settings document; never an `id`),
  `profile` (the owner's `user.md` or `soul.md`; never an `id`),
  `browser-login` (a saved login — saved, imported, or deleted; the
  login's id only, never its origin, username, or password), and
  `browser-profile` (a browser profile — written, cleared, or deleted;
  the profile's name only), `ssh-target` (a machine threads run on
  over SSH — added, edited, or removed; a check changes nothing),
  `docker-host`, `docker-template`, and `docker-container` (added, edited, or removed;
  also a container that stopped, or a port opened or closed; one started or
  stopped outside NusaShell is not noticed).
  Payloads are identifiers only, never content. It carries no `seq`,
  belongs to no room, and a tab that missed it simply re-reads over
  HTTP — `GET /api/conversations`, `GET /api/projects/{id}/tickets`,
  `GET /api/providers`, `GET /api/memories`,
  `GET /api/memory/learned`, `GET /api/memory-suggestions`,
  `GET /api/automations`,
  `GET /api/boss/watchers`, `GET /api/personas`, `GET /api/fusions`, `GET /api/combos`,
  `GET /api/agents`, `GET /api/mcp-servers`, `GET /api/contacts`,
  `GET /api/plugins`, `GET /api/projects`, `GET /api/skills`,
  `GET /api/settings`, `GET /api/profile`, `GET /api/browser/logins`,
  `GET /api/browser/profiles`, `GET /api/ssh-targets`,
  `GET /api/docker/hosts`, `GET /api/docker/templates`,
  `GET /api/docker/containers` — when it next looks.
  `offline.install` is the same kind of broadcast for the offline speech
  install's progress — see [Offline install](#offline-install).
  `computer.install` is the same kind of broadcast for the Optimus
  install's progress — see [Computer install](#computer-install), and
  `llama.update` for the local models — see [Local models](#local-models),
  and `docker.update` for builds and the installation of Docker — see
  [Docker machines](#docker-machines). These
  notices do not make a tab observe the
  turn's stream; it sees persisted state through HTTP reads.
- **Reloading a room.** `GET /api/conversations/{id}` and each item of
  `GET /api/conversations` include
  `activeTurnId` and `activeTurnKind` (`send` or `edit`) while this
  process has a non-terminal transport turn for that room. A client that
  loads or selects the room attaches with `turn.watch` and `afterSeq: -1`,
  then re-reads HTTP on the terminal frame. The fields are absent when
  there is no live turn. A journal gap still answers `turn.resync_required`;
  missing deltas are not invented.
- **Disconnects are not cancels.** Turn commands run under a
  server-scoped cancellable context, not the socket's — closing the
  socket never aborts a running or queued turn. Recovery is
  `turn.watch` + HTTP re-read.

## Frame model

All messages are **JSON text frames**; binary frames are not used.
Liveness uses two beats: the protocol's own ping/pong control frames —
which browsers answer automatically but never show to script — and a
`{"type":"ping"}` text frame the server sends on the same tick, which is
the only heartbeat a web client can observe.

Common envelope fields:

| Field | Present on | Meaning |
|---|---|---|
| `type` | every frame | Frame kind, e.g. `turn.send`. |
| `requestId` | every client command; echoed on that command's replies | Client-chosen opaque correlation id (recommend unique per command). |
| `conversationId` | commands and all turn frames | The room the turn belongs to. On `turn.send` it may be `null`/absent — the server mints one. |
| `turnId` | all turn frames once allocated | Server-minted `t_<base32>` id, unique per turn. |
| `seq` | turn lifecycle and stream frames | Per-turn strictly increasing integer sequence — see [sequencing](#sequencing-and-ordering). |
| `payload` | commands and most events | Frame-specific body. |

## Client → server

### `turn.send` — submit a user message

```json
{
  "type": "turn.send",
  "requestId": "req-01",
  "conversationId": null,
  "payload": {
    "providerId": "openrouter",
    "modelId": "openai/gpt-5",
    "content": "the cache test still flakes — look at invalidate()",
    "effort": "high",
    "upstream": "DeepInfra",
    "environment": "local",
    "workspace": "/home/alice/project",
    "references": [{ "kind": "file", "id": "/home/alice/project/cache.go", "label": "/cache.go", "start": 0, "end": 9 }],
    "uploads": ["u_7Q2…"],
    "annotations": [{ "pickId": "pk_3F…", "comment": "this overflows", "screenshot": true }]
  }
}
```

- `conversationId` — `null`, absent, or a client-minted **path-safe** id.
  When absent the server mints a `c_<base32>` domain id *immediately*,
  before the job is scheduled — `turn.opened` always names the room.
- `payload.providerId`, `payload.modelId` — optional overrides. On a brand-new
  harness room both are required unless another new-room binding resolves
  the runtime — `payload.agentId` or `payload.fusionId` (a missing
  binding surfaces as `turn.failed` `400` when the job runs); on an
  existing one `""`/absent reuses the stored binding. A successful turn
  re-binds the overrides to the room. `providerId` `combo` with `modelId` a
  combo's id runs the turn on that [model combo](contract.md#model-combos);
  `effort` and `upstream` are then ignored, because its members carry their
  own.
- `payload.effort` — optional reasoning-effort choice for the turn:
  `default`, `none`, `low`, `medium`, `high`, `xhigh`, `max`. `default`
  asks for the model's configured effort. Absent uses the room's stored
  effort (the picker's, kept on the room), so a turn started from a chat
  or an automation runs the way the owner set the room up. A successful
  turn stores what it named as the room's effort.
- `payload.upstream` — optional upstream-backend pin for aggregator
  routes (e.g. OpenRouter's `provider.order`), or the service tier of an
  `api.openai.com` provider (sent as `service_tier`). Absent or `""` uses the
  room's stored pin, which is empty (the provider decides) until one was
  chosen; clearing it is a `PATCH /api/conversations/{id}` with
  `"upstream": ""`. A successful turn stores a pin it named.
- `payload.workspace` — optional absolute directory the room's tools work
  in, on the machine of the selected environment. The selected environment's workspace repository validates it when the
  turn runs; an invalid path ends in `turn.failed` `400`. A successful turn
  re-binds it to the room — per-conversation, like provider/model.
- `payload.environment` — optional `local`, `ssh`, or `docker`; absent keeps
  the room's binding (`local` for a new room). An unknown word is rejected
  at command validation. A known but unregistered driver ends in
  `turn.failed` `400` before a user message is persisted. Changing the
  environment without a workspace override clears the previous driver's
  workspace path so the new driver's default applies. `local` and `ssh`
  are registered by the current binary. A studio, sandboxed, or resident
  room runs only on `local`. So does a room on an agent (`turn.failed`
  `400` `agent_local_only`), one in a project
  (`turn.failed` `400` `project_local_only`) and one that leads a fusion
  with an agent on either side (`400` `fusion_local_only`).
- `payload.environmentTargetId` — optional id of a stored SSH execution
  target the binding names; it pairs with `payload.environment`. A target
  on a non-SSH environment fails the turn `400` ("invalid conversation
  environment binding"), and an `ssh` selection without one keeps the
  room's stored target — empty on a room that never had one, which reads
  fine but whose turns fail `400 ssh_target_missing` until a target is
  bound; a removed target fails the same way. A machine that cannot be
  reached fails the tool calls that need it, never the turn's own model
  call, and nothing runs on this machine instead. A successful
  turn stores the pair it ran with.
- `payload.agentId` — optional id of a configured external agent. It moves
  the room onto that agent: the agent runs the turn with its own tools, and
  `payload.modelId` names the agent's model (empty keeps the agent's
  choice). `providerId`, `effort`, and `upstream` do not apply. Naming a
  `providerId` without `agentId` moves an agent room back onto that provider. A room may
  switch either way at any turn; an agent that did not see the turns in
  between starts a fresh session with a recap of the conversation and the
  path of a JSONL snapshot of the whole thread.
- `payload.personaId` — optional, new rooms only: the persona the room
  starts on (absent or `default` = the default persona). Existing rooms
  switch with `PATCH /api/conversations/{id}` `{personaId}`. The persona's
  suggested model is not applied here — the turn runs the model the payload
  names, which a client picking a persona sets to that suggestion.
- `payload.fusionId` — optional, new rooms only: the fusion the room leads.
  The server resolves the fusion authoritatively at the first send: a live
  fusion's lead binding wins over the payload's runtime fields, which serve
  only as fallback; a fusion that no longer exists is cleared before the
  room is saved and the explicit runtime fallback runs — without a usable
  fallback the turn fails as an ordinary `turn.failed`, never on a
  dangling stored fusion. Creating the room does not create the sidekick
  room. Existing rooms join or leave a fusion with
  `PATCH /api/conversations/{id}` `{fusionId}`.
- `payload.projectId` — optional, new rooms only: opens the room inside that
  project (`400` for an unknown id). A room in a project works in the
  project's primary folder; agents also get its other folders. Existing
  rooms move between projects with `PATCH /api/conversations/{id}`.
- `payload.studio` — optional, new rooms only: `image`, `video`, or
  `speech` opens a studio room — direct media generation without an LLM,
  tools, persona, or memory. Existing rooms ignore it; another word is
  rejected at command validation. A studio turn combines with neither an
  agent/fusion/persona nor effort/upstream picks; the use case refuses
  those combinations as `turn.failed` `400`.
- `payload.studioOptions` — optional replacement for the studio room's
  capability-checked generation options, in exactly the Settings → Models
  `mediaOptions` shape `{endpoint, options, providerOptions}`. Absent keeps
  the room's options; shape violations are rejected at command validation.
- `payload.studioParams` — optional replacement for the call-owned request
  fields `{aspectRatio, size, resolution, count, duration, generateAudio}`.
  Absent keeps the room's fields. Strings are bounded, `count` is 0–4,
  `duration` 0–600 seconds, and `generateAudio` may be `null`; constructor
  violations are rejected at command validation.
- `payload.content` — the text. It may be empty only when the message
  carries uploads or annotations. No `file://` or `data:`
  URIs cross the socket: files arrive through `POST /api/uploads` first.
- `payload.references` — optional selections the owner made in `content`
  (`@` and `/` in the composer), each `{kind, id, label, start, end}` with
  byte offsets: `label` must be exactly `content[start:end]`, references
  ascend without overlap, and `kind` is `file`, `folder`, `skill`, `mcp`,
  `command`, `conversation`, `project`, `ticket`, `browser_tab`, `memory`,
  or `automation`
  (`invalid_argument`, or `turn.failed` `400` when they do not fit the
  text). A `browser_tab` selection may carry an optional `url` — the last
  URL the client saw for the tab; the server resolves it against the live
  tab when the message is sent, and a non-empty `url` on any other kind is
  `invalid_argument`. A model reads a
  "Selected references:" note after the text; an agent gets the same note
  and a resource link for each file. A non-command selection that starts
  the text with `/` is prefixed `Reference: ` for an agent, so it does not
  read as a command.
- `payload.uploads` — optional ids from `POST /api/uploads`, at most 10;
  each becomes an attachment pinned by its sha256. An unknown id is
  `invalid_argument`.
- `payload.annotations` — optional marks made in the thread's live view
  (`POST /api/conversations/{id}/browser/annotate`), at most 20, each
  `{pickId, comment?, screenshot?}`. A pick from another thread, or an
  unknown one, is `invalid_argument`. The model and the agent read an
  `<annotation-context>` note with one `[N]` line per mark; each kept
  screenshot (the page with badge N painted on it) rides after the
  uploads, in order.
- A command that fails **syntactic validation** — unparseable JSON,
  unknown `type`, missing or ill-typed required fields, a non-path-safe
  `conversationId`, empty `content`, or an unknown `effort` or `environment`
  word — is rejected
  with an `error` frame
  (`code: "invalid_argument"`). No `turnId` is allocated, nothing is
  scheduled, and no `turn.opened`/`turn.failed` exist for it — it never
  became a turn.
- A syntactically valid command is **accepted**: the server allocates a
  `turnId`, emits `turn.opened`, and schedules an asynchronous
  submission. From that point the turn always ends with exactly one
  terminal — `turn.completed`, `turn.failed`, or `turn.queued` (a send
  whose durable acceptance stayed queued instead of running) —
  including submission-time failures such as a full room queue (`429`)
  or a deleted room (`410`).
- The message's acceptance is **durable** (ADR-0006): before the turn
  runs, the input commits to the room's stored queue, and the committed
  user line carries `inputId` — the acceptance's dedupe identity,
  visible in message history. That id is a join key, not a claim about
  how the line arrived: `steer: true` on the message is, and only a
  line a running turn folded from its steering mailbox carries it. A
  server that stops first does not lose
  it: the record drains in FIFO order once the room is idle, and an
  input that waits twelve hours turns `held`, blocking the queue head
  until the owner resumes or recalls it (`GET`/`POST
  /api/conversations/{id}/inputs…` — contract.md).

### `turn.edit` — rewrite a user message and regenerate

```json
{
  "type": "turn.edit",
  "requestId": "req-02",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "payload": {
    "messageId": "m_9p2xv7kq4f1nz8w0t6jb5r3yce",
    "content": "actually, look at invalidate() in cache.go",
    "references": [{ "kind": "file", "id": "/home/alice/project/cache.go", "label": "cache.go", "start": 34, "end": 42 }],
    "keepAttachments": [0],
    "uploads": ["u_7Q2…"],
    "providerId": "openrouter",
    "modelId": "anthropic/claude-sonnet-4.5",
    "effort": "high"
  }
}
```

- Same lifecycle as `turn.send` (`turn.opened` → stream → terminal).
- `payload.messageId` — required; must name a user message. A non-user
  `messageId` ends the turn `turn.failed` `400`; an id that exists
  nowhere in history is `404`.
- `payload.content` — the replacement text. It may be empty only when
  `keepAttachments` or `uploads` yields at least one file; an empty body
  with neither is `invalid_argument`.
- `payload.references` — optional selections in `content`, the same
  `{kind, id, label, start, end}` shape and byte-offset rule as
  `turn.send`; absent means no selections. One that does not fit the
  text fails the same way.
- `payload.keepAttachments` — optional zero-based indexes into the
  message's **file** attachments, in stored order. Absent keeps every
  file attachment (a text-only edit); present — even `[]` — keeps
  exactly the listed files. Entries must be non-negative integers and
  distinct (`invalid_argument`); an index past the file count ends the
  turn `turn.failed` `400` with
  `payload.keepAttachments names a file the message does not hold`.
- `payload.uploads` — optional ids from `POST /api/uploads`, at most 10;
  each becomes an attachment pinned by its sha256, appended after the
  kept files.
- The rewrite replaces the message's text, references, and file
  attachments. Rewritten attachment order: kept files in stored order,
  then the new uploads, then the message's annotation screenshots —
  which are never selectable and stay exactly as stored, along with the
  message's annotations (the payload carries no `annotations`; those
  belong to the stored message).
  A message's file attachments are its stored attachments minus the
  trailing annotation screenshots.
- `payload.providerId`, `payload.modelId`, `payload.effort`,
  `payload.upstream`, `payload.workspace` — optional per-turn overrides
  with the same contract as `turn.send` (`""`/absent keeps the stored
  binding; an unknown `effort` word is `invalid_argument`; a successful
  turn re-binds `providerId`/`modelId`/`workspace`/`effort`/`upstream` to
  the room). `environment` and `environmentTargetId` are not accepted —
  an edit never re-homes the room.
- `payload.studioOptions`, `payload.studioParams` — optional replacements
  in the same shapes as `turn.send`; absent keeps the studio room's values.
  `studio` itself is immutable and is not carried on an edit. A studio
  edit regenerates from the rewritten message, so its references and
  kept files are what the model receives.
- A room bound to an external agent takes the edit too: the payload names
  no agent, because the edit runs on the room's own, and a field the payload does not
  list — `agentId` included — is `invalid_argument`. An agent has no edit of
  its own, so everything recorded after the target is dropped, the agent's
  session is forgotten, and the agent answers the edited line in a fresh
  session that is given a recap of the earlier thread; the old session is
  removed from the agent once the turn has run (never when the agent
  handed back the same id). What the agent changed on disk in the dropped
  turns stays changed, and the agent is told so.
- **Preempts:** the edit interrupts the room's running job and cuts ahead
  of queued sends, which then run against the rewritten history. The
  preempted turn ends `turn.failed` `408`.
- Terminal frames for an edit never claim `userMessagePersisted` (the
  edit rewrites an existing line, it does not append one), and
  `resyncRequired` is always `true` — the rewrite drops everything
  recorded after the target.

### `turn.resume` — continue from current history without rewriting

```json
{
  "type": "turn.resume",
  "requestId": "req-02b",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "payload": {
    "providerId": "openrouter",
    "modelId": "anthropic/claude-sonnet-4.5",
    "effort": "high"
  }
}
```

- Same lifecycle as `turn.send` (`turn.opened` → stream → terminal).
- Continues the room's current history: unanswered origin tool calls
  finish first, then the model is called again. Nothing is rewritten or
  truncated — prior tool results and partial replies stay. In a room bound
  to an external agent the payload is empty (or `workspace`): the agent
  already holds its own record of the dialogue, so only a user message that
  never got a reply is handed to it again, and anything else is `409`
  ("nothing to retry").
- `payload.providerId`, `payload.modelId`, `payload.effort`,
  `payload.upstream`, `payload.workspace` — optional per-turn overrides
  with the same contract as `turn.edit`. Carrying the current selection
  is what lets a retry escape the model that just failed. `environment`
  and `environmentTargetId` are not accepted — a resume never re-homes
  the room. An empty room is
  `turn.failed` `400`; a missing room is `404`.
- A turn that already has an answer cannot be resumed; the request is
  refused with a conflict error.
- **Preempts:** like `turn.edit`, resume interrupts the room's running
  job and cuts ahead of queued sends. The preempted turn ends
  `turn.failed` `408`.
- Terminal frames never claim `userMessagePersisted` (resume appends no
  user line), and `resyncRequired` is always `true`.

### `turn.cancel` — cancel one turn

```json
{
  "type": "turn.cancel",
  "requestId": "req-03",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf"
}
```

- Targets **one exact turn** — identified by `turnId` — including while
  it is still sitting in the room's queue. The hub cancels the
  server-scoped context it created for that turn: the existing job
  contract already aborts a queued submission before it touches anything
  and interrupts a running one, so the room-wide
  `ConversationApp.Cancel` — which interrupts *whatever happens to be
  running* on the room — is never invoked here.
- Reply: `turn.cancel_ack` — meaning **the request was accepted**, nothing
  more. The canceled turn still emits its own terminal — normally
  `turn.failed` `408`, but if the job had already committed before the
  context was observed the terminal may be `turn.completed`. An ack is
  never a guarantee of interruption.
- An unknown, finished, or foreign `turnId` answers an `error` frame
  (`code: "not_found"`), not an ack.

### `turn.steer` — submit steering input into an exact turn

```json
{
  "type": "turn.steer",
  "requestId": "req-06",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "payload": { "content": "also check the migration path" }
}
```

- Submits `content` into the **steering path of the exact `turnId`
  named** — never implicitly "the current turn". The turn must be a
  live turn the server declared `steerable` — a send, an edit, or a
  resume, which all fold input at the same inference safe point; unknown
  or foreign-conversation ids answer `error`/`not_found`, and a
  finished turn answers from its retained journal or the durable
  record (below) — never a fresh submit.
  When the room's worker owns the job the input is forwarded through
  the same job-control path a cross-room steer takes. The forward
  carries the full user input and this command's `requestId`; text
  alone is not this command, and the ack names that id. A turn declared
  not steerable (a compact, a fork, a finished turn) and a worker that
  refuses the forward both answer `error`/`invalid_argument`
  (`"that turn does not take steering"`) and store nothing — a
  declared no is honest; a guessed maybe is not offered at all.
- The payload uses the same user input as `turn.send`: `content`,
  selected `references` (UTF-8 byte offsets), `uploads`, and
  `annotations`. A message can contain only attachments or
  annotations.
- The command's `requestId` **is the input's `inputId`** — every ack,
  recall, fold frame, and snapshot names it. `requestId` is bounded to
  128 bytes on steering controls (a hard `invalid_argument` past it).
- A journaled `turn.steer_ack` records acceptance for watchers —
  **accepted is never consumed**. The issuing socket also gets an
  answer: the sequenced frame when it is subscribed, an unsequenced
  command reply when it is not, so acceptance is never silent. Like
  `turn.send`, the acceptance is **durable** (ADR-0006): it commits to
  the room's stored queue before the ack leaves, so a restart never
  loses it — the record drains FIFO once the room is idle and settles
  `persisted` when its line commits. Recall stays valid only before
  claim; after it the REST recall answers already-consumed. The
  input is consumed only when the turn folds it at an inference safe
  point and persists it as an ordinary user message (surfacing as a
  `turn.steer` stream chunk). In an agent room the agent's own loop has
  no such point: an agent that takes input mid-turn gets it at once and
  the input settles `persisted` on delivery (it is written with the
  reply, as a `steer` part where the agent took it); any other agent is
  first asked to yield at its next safe point — once every reported
  tool call has finished and no approval is pending — and the job waits
  for that original prompt to end (naturally, when the agent cannot
  yield) before sending the inputs still pending as one follow-up
  prompt in the same job.
- **Idempotent dedup:** the same `requestId` + the same complete input
  against the same turn re-acks without a second submission — as an
  unsequenced reply, not a new journaled frame. A retry that lands
  while the original submission is still being accepted waits for the
  original's verdict and answers the same result under its own
  `requestId` — it is never acked on the reservation alone, so a store
  failure or a recall that won the race reaches every waiter alike.
  The same `requestId` with *different* input — on this turn or any
  other — is `invalid_argument` (`"steering requestId reused with
  different input"`), answered immediately even mid-flight. The same
  input under a *new* `requestId` is a distinct input — identical
  submissions are never ambiguous because correlation is by `inputId`.
  A `requestId` whose durable record was recalled answers
  `error`/`gone` (`"steering input was recalled"`) instead of
  re-acking: the acceptance is dead and is never delivered. Dedup
  survives the turn's end while its journal is retained: a retry of a
  known submission still answers the settled verdict — including the
  fingerprint conflict — an id the retained journal never accepted
  answers `not_found` (the journal itself is the proof, not a guess),
  and the durable record is re-read on every
  retry, so a recall or persistence that committed after the first
  ack is the answer the retry hears. An `outcome_unknown` verdict is
  not permanent either: the identical retry re-reads the record and
  resolves to the ack, `gone`, or the still-unproven word — the
  reservation is never resubmitted to the mailbox.
- **The durable record decides every acknowledgement.** Before an
  ack — the first or a retry's — the server reads the acceptance's
  authoritative status: `waiting`, `held`, `claimed`, and `persisted`
  all acknowledge; `recalled` answers `error`/`gone`; and a read that
  cannot confirm — a store failure, or no record standing — answers
  `error`/`outcome_unknown` (`"Could not confirm whether the steering
  input was accepted."`). `outcome_unknown` is **not a refusal**: it
  never enables the queue fallback and never restores the text as a
  ready-to-send draft. The client keeps the submission on its tray in
  a non-sendable unknown state, preserving the `inputId`, and refreshes
  the accepted-input queue and history so whatever the record became
  is visible. A status read is a snapshot — the ack linearizes at the
  read, and a recall committing afterwards is a separate event the
  next retry reports.
- **Ack after the turn ends is a direct reply, never journaled.** When
  the verdict lands after the turn went terminal, no `turn.steer_ack`
  enters the sealed journal: the issuing socket gets an unsequenced
  `turn.steer_ack` carrying `payload.disposition` — `"queued"` while
  the durable record still waits on the room (`waiting`, `held`, or
  `claimed`), `"persisted"` once its line committed. The client
  removes the old turn's tray row by `inputId` and refreshes the
  queue and history; it never restores a draft or sends again. A live
  turn's ack omits `disposition` — the journaled frame is the record.
- **A `requestId` the journal cannot place** — the turn's journal is
  gone entirely, or the turn never existed — is never guessed from
  the id: the durable record is the only authority left, and unless
  it proves a recall the answer is `error`/`outcome_unknown`, never
  `not_found` and never a fresh submit under a new id.
- **Bounded:** at most 32 steering submissions per turn lifetime — past
  the cap the command is rejected before acceptance with
  `error`/`queue_full`; nothing is silently truncated. The room's
  durable queue caps answer the same `queue_full`. An acceptance the
  store could not commit answers `error`/`internal`
  (`"could not accept the steering input"`) only when the store
  definitively holds no record for it — a rollback that failed or an
  acceptance whose outcome cannot be proven answers
  `error`/`outcome_unknown` instead, because `internal` would claim
  nothing was stored when the truth is unproven.
- An unconsumed input is `pending` and becomes the next turn. The
  client does not restore it to the draft. Draft return is only an
  explicit recall of that inputId.
- A submission the server never accepted is queued by the client as
  one ordinary send, with no toast. That covers `not_found` (the turn
  was already gone), `invalid_argument` `"that turn does not take
  steering"` (declared not steerable, or the worker refused), and
  `queue_full` when the room's send queue still accepts. The server
  stored nothing and does not also queue. Every other refusal stays
  an error — no queue action answers those: a malformed payload, the
  `invalid_argument` `"steering requestId reused with different
  input"` conflict, `gone` on a recalled input, `outcome_unknown`
  (which keeps the words on the tray as undelivered instead),
  `internal` on a proven store failure, or a room queue that is also
  full.

### `turn.steer_recall` — withdraw a pending steering input

```json
{
  "type": "turn.steer_recall",
  "requestId": "req-07",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "payload": { "inputId": "req-06" }
}
```

- Withdraws the input `inputId` **only while it is still pending**.
  Success emits the journaled `turn.steer_recalled`; the client owns
  the full input again.
- A persisted input answers `error`/`not_found`
  (`"steering input already consumed"`) — consumed input is never
  restored by recall.
- A recall the room could not complete — the record's withdrawal
  failed at the store — answers `error`/`internal`
  (`"could not withdraw the input"`) instead of `turn.steer_recalled`:
  only a committed withdrawal may draw the input as cancelled.
- Re-recalling an already-recalled input answers with an unsequenced
  `turn.steer_recalled` reply — recall is idempotent, so a lost ack
  reconciles safely on retry without growing the journal.
- `payload.inputId` must be the `requestId` of a `turn.steer`
  previously accepted on this turn; anything else is `not_found`.
  On a worker-owned turn the withdrawal is forwarded by that
  `inputId` along the same path that accepted the steer. Recalling
  a different input, or only the newest one, is not this command.
  A recalled input returns to the draft. Recall never queues it.
- A recall that names an input whose acceptance is still in flight
  waits for that verdict, then withdraws only what the turn actually
  accepted. A forward that failed or conflicted owns no input — the
  recall answers `not_found` (`"no steering input with that id"`)
  and never reaches for the same id's record under another turn.
- A recall on an acceptance whose verdict was `outcome_unknown`
  re-reads the durable record — which also proves the input belongs
  to this room and turn — before permitting the withdrawal: a
  `waiting` or `held` record withdraws, an already `recalled` one
  answers the idempotent `turn.steer_recalled`, a `claimed` or
  `persisted` one answers `not_found`
  (`"steering input already consumed"`), and a read that still cannot
  answer refuses `error`/`internal`
  (`"could not withdraw the input"`) — never a withdrawal it cannot
  prove.
- The withdrawal is the authority, not the journal's timing: a
  recall that commits while its turn is still live but answers after
  the turn went terminal replies with the unsequenced
  `turn.steer_recalled` alone — nothing appends to the sealed
  journal, and the answer is never `not_found` for a recall that
  provably happened. The client keeps the input's text, references,
  and files on the tray while the recall is in flight — a terminal
  snapshot that still says `pending` does not hand the row off — and
  the direct reply restores them exactly once; a recall that fails
  or cannot be proven restores nothing.

### `turn.watch` — attach / reattach to a turn

```json
{
  "type": "turn.watch",
  "requestId": "req-04",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "afterSeq": 12
}
```

- Attaches this socket to the turn and replays journaled frames with
  `seq > afterSeq` verbatim (original `requestId`s included) when the
  window fits the replay budget (half the socket's outbound queue).
  `afterSeq: -1` asks from `seq` 0, but a journal deeper than that budget
  is answered with one `turn.resync_required` carrying the bounded live
  snapshot (or the terminal verdict) instead of a frame dump; an active
  turn still attaches for live frames afterwards. This is what keeps a
  tab opening a long agent turn from flooding its own socket.
- If the turn is unknown or evicted, the `turnId` belongs to a different
  conversation, `afterSeq` exceeds the latest `seq`, or a retained range
  has a gap at `afterSeq`, the reply is `turn.resync_required` — the
  client must then re-read via `GET /api/conversations/{id}` and
  `GET .../messages` and render **persisted** state. Missing deltas are
  never fabricated.
- On a **gap in an active turn** the socket answers
  `resync_required` and still attaches for live frames — the tab sees
  the terminal while it re-reads history; a finished turn with a gap
  answers `resync_required` and attaches nothing.
- Watching a finished turn replays a journal within the budget (possibly
  through its terminal frame) or answers `resync_required` with the
  terminal verdict.

## Server → client

### Command replies

`turn.opened` — transport acceptance of a send/edit. It means exactly
this: the command was syntactically valid, ids were allocated, and an
asynchronous submission was scheduled. It says **nothing** about the
room worker — the underlying application `Send`/`Edit` call blocks
until the job completes, so the hub cannot truthfully claim the job was
even queued when `opened` goes out. A full mailbox (`429`), a deleted
room (`410`), an unbound provider (`400`), or a non-editable `messageId`
all surface later as the terminal `turn.failed`. `seq: 0` is always the
first frame of a turn, and the server must write `opened` to the socket
and the journal **before** any later frame of that turn can be emitted —
each socket's writes go through one serialized writer with a bounded
buffer. The payload carries `startedAt`, the server's admission
wall-clock in unix milliseconds — a watcher that replays or reattaches
adopts it. `startedAt` is admission only. The clock is `clock`,
`promptedAt`, and `lastUpdateAt` per
[contract.md § Agent honesty](./contract.md#agent-honesty).
It also carries `steerable`, the server's steering
capability declaration for this exact turn: `true` when the turn takes
`turn.steer` — one path, forward to the worker that owns the job —
and `false` when it never will (a compact, a fork, a finished turn).
Every turn the room worker runs — a send, an edit, a resume — takes
steering, because all three fold input at the same inference safe
point; a resume continues the same unanswered prompt, so steering means
there exactly what it means in a send.
A client never derives the capability from the turn's kind: `kind`
says what the turn is doing, `steerable` says what the server accepts.
The server writes `true` or
`false` and never omits the field: a missing field is what a peer that
predates it looks like. Where the field is absent the capability is
unknown, and unknown takes the lossless default — the client queues
the input rather than steering it. `false` queues the same way. Only
`true` sends `turn.steer`.

```json
{
  "type": "turn.opened",
  "requestId": "req-01",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 0,
  "payload": { "startedAt": 1763851200000, "steerable": true, "clock": "preparing" }
}
```

`turn.cancel_ack` — a `turn.cancel` was accepted (no `seq`; it is a
reply to the cancel command, not part of the turn stream):

```json
{
  "type": "turn.cancel_ack",
  "requestId": "req-03",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf"
}
```

`turn.steer_ack` — a `turn.steer` submission was accepted into the
turn's mailbox. It is a **journaled turn frame** (it carries `seq` and
replays on `turn.watch`), so a lost live ack recovers on reattach —
unlike `turn.cancel_ack` it is part of the turn's ordered record.
Issuing sockets that are not subscribed also receive an **unsequenced**
reply echoing their `requestId`; idempotent retries re-ack the same
way. Accepted is never consumed: the receipt resolves at the fold or
the terminal snapshot.

```json
{
  "type": "turn.steer_ack",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 4,
  "payload": { "inputId": "req-06" }
}
```

`turn.steer_recalled` — a `turn.steer_recall` withdrew the input while
it was still pending, or the turn withdrew it itself before folding it
(a `UserPromptSubmit` hook blocked it, ADR-0023 §6 — the same frame, so
the words return to the draft the same way). Journaled and sequenced
like the ack on the first recall; idempotent re-recalls and unattached
issuers answer with an unsequenced reply, so the client can always
converge on "this input is withdrawn" without the journal growing per
retry.

```json
{
  "type": "turn.steer_recalled",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r3yhd",
  "seq": 6,
  "payload": { "inputId": "req-06" }
}
```

`turn.resync_required` — a `turn.watch` could not be satisfied. The
payload reports what the hub still knows about the turn: `turn` is
`"active"` while the turn runs, the terminal verdict (`"completed"` /
`"failed"`) for a retained finished turn — with the stored terminal
body replayed under `terminal` — and `"unknown"` for an evicted or
never-seen id. `steering` is the same bounded receipt snapshot the
terminal frame carries, so a client whose ack or recall result was
lost reconciles submitted inputs against it and against history —
never by resending an unknown outcome.

For an `"active"` turn the payload also carries the live snapshot:
`startedAt` (unix ms, admission only — same stamp `turn.opened`
reports), `clock` (`preparing` | `waiting` | `working`), `promptedAt`
and `lastUpdateAt` when present (omitted when absent; never `0` or
`null` — Agent honesty), `steerable`
(the same `true` or `false` `turn.opened` wrote, still present when
false — reattachment never weakens it and never drops a declared no),
`phase` (the last reported phase, when one is
running), and `parts` — the turn's
bounded shadow document of what already streamed, folded to ordered
segment records (`text`, `reasoning`, `tool`, `steer`, `plan`,
`media`, `approval`, `elicitation`, `switched`) in the same shapes the stream
frames project. A `tool` part with `stoppable: true` is a command that runs
now, as `turn.tool_started` announced it. The client renders `parts` and keeps appending live
frames after it; where the document's bound had to release older
content, `dropped` counts the bytes the record does not hold, so
recovery is stated honestly rather than faked complete. Content the
turn already persisted is in history — the client reads it there — so
releasing it is not partial recovery and is not counted: a provider
turn, which writes one message per finished step, reports `dropped: 0`
for a snapshot that starts mid-turn, while an agent turn, whose single
message is written when the turn ends, reports the bytes it lost.

The same receipt state means different things by `turn` verdict. In an
`"active"` snapshot, a `pending` input is **still owned by the server**
— the turn may yet fold it, so the client keeps the receipt and must
not restore the input. In a terminal context (a `completed`/`failed`
verdict or a terminal frame's own `steering` array), a `pending` input
becomes the next turn. The client does not restore it to the draft.
Draft return is only an explicit recall. An input absent from an
active snapshot is *unknown*; its receipt stays open for a later frame
to resolve. The same holds at a terminal: a submission whose
acceptance is still in flight has no verdict yet, so the snapshot
never names it — its absence is *unknown*, resolved by the command's
own reply, never read as accepted or lost.

```json
{
  "type": "turn.resync_required",
  "requestId": "req-04",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "payload": {
    "turn": "active",
    "startedAt": 1763851200000,
    "clock": "working",
    "promptedAt": 1763851201800,
    "lastUpdateAt": 1763851204200,
    "steering": [
      { "inputId": "req-06", "state": "pending" },
      { "inputId": "req-08", "state": "persisted" }
    ],
    "parts": [
      { "kind": "text", "text": "Looking at the repo…" },
      { "kind": "tool", "callId": "call_1", "name": "exec", "description": "Ran ls",
        "input": "{\"command\":\"ls\"}", "output": "docs\nsrc", "status": "streaming" }
    ],
    "dropped": 0
  }
}
```

`error` — a command rejection that belongs to no turn: unparseable JSON,
an unknown `type`, a syntactically invalid command (missing or ill-typed
required fields, a non-path-safe `conversationId`, empty `content`), or
`turn.cancel` naming an unknown or finished `turnId`. `requestId` is
echoed when it could be parsed. There is no `turnId` and no `seq` —
nothing was allocated — and no turn frames follow.

```json
{
  "type": "error",
  "requestId": "req-05",
  "code": "not_found",
  "message": "no live turn with that id"
}
```

### Resource changes

`resource.changed` — a server-level notice **broadcast to every
connected socket** when a stored resource changed outside a turn: a
room's history (a reply delivered to a linked chat with files, the
chat's delivered/read receipt), a project ticket or one
of its comments, a provider record, or a room's live exec-session
roster. Like `conversation.activity` it
carries no `seq`, is never journaled, and has no top-level
`conversationId`; the payload names the resource.

```json
{ "type": "resource.changed", "payload": { "kind": "conversation", "id": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd" } }
```

- `kind` — `"conversation"`, `"ticket"`, `"provider"`, `"memory"`,
  `"memory-suggestion"`, `"automation"`, `"watcher"`, `"persona"`,
  `"fusion"`, `"combo"`, `"agent"`, `"mcp-server"`, `"contact"`, `"plugin"`,
  `"project"`, `"skill"`, `"setting"`, `"profile"`, `"browser-login"`,
  `"browser-profile"`, `"ssh-target"`, `"docker-host"`, `"docker-template"`,
  `"docker-container"`, or `"exec-sessions"`.
- `id` — the changed resource: the conversation id, the ticket id, the
  provider id, the memory or learned-line id, the suggestion id, the
  automation id, the
  watcher id, the persona id, the fusion id, the combo id, the agent id, the MCP
  server id, the contact id, the plugin id (also for its accounts), the
  project id, the browser login id, the browser profile name, the SSH
  target id, or — for `exec-sessions` — the room whose live
  `exec_session` roster changed (a session registered or exited;
  re-read `GET /api/conversations/{id}/exec-sessions`). A
  bulk change — a scope delete, an archive purge, a
  reset, bulk dismissals, an automation run sweep, a watcher
  collection write, a contact collection write (a group, a join
  request, a channel rule, or an access policy), a plugin marketplace
  write, and every `skill`, `setting`, and `profile` change — carries
  no `id`.
- `projectId` — present on `ticket` changes: the project the ticket
  belongs to.
- `commentChange` — present when a ticket comment was edited or
  deleted: `{id, deleted}`. A client patches a loaded comment row from
  it — fetching the comment itself for an edit — without re-reading
  older pages.
- `deleted` — true when the write removed the resource itself.

A client showing the room reloads its newest messages to pick up
`sentFiles` and `receipt`; a board pane reloads the list and the open
ticket; a provider picker re-reads `GET /api/providers`; the Memory
page re-reads the memory or suggestion the notice names — one row by
`id` when it is loaded, the head page when it is not — and a broad
memory notice (a reset clears both tables) re-reads suggestions and
the pending count too; the Automations and Watchers pages re-read
their lists.

### Room activity

`conversation.activity` — a room-level notice **broadcast to every
connected socket** when a turn opens or reaches its terminal. It is not
part of the turn's ordered record: it carries no `seq`, is never
journaled, and a `turn.watch` replay never reproduces it. The `opened`
notice is enqueued under the same lock as `turn.opened`, so on each
socket it provably follows that turn's `seq: 0`; the terminal notice
likewise follows the terminal frame. Broadcasts are emitted only on
these two edges — command replies (`turn.cancel_ack`, watch attach,
resync) change no room state and send nothing.

```json
{
  "type": "conversation.activity",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "payload": { "state": "opened", "kind": "send", "requestId": "req-01" }
}
```

- `state` — `"opened"` when the room gained a live turn; `"completed"`
  or `"failed"` mirroring the turn's terminal type when it ended.
- `kind` — `"send"`, `"edit"`, `"resume"`, or `"follow"` — the last a
  turn the room's agent started on its own (a finished background task
  waking it), which carries no user line.
- `payload.requestId` — the opening command's id when a socket opened
  the turn, and empty when a queue or machine turn did. The field
  stays; it is not dropped. An empty id matches no tab's pending
  bubble. The issuing tab recognizes its own notice by this field —
  its send, edit, or resume flow already refreshes, so only a foreign
  notice drives discovery. Opaque to every other tab. The frame itself
  carries no top-level `requestId` — it answers no command.
- `payload.origin` — where the turn came from: `"web"`, `"channel"`,
  `"automation"`, `"conversation"`, `"board"`, `"completion"`,
  `"event"`, `"continue"`, or `"agent"` — the last a run the room's
  agent started on its own.
- `payload.inputId` and `payload.binding` — present together only on a
  send's terminal activity (`"completed"` or `"failed"`) whose fact
  reached dispatch with a durable acceptance: `inputId` is the queue's
  own id for the input the turn ran, and `binding` is the same validated
  `{ "runtime", "providerId"?, "agentId"?, "modelId", "service" }` the
  terminal frame carries — the route that actually answered, fallback
  included, with the billing service captured at dispatch. A tab that
  queued the send matches `inputId` against the ids it submitted and
  records the route as a recent even when it never watched the drained
  turn; an opened edge, a `turn.queued` acceptance, a pre-dispatch
  failure, and every non-send kind omit both. The input's words never
  ride the frame.

### Room queue

`conversation.queued` — a room-level notice **broadcast to every connected
socket** when a room's queue depth changes: a message accepted from another
thread, or the queue draining back to zero. Like `conversation.activity` it
carries no `seq`, is never journaled, and a `turn.watch` replay never
reproduces it.

```json
{
  "type": "conversation.queued",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "payload": { "waiting": 3 }
}
```

- `waiting` — how many messages wait on the room's worker, read from the
  queue when the frame is emitted. It rises as messages are accepted and
  returns to `0` when the queue drains; it is never a counter kept beside the
  queue, so a stale count cannot outlive the queue it describes.
- `inputs` — the durable acceptance queue's own projection, present when
  the server wires the store (ADR-0006): `{ "waiting": n, "held": {...} }`
  where `waiting` counts open `waiting` records and `held` is the first
  held record blocking strict FIFO — the same shape `GET
  /api/conversations/{id}/inputs` lists and the room projection's
  `inputs` field carries, including `holdReason` (`aged` | `failed`).
  It is emitted on every durable-queue transition — accept, claim and
  persist, hold, resume, recall, purge — so a tab renders the server's
  list, never a queue of its own. A record a live turn still holds is not counted here: a steer whose target turn has not folded it yet is that turn's pending steer, and enters `waiting` only once the turn is gone.
- A queued message is an **acceptance, not a promise**: nothing here says when
  its turn runs — but it is a *durable* one (ADR-0006): the record survives
  a restart and drains in FIFO order once the room is idle. A turn that
  ends failed or owner-stopped holds the room's waiting inputs with
  reason `failed`; an owner send releases those holds in sequence and
  queues behind them, while `aged` holds wait for an explicit resume or
  cancel — and a new input never overtakes an older waiting or held one.
  `waiting` counts the room's worker queue; the durable queue's own state
  rides room projections as `inputs` and lists at `GET
  /api/conversations/{id}/inputs`. The sender's tool reply says the same.

### Plan usage

`plan.usage` — a server-level notice **broadcast to every connected
socket** when a subject's cached subscription-usage reading changes: after
a boot or post-turn read, once a usage window's reset time has passed,
after a manual refresh, or when a read failure first makes the reading
stale. It carries no `conversationId`, no `seq`, and is never journaled;
late sockets read the current set with `GET /api/usage` instead of
replaying frames.

```json
{
  "type": "plan.usage",
  "payload": {
    "kind": "agent",
    "id": "claude",
    "name": "Claude Agent",
    "provider": "claude",
    "plan": "pro",
    "primary": {
      "label": "",
      "usedPercent": 16,
      "windowMinutes": 300,
      "resetsAt": "2026-12-06T17:40:00Z"
    },
    "secondary": null,
    "others": [],
    "readAt": "2026-12-07T01:00:00Z",
    "error": "",
    "stale": false
  }
}
```

The payload is the same reading object as the HTTP usage routes. `primary`
is the short or headline window/bucket and `secondary` the long one; either
may be `null`. `others` lists windows beyond those two rings. `label` is
empty for a time window and names a bucket such as `Auto` or `API`.
`windowMinutes`, `resetsAt`, and `readAt` are `null` when unknown. `stale` is true only when the latest read failed (`error` non-empty)
and an older successful reading (`readAt` non-null) is still being shown.

A billing-based key reports `balance` instead of windows: `balance` is `{amount, currency, asOf, tone}`, where `amount` is a decimal string in `currency` (for example `"4.21"` and `"USD"`), and `tone` is `neutral`, `warn`, or `bad` from the provider's warn and bad levels. `spend` is `{today, month, currency}`, decimal strings, present for OpenRouter. Both are omitted when there is no such figure. A key with a limit reports a `Key limit` window as its ring. The web never computes a tone or a percentage from `balance` or `spend`.

### Offline install

`offline.install` — a server-level notice **broadcast to every connected
socket** while an offline speech install runs (`POST
/api/media/offline/stt/install`). It carries no `conversationId`, no
`seq`, and is never journaled; a tab that missed frames reads
`GET /api/media/offline` for the current state. The final frame has
`phase` `done` or `failed`; `failed` carries `error`.

```json
{
  "type": "offline.install",
  "payload": {
    "kind": "stt",
    "phase": "model",
    "bytesFetched": 241591910,
    "bytesTotal": 487601967,
    "message": "Downloading model ggml-small",
    "error": ""
  }
}
```

`kind` names the component (`stt`; `tts` joins when its catalog does).
`phase` is `engine` (download and extract), `model` (download), `verify`,
then `done` or `failed`. `bytesFetched`/`bytesTotal` count within the
current phase; `bytesTotal` `0` means the size is not known yet.
`message` is the installer's own progress text; `error` is set only on
`failed`.

### Computer install

`computer.install` — a server-level notice **broadcast to every connected
socket** while an Optimus install runs (`POST /api/computer/install`). It
carries no `conversationId`, no `seq`, and is never journaled; a tab that
missed frames reads `GET /api/computer` for the current state. The final
frame has `phase` `done` or `failed`; `failed` carries `error`.

```json
{
  "type": "computer.install",
  "payload": {
    "phase": "download",
    "bytesFetched": 10485760,
    "bytesTotal": 38797312,
    "message": "Downloading Optimus 0.5.2"
  }
}
```

`phase` is `download` (byte counts advance), `verify`, `extract`, then
`done` or `failed`. `bytesFetched`/`bytesTotal` count within `download`;
`bytesTotal` `0` means the size is not known yet. `message` is the
installer's own progress text; `error` is set only on `failed`.

### Local models

`llama.update` — a server-level notice **broadcast to every connected
socket** when something about the local models changes. It carries no
`conversationId`, no `seq`, and is never journaled; a tab that missed
frames reads `GET /api/llama`.

```json
{
  "type": "llama.update",
  "payload": {
    "job": {
      "id": "3",
      "kind": "model",
      "target": "bekko-embedding-v1-a8m-q8_0",
      "label": "Bekko Embedding",
      "phase": "download",
      "done": 41943040,
      "total": 118637888
    }
  }
}
```

With `job`, the payload is that job's progress. `kind` is `runtime`,
`source` (a build from git), or `model`; `phase` is `queued`, `prepare`, `download`, `verify`,
`extract`, `check`, `fetch`, or `build`, then `done`, `failed`, or
`stopped`. `done` and `total` count within the phase, in bytes or build
steps; `total` `0` means the size is not known. `failed` carries `error`,
mostly a stable `code`, and for a build the end of its output in `log`. An
empty payload means the server, a version, or a model changed: read the
state again.

### Docker machines

`docker.update` — a server-level notice **broadcast to every connected
socket** while a template builds or Docker is being installed. It carries no
`conversationId`, no `seq`, and is never journaled; a tab that missed frames
reads `GET /api/docker` or `GET /api/docker/templates`.

```json
{
  "type": "docker.update",
  "payload": {
    "id": "dtpl_4f0c",
    "phase": "running",
    "step": "Building",
    "log": "#5 [2/2] RUN apt-get update\n",
    "startedAt": "2027-01-02T06:00:00Z"
  }
}
```

`id` is the template's, or `setup` for the installation. `phase` is
`running`, then `done`, `failed`, or `stopped`. `log` is the end of what was
printed, whole in every frame, and frames of one job come at most four times a
second. `failed` carries `error` and, when the cause is known, `code`;
`docker_restart_computer` and `docker_restart_session` mean that setup goes on
by itself after a restart or a new sign-in.

### Heartbeat

`{"type":"ping"}` — a server-level pulse sent on the same interval as the
protocol ping, as a plain JSON text frame. It carries no `conversationId`,
no `seq`, is never journaled, and expects no reply: it exists so a client
can tell a live link from a silently dead one, since control frames never
reach page script. A client must treat it as liveness only — never as a
frame for the turn controller — and may use the arrival of any valid
frame, this one included, as proof the socket is hearing.

```json
{ "type": "ping" }
```

### Stream frames

One turn's frames, in order. Every stream frame carries `conversationId`,
`turnId`, and `seq`.

`turn.delta` — incremental assistant text:

```json
{
  "type": "turn.delta",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 1,
  "payload": { "text": "Found it — " }
}
```

In a turn that answers a linked chat, text that may still turn out to be a
reserved word (`NO_REPLY`, `HEARTBEAT_OK`) is held back. It is sent as one delta
as soon as it can no longer be one, or when the step ends. A reply that is only
the word never streams; the history read after `turn.completed` brings the
message with `noReply: true` ([`contract.md`](./contract.md)).

`turn.phase` — a coarse status marker. `phase` is `"reasoning"` while the
model produces reasoning: one marker per reasoning stretch, no matter how
many chunks the provider streams. It is `"retry_wait"` while the harness
pauses before retrying a transient provider failure (rate limit or upstream
5xx) that produced no transcript output; once output has streamed, the
failure ends the turn with that partial rather than discarding it for a
retry. The same `"retry_wait"` applies while an agent room retries
`rate_limited` before the first agent update (Agent honesty). It is
`"offline"` while a provider-unreachable turn waits for this host's
network to return; that wait does not spend retry attempts. It is
`"compacting"` while the harness folds history to fit the context window
before a model call. It is `"slow_down"` while the harness waits the owner's
`conversation.slow_down` before a model call, and `"clock"` when an agent turn's `clock` word
changes (payload also carries `clock`, and `promptedAt` once the prompt is written). A
`retry_wait` or `slow_down` marker carries `retryAfterMs`, the pause length;
the other phases carry none of that. Any stream frame that follows ends the wait.

```json
{
  "type": "turn.phase",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 4,
  "payload": { "phase": "retry_wait", "retryAfterMs": 45000 }
}
```
All provider reasoning text, including raw `reasoning_content` and
`reasoning_text` as well as provider-supplied summaries, crosses as
`turn.reasoning` chunks in the same order as other stream events:

```json
{
  "type": "turn.phase",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 2,
  "payload": { "phase": "reasoning" }
}
```

`turn.reasoning` — one bounded chunk of provider reasoning text. Every
nonempty provider chunk crosses **in order**; chunks
larger than the 32 KiB outbound bound are split UTF-8-safely, so
reassemble by concatenating `text` fields in `seq` order. The text is
untrusted display content — render it escaped, never as markup:

```json
{
  "type": "turn.reasoning",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 3,
  "payload": { "text": "I'll compare the two cache paths…" }
}
```

`turn.tool_call` — the model requested a tool. This frame carries only
call metadata, so oversized arguments can never turn the request itself
into an oversized frame. `name` is the machine identity the call executes
and replays as; `description` is what the call does, the server's bounded
one-line projection of the stored call (never the input, the output, or
stdin — a projection, not a stored field), reading as the call did when
the frame went out. When the call is a Devin subagent run or one of its
members, `keys` carries the `acp.subagent` family
([ACP subagent](./contract.md#acp-subagent)); ordinary tools omit
`keys`. A repeated `turn.tool_call` with the same `callId` is the subagent
keys re-announcement: it replaces the row's `name`, `description`, and
`keys` and does not add a row. It is the only repeat an ACP agent produces
— a later `tool_call_update` that changes the title or input does not
re-emit, so the live row keeps the line it was drawn with while history,
the fusion report, and a reload read the finished record. Its
`callId` is always the parent tool-call id, never the subagent
`agentId`. Input, output, and result frames do not carry `keys` or
`description` — they correlate by `callId`:

```json
{
  "type": "turn.tool_call",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 3,
  "payload": { "callId": "call_9f2a", "name": "read_file", "description": "Read README.md" }
}
```

`turn.tool_input` — one bounded chunk of the exact `input` argument
string the model produced. Chunks follow the owning `turn.tool_call`
in order; concatenate `text` in `seq` order to reconstruct the argument
before rendering or copying it:

```json
{
  "type": "turn.tool_input",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 4,
  "payload": { "callId": "call_9f2a", "text": "{\"path\":\"README.md\"}" }
}
```

`turn.tool_started` — the identified call runs now and the owner can stop it
by itself: `POST /api/conversations/{id}/commands/stop` with this `callId`
ends the command and leaves the turn running. Sent for `exec` only; a
background session has its own stop, and a command an ACP agent runs stops
with the turn. The call's `turn.tool_result` ends it:

```json
{
  "type": "turn.tool_started",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 4,
  "payload": { "callId": "call_9f2a" }
}
```

`turn.tool_output` — a live output chunk for the identified call. Every
nonempty provider chunk is delivered **in order**; chunks larger than
the 32 KiB outbound bound are split UTF-8-safely into multiple frames,
so a burst or a large output produces one frame per bounded chunk —
reassemble by concatenating `text` fields in `seq` order. This is
progress content, **not** proof the call finished: the terminal outcome
is its own `turn.tool_result` frame.

Tool input and output are arbitrary data — they can legitimately
contain credentials, local paths, or commands. They cross because this
is a single-user loopback UI for its owner; treat them as untrusted
display text, never markup. The same data persists in the call's record
and is retrievable over HTTP history (`input`/`output`/`calledAt`).
Frames carry JSON strings, not binary: malformed UTF-8 emitted by a tool
is normalized by JSON encoding and is not promised byte-exact.

```json
{
  "type": "turn.tool_output",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 4,
  "payload": { "callId": "call_9f2a", "text": "partial output chunk" }
}
```

`turn.tool_result` — the identified call reached a terminal outcome.
`failed` is the executor's own verdict, not a guess parsed from the
output text; an empty successful result still gets this frame so a live
row can leave the running state. A call that produced media (`read_media`,
a browser screenshot) lists it in `attachments`, as the history API does
(`mediaType`, `modality`, `uri`, `name`): references only, which the client
fetches through the files API. It precedes `turn.step_finished`.

```json
{
  "type": "turn.tool_result",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 5,
  "payload": { "callId": "call_9f2a", "failed": false }
}
```

A call that produced an image:

```json
{
  "type": "turn.tool_result",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 6,
  "payload": {
    "callId": "call_a1b2",
    "failed": false,
    "attachments": [
      { "mediaType": "image/png", "modality": "image", "uri": "file:///tmp/frame.png", "name": "frame.png" }
    ]
  }
}
```

`turn.steer` — a user steering line folded into the running turn at an
inference safe point (after a tool result persisted, before the next
provider call). The text lands in history as an ordinary user message
**before** this frame emits — the fold persists first — so `recordId`
carries that line's own message id: the key a transcript joins the live
bubble to the stored row by, so one submission renders once, at the fold
position, live and after a reload. `recordId` is absent when the fold
wrote no line of its own (the CLI's `/steer` push, or a room that folds
the prompt without recording it); the live bubble is then the only copy.
Reassemble
by concatenating `text` fields in `seq` order like any chunked
content — an attachment-only input has empty text and still emits one
frame. `attachments` on the **first chunk** lists the uploads the
input carried, in the same shape `turn.tool_result` uses; later chunks
omit it. `inputId` is the **submission** — the `turn.steer` command's
`requestId`, which the stored line carries as its own `inputId`, or the
durable acceptance id a relayed input was recorded under — and it
correlates this fold with its ack, its recall, and the receipt snapshot;
it names no message and is never the transcript's join key. It is
absent for receipt-free input (the CLI's `/steer`). `final` marks the
last chunk of one input, so identical consecutive inputs render as
separate segments, never concatenated.

**Provenance on the fold frame.** The **first chunk** of a folded input
carries the same provenance records the persisted user message keeps and
history renders from: `userType` and `relay: { id, label, title }` for a
prompt another thread sent; `userType: "event"` and `event` for a system
event; `userType: "relay"` and `handoff: { kind, id?, label?, title? }` for a
fusion lead's brief to its sidekick; `userType: "dispatch"` and
`dispatch: { source, id?, name?, ref?, projectId?, by? }` for a prompt an
automation or the project board sent; `chat: { channel, sender, owner, quote, lost }` for a message
a linked chat delivered; `userType: "harness"` for machine context the
harness writes into the room itself — the auto-continue nudge, or the typed
resolution record a settled non-blocking `ask_owner` question injects, whose
`text` is the JSON envelope
`{"type":"owner_question_resolution","questionId","outcome","action","resolvedBy","answer"?}`
— context for the model, never owner-authored words. An owner steer typed
in this room omits them all.
`text` is always the body alone — the sender's words, the lead's brief —
never the head or frame a model reads around it. The client draws the live
bubble's head from those frame fields alone, never from the text body, and the
live head must match the reloaded history line exactly — no flash of a bare id
that later becomes a name. Parsing a `[From thread …]`, `[From automation …]`,
`[This message comes from the owner]`, `<lead_handoff>` (or any other) prefix
out of `text` is not a provenance path: that is what made live and history
disagree, and it is forbidden.

```json
{
  "type": "turn.steer",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 5,
  "payload": {
    "text": "also check the migration path",
    "inputId": "req-06",
    "recordId": "m_HTF7GBYCBGRP4YUORZHC3HXZII",
    "final": true,
    "userType": "relay",
    "relay": { "id": "c_otherthread0000000000000001", "label": "hawk", "title": "Lead" }
  }
}
```

The same two ids travel on a live-document steer part (`turn.watch`'s
snapshot and a resync carry it), so a reattached tab joins exactly as a
freshly loaded one does.

`turn.step_finished` — one provider call ended. This maps the domain's
`TurnEventFinished`, which is **per provider call, not per turn** — a
tool-using turn emits several of these. `finishReason` is one of `stop`,
`tool_calls`, `length`, `content_filter`; `usage` is the same shape as
the HTTP `Usage` projection:

```json
{
  "type": "turn.step_finished",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 5,
  "payload": {
    "finishReason": "tool_calls",
    "usage": {
      "inputTokens": 4120,
      "cacheReadTokens": 0,
      "cacheWriteTokens": 0,
      "outputTokens": 203,
      "totalInputTokens": 4120,
      "totalTokens": 4323
    }
  }
}
```

`turn.approval` — the running agent asks the owner for permission to run
one of its tool calls. The guard never appears here: its verdict is binary
(allow or deny, ADR-0015 §4), and a contact turn's denial is answered
inside the runtime — a harness tool call gets the guard's feedback as its
own result, an ACP permission ask gets that request's reject option. The owner answers over HTTP with
`POST /api/conversations/{id}/approvals/{requestId}` `{"optionId": …}`;
`GET /api/conversations/{id}/approvals` lists the questions still open.
`input` is the agent's own description of the call, display text only,
bounded to 32 KiB. `choice` is `allow_once`, `allow_always`, `reject_once`,
or `reject_always`.

```json
{
  "type": "turn.approval",
  "conversationId": "c_…",
  "turnId": "t_…",
  "seq": 6,
  "payload": {
    "id": "apr_…",
    "callId": "toolu_…",
    "title": "Read workspace files",
    "input": "{\"path\":\".\"}",
    "action": "read",
    "options": [
      { "id": "allow-once", "name": "Allow once", "choice": "allow_once" },
      { "id": "reject-once", "name": "Reject", "choice": "reject_once" }
    ]
  }
}
```

`turn.approval_resolved` — a question closed. `optionId` is the chosen
answer, or `""` when the turn ended or was cancelled before an answer.
Requests the agent's approval policy or a room's approval rule answers
itself never reach the owner and produce neither frame. A restricted
contact turn does not use the owner's approval broker, saved approval
rules, or elicitation surface; its access policy answers reported
permission requests.

A guard denial carries no frame of its own: the server persists it as a
system line on the room (`userType: "system"`, `guard` a
`{decisionId?, checkpoint, verdict: "deny", reason, confidence?, withheld, messageId?}`
record — see `contract.md` § Guard line) and the client reads it back through
history. The line's body is the feedback the serving model reads; it is never
delivered to a contact's chat, and a withheld reply stays in the room, marked
by its `messageId`, never sent.

`turn.elicitation` — the running agent asks the owner for input: a form
(`mode: "form"`, `schema` a JSON schema object of flat fields), a page to
visit (`mode: "url"`), or a structured question (`mode: "question"` —
`answerType` is `single_select`, `multi_select`, or `free_text`, with
`options` `[{id, label, description?}]`, `allowCustom`, and `blocking`).
`expiresAt` carries the request's deadline when it has one. The owner
answers over HTTP with
`POST /api/conversations/{id}/elicitations/{elicitationId}`
`{"action": "accept" | "decline" | "cancel", "content": {…}}` — for a
question the content is the canonical `{selected?, custom?}` answer its
`answerType` allows. `turn.elicitation_resolved` closes it with the
`action` — or `""` when the turn ended first — the resolver `by` (`owner`,
`lead` when a fusion lead answered its sidekick's or critic's question with
`sidekick_answer` or `critic_answer`, or the machine resolutions `expired` / `unanswered` /
`unattended`), and the accepted `content` when the answer was `accept`.
The room's history keeps the request, its outcome, and the same source as
`resolvedBy` on the recorded `elicitation` part; an accepted answer also
keeps its canonical content there, and a replayed live `elicitation` part
carries `by` and `content` once it is resolved.

```json
{
  "type": "turn.elicitation",
  "conversationId": "c_…",
  "turnId": "t_…",
  "seq": 4,
  "payload": {
    "id": "eli_…",
    "mode": "form",
    "message": "Which environment should I deploy to?",
    "schema": { "type": "object", "properties": { "environment": { "type": "string", "enum": ["staging", "production"] } }, "required": ["environment"] }
  }
}
```

`turn.plan` — the agent's plan, whole each time: `entries` is
`[{content, status, priority}]` with `status` `pending`, `in_progress`, or
`completed`. A later frame replaces the earlier plan.

`turn.notice` — something an agent or the runtime wants the owner to
know, which is not part of the reply: `severity` is `info`, `warning`, or
`error`, `title` is optional, and `text` is the message. A frame comes
from an agent's own notices, from its context compaction ("Compacting
context"), from a session the agent could not restore ("Session
recovered"), and from an agent that has not yet stopped when the owner's
message asked it to. The web client shows a `warning` or `error` as a toast and
stays quiet on `info`; nothing is stored.

```json
{
  "type": "turn.notice",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 4,
  "payload": { "severity": "warning", "title": "Heads up", "text": "The agent is still working." }
}
```

`turn.switched` — a model combo's next member goes on with the turn.
`recordId` is the id of the line already stored in the thread, and
`bindingFallback` its record: `from` (who would have answered), `to` (who
answers now), and `combo` with the members passed over and why. What streamed
before it stays: a finished step is in the thread, and a cut reply is stored
as interrupted. More than one can arrive in a turn. The `switched` part of a
live snapshot has the same two fields. A client draws the line once, whether
it read it from the frame, the snapshot, or history.

```json
{
  "type": "turn.switched",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 2,
  "payload": {
    "recordId": "m_…",
    "bindingFallback": {
      "from": { "providerId": "openrouter", "modelId": "z-ai/glm-5" },
      "to": { "agentId": "claude" },
      "combo": {
        "id": "combo_…", "name": "Always answers",
        "passed": [{ "providerId": "openrouter", "modelId": "z-ai/glm-5", "reason": "quota" }]
      }
    }
  }
}
```

`turn.media` — a picture, sound, or file an agent put in its reply, at the
point it arrived. The payload is an attachment reference, as history
serves it (`mediaType`, `modality`, `uri`, `name`); the client opens it
through the files API. At most eight arrive per turn. The same file is
kept with the reply as a `media` message part, and goes to a linked chat
with the reply's text.

```json
{
  "type": "turn.media",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 6,
  "payload": { "mediaType": "image/png", "modality": "image", "uri": "file:///data/uploads/u_1/chart.png", "name": "chart.png" }
}
```

`turn.context` — an agent's own account of its session's context window,
from its ACP `usage_update`: `used` tokens are held now, `size` is the
window, and `cost` (`{amount, currency}`) is the session's cost so far when
the agent prices its work. Each frame replaces the last. It feeds the
composer footer and is not part of the transcript; an agent that sends no
`usage_update` sends no frame.

```json
{
  "type": "turn.context",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 9,
  "payload": { "used": 53000, "size": 200000, "cost": { "amount": 0.0421, "currency": "USD" } }
}
```

### Terminal frames

Exactly one per turn, always the last frame — `turn.completed`,
`turn.failed`, or `turn.queued`.

`turn.queued` — a `turn.send` whose durable acceptance stayed in the
queue instead of running a turn (ADR-0006 §5 as amended): the input was
accepted behind older waiting or held records, or its record was held
or recalled before its job could claim it. No turn ran and nothing
failed — the input delivers later through the drain as its own
server-initiated turn, announced by `conversation.activity` like any
room job. The terminal carries `queued: true` and `inputId` — the
acceptance's dedupe identity, also listed at
`GET /api/conversations/{id}/inputs` — plus `userMessagePersisted:
false` and `resyncRequired: true`. It never carries `binding`: no turn
ran, so there is no dispatched route to name.

```json
{
  "type": "turn.queued",
  "requestId": "req-01",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 1,
  "payload": {
    "queued": true,
    "inputId": "in_9f2kq7mz",
    "userMessagePersisted": false,
    "resyncRequired": true
  }
}
```

`turn.completed` — emitted **only** after the application call returned
success and all persistence for the turn finalized. A `turn.step_finished`
is never a substitute: the domain finished event ends one provider call;
only the job's return ends the turn.

```json
{
  "type": "turn.completed",
  "requestId": "req-01",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 9,
  "payload": {
    "userMessagePersisted": true,
    "binding": { "runtime": "harness", "providerId": "p_8f2kq7mz", "modelId": "gpt-5", "service": "openai_api" },
    "clock": "working",
    "promptedAt": 1763851201800,
    "lastUpdateAt": 1763851209000,
    "steering": [
      { "inputId": "req-06", "state": "persisted" },
      { "inputId": "req-08", "state": "pending" }
    ],
    "resyncRequired": true
  }
}
```

- `binding` — on send turns whose fact reached dispatch, the route that
  actually ran: `{ "runtime": "harness" | "agent", "providerId"?,
  "agentId"?, "modelId", "service" }`. A provider route names `providerId`
  and `modelId`; an agent route names `agentId` and the model the agent
  reported serving with as `modelId` — the pick the room asked for stands
  in when the agent reported none. `service` is the billing service the
  route's provider endpoint belonged to **at dispatch** — `openai_api`,
  `chatgpt_plan`, `other`, or `unknown` for an agent route — captured
  when the turn ran, so a provider edited to the other OpenAI service
  before the terminal lands cannot reclassify it; a fallback turn names
  the fallback provider/model and its own service, not the intended
  binding it covered. A studio room's media model reports
  `runtime: "harness"` with its provider/model and service, and an agent
  that named neither a served nor a picked model carries no binding.
  Absent on edit and resume terminals and on a send that never
  dispatched.
- `userMessagePersisted` — present on send turns, always `true` at
  `turn.completed` (a send cannot complete without committing the user
  line). Absent on edit and resume turns.
- `clock`, `promptedAt`, `lastUpdateAt` — agent turns only; stamps
  omitted when absent (Agent honesty). Provider turns omit them.
- `steering` — on send turns, the bounded terminal receipt snapshot:
  every input submitted to this turn's mailbox with its final state —
  `persisted` (folded and committed), `pending` (unconsumed),
  `recalled`, or `unknown` (the acceptance's status could not be
  proven when its verdict settled). Content never
  re-crosses — the client owns the text it submitted; the snapshot only
  says what happened to it. An unconsumed input is `pending` and
  becomes the next turn; the snapshot records `pending` and does not
  carry the text again. An `unknown` input keeps its non-sendable tray
  row — its outcome is unproven, so the client neither restores a
  draft nor resends it.
- `resyncRequired` — **always `true`** on an accepted turn's terminal
  frame. Live frames never carry persisted message ids, tool results, or
  rewritten history, so a client MUST re-read `GET
  /api/conversations/{id}` and `GET .../messages` after every terminal
  frame rather than reconstructing state from the stream.

`turn.failed` — the turn ended unsuccessfully. This is terminal for
**every** failure mode of an accepted turn: queue rejection,
cancellation, provider errors, engine faults — a client never waits
indefinitely after `turn.opened`. (A command rejected before
allocation gets `error`, not this frame — there is no turn to fail.)

```json
{
  "type": "turn.failed",
  "requestId": "req-01",
  "conversationId": "c_k4j9xm2p8q1vz7w0t6nb5r3yhd",
  "turnId": "t_3kd9xm2p8q1vz7w0t6nb5r4yhf",
  "seq": 9,
  "payload": {
    "status": 502,
    "code": "upstream_error",
    "message": "provider rejected the request (HTTP 502)",
    "userMessagePersisted": true,
    "resyncRequired": true
  }
}
```

- `status` — the same HTTP-shaped status the REST surface would return
  for the failure: `400` invalid, `402` agent quota, `404` missing,
  `408` canceled, `410` deleted-underneath, `413` provider context
  overflow, `429` room queue full (or upstream / agent rate-limit,
  `code` `upstream_error`), `500` internal, `502`/`504` upstream,
  `503` shutting down. Agent honesty maps each `agentClass` to its
  status and code.
- `code` — the same stable code strings as the HTTP problem catalog
  (`invalid_argument`, `not_found`, `interrupted`, `gone`,
  `input_too_large`, `queue_full`, `internal`, `upstream_error`,
  `quota_exhausted`, `agent_credential`, `unavailable`,
  `upstream_timeout`). Command-level `error` frames may additionally
  carry `unimplemented` for a recognized command whose phase has not
  landed yet (none today — reserved for future commands) and
  `queue_full` for turn admission, not just room mailboxes.
- `message` — display-safe only; **internal causes are never exposed**.
- `userMessagePersisted` — on send turns, whether the user line
  committed before the failure (`true` = it is in history even though
  the turn died — the failed-send receipt, A17 / B-113 / D-18). That
  is the saved-or-not flag; no other field. On edit and resume turns
  it is absent, never claimed. No `turn.failed` means no receipt; the
  client does not say the line was saved.
- `binding` — the same dispatched-route object as `turn.completed`,
  present only when the turn reached dispatch before failing: a
  post-dispatch failure names the route that ran (or the fallback that
  covered), while a failure before dispatch omits it. Absent on edit
  and resume terminals.
- `afterText` — present and `true` only when the failed turn had already
  written assistant text before it died: the partial answer stays in
  history and is incomplete, so the failure surface says so rather than
  offering an empty retry. Absent on every other terminal — a turn that
  failed before answering, an interrupted (408) turn, and a shutdown
  casualty never carry it.
- `agentClass`, `retry`, `retryAt`, `agentMessage` — on an agent
  failure that holds the room, the same four fields as the list and
  detail rows (Agent honesty). Omitted when no hold applies.
- `clock`, `promptedAt`, `lastUpdateAt` — agent turns only; stamps
  omitted when absent (Agent honesty).
- `steering` — on send turns, the same terminal receipt snapshot as
  `turn.completed`: a `pending` input is unconsumed and becomes the
  next turn. The client does not restore it to the draft. Draft return
  is only an explicit recall.
- `resyncRequired` — always `true`, same as `turn.completed`: re-read
  persisted state over HTTP after every terminal frame.

## Sequencing and ordering

- `seq` is **per turn**, starting at `0` (`turn.opened`) and strictly
  increasing by one for every subsequent frame of that turn, terminal
  frame last. `turn.cancel_ack`, `turn.resync_required`, and `error`
  are command replies and carry no `seq`; `conversation.activity` is a
  room-level broadcast and likewise carries none.
- Frames of one turn are totally ordered. **There is no cross-turn
  ordering guarantee** — interleaved frames of two turns are valid, and
  clients correlate by `turnId`, never by arrival position.
- `requestId` correlates a command to its `turn.opened`, terminal frame,
  `turn.cancel_ack`, or `turn.resync_required`/`error` reply — whichever
  applies. Stream frames mid-turn do not repeat it (they attribute via
  `turnId`).

## Liveness, size, and backpressure

- **Admission is bounded.** The hub admits a fixed number of concurrent
  turns; beyond it a `turn.send` is rejected before any work or id
  allocation with a pre-allocated `error`/`queue_full` reply. The
  admission cap is a deployment constant — the contract guarantees only
  that the bound exists.
- **Ping/pong** ride the WebSocket control frames: the server pings on a
  regular interval and drops a socket that misses its pong deadline;
  client pings are answered. On the same tick the server also sends the
  `{"type":"ping"}` heartbeat text frame, the only liveness signal page
  script can observe. Intervals are implementation constants,
  not negotiated.
- **Frame size** is bounded in both directions. An oversized inbound
  frame is a connection-level violation: it is rejected with an `error`
  frame when parseable, and the socket may be closed with a
  policy-violation or too-big close code — it is *not* a `turn.failed`
  `413` (that status in a terminal frame means an application/provider
  payload limit, not frame size). Byte limits are deployment constants;
  the contract guarantees only that they exist.
- **Backpressure:** the domain's `TurnEventHandler` is synchronous — a
  blocked consumer stalls the provider read loop. The hub therefore
  buffers per subscriber with a bounded queue; on overflow it terminates
  *that subscriber's delivery* (close the socket, or drop it from the
  turn's fan-out), never the turn and never other subscribers.
- **Stream frames are bounded too.** A single provider delta, tool
  argument, or tool output burst is split into multiple frames rather
  than allowed to dwarf the journal or one subscriber's queue — chunks
  are cut on UTF-8 boundaries so reassembly is byte-exact.
- **The journal is bounded.** Each turn keeps only a bounded tail of
  frames (frame count and byte caps, plus an age limit on finished
  turns) — enough for short-window `turn.watch` reattachment, never
  unbounded growth. A window the journal can't satisfy honestly is a
  `resync_required`, never fabricated deltas.

As implemented today the constants are: max 32 concurrent turns, max 64
concurrent sockets (a full hub rejects the upgrade with `503`
problem+json before the handshake), 64 KiB inbound frames, 64 queued
outbound frames per socket, a hard 1 MiB cap on any single outbound
frame (a frame that can't fit — e.g. oversized provider-originated
metadata — terminates that turn with a sanitized `turn.failed` `413`),
a journal of 512 frames / 4 MiB / 2 minutes post-terminal retention,
pings every 25 s with a 60 s pong deadline — each tick also writes the
`{"type":"ping"}` heartbeat frame — a 10 s write deadline,
32 steering submissions per turn lifetime, requestIds of at most 128
bytes on `turn.steer` and `turn.steer_recall`, and
`turn.delta`, `turn.reasoning`, `turn.tool_input`, `turn.tool_output`,
and `turn.steer` text chunks of at most 32 KiB.

## Lifecycle races, catalogued

- **`opened` before any real work.** `turn.opened` only means the
  command was accepted and scheduled — the job may still bounce off a
  full mailbox (`429`), a deleted room (`410`), an unbound provider
  (`400`), or a non-editable `messageId` (`400`/`404`); every such
  outcome arrives as the terminal `turn.failed`.
- **Disconnect mid-turn.** Nothing aborts; the turn runs to its terminal
  state against the server-scoped context. Reconnect + `turn.watch`
  (or plain HTTP re-read) recovers it.
- **Cancel racing completion.** `turn.cancel` against a turn that already
  finished answers `error`/`not_found` — there is no retroactive cancel.
- **Edit preemption.** An edit preempts the running turn (`turn.failed`
  `408` on the preempted turn) and queues ahead of pending sends.
- **Delete under queued work.** `DELETE /api/conversations/{id}` retires
  the room; queued turns end `turn.failed` `410 gone`.
- **Failed send with a committed user line.** `turn.failed` may carry
  `userMessagePersisted: true` — the message is in history; render from
  `GET .../messages`, not from the frame stream.
- **Steering ack lost in a disconnect.** `turn.steer_ack` and
  `turn.steer_recalled` are journaled — a `turn.watch` replay re-emits
  them. A submission whose outcome stays unknowable (socket dropped
  before the ack, journal expired) resolves through the steering
  snapshot on `turn.resync_required`/terminal frames plus the HTTP
  history re-read. An input absent from every snapshot and history is
  *unknown* — the client surfaces it and lets the user decide; it never
  auto-resends.
- **Recall racing the safe point.** A `turn.steer_recall` landing after
  the fold took the input answers `not_found` — the input is already on
  its way into history and the fold's `turn.steer` chunk arrives like
  any other stream frame.
- **Shutdown.** A graceful shutdown ends live turns `turn.failed` `503`
  before closing sockets — best-effort only: on an abrupt process exit
  (crash, `SIGKILL`) no terminal frame is guaranteed. After a restart
  the client reattaches with `turn.watch` or re-reads persisted state
  over HTTP; a turn orphaned by a crash resolves to `resync_required` or
  whatever history actually committed.

## Out of scope (initial contract)

- Tool approval prompts or policy questions to the browser — tool
  permission is decided by the domain schema, not negotiated per call.
- Settings or provider change events — poll the HTTP endpoints.
- Room-wide presence events — the only broadcast is the
  `conversation.activity` notice; turn streams stay owner + watchers.
- Attachments of any kind on `turn.send`.
- Binary frames, subprotocols, per-message compression — plain JSON text
  frames only.
