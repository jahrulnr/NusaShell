# Architecture

NusaShell is a local agent workspace (module `github.com/jahrulnr/nusashell`).
A conversation runs on one of two runtimes: the **model runtime**, this
harness's own turn loop against an API provider (OpenRouter, OpenAI,
Anthropic, Gemini, any compatible endpoint), or the **agent runtime**,
where an external agent CLI speaking the Agent Client Protocol (Claude
Agent, Codex, Gemini CLI, …) runs the turn with its own tools. The harness
owns the conversation record, the workspace binding, approvals, and the
transports; a room can move between runtimes at any turn. The WebUI
(`nusashell serve`, the default command) is the transport today; the
layering keeps adding another one cheap.

Vocabulary used everywhere in code and docs:

| Term | Meaning | Example |
|---|---|---|
| Provider | A configured API endpoint with a model catalog | `openrouter`, `openai`, a local Ollama |
| Model | One catalog entry of a provider, or the model an agent runs | `openrouter/auto`, `opus-5.5` |
| Upstream | The backend serving a model behind an aggregator provider | DeepInfra behind OpenRouter |
| Effort | Reasoning effort requested for a model | `high` |
| Agent | A configured external agent CLI speaking ACP | `claude`, `codex` |
| Runtime | Who runs a room's turns: `model` (a provider) or `agent` | |
| Project | Named group of rooms that work on the same folders; the first folder is the primary one | `nusashell` with `~/code/nusashell` |
| Channel | A chat surface outside the WebUI that talks to rooms | `whatsapp`, `telegram` |
| Chat | One conversation on a channel (a DM or a group), linked to one room | a WhatsApp group |
| Label | A room's short `@handle` that a chat uses to pick it (`/room @label`) | `@otter` |
| Routing | Where a room's replies go: the asking chat, every linked chat, and whether approvals are asked in chat | |
| MCP server | A tool server a room reaches over the Model Context Protocol; built in: `conversation`, `browser`, `memory`, `chat`, `board`, `skill`, `media`, for agents `owner_mcp`, and conditionally `fusion` | `browser` |
| Browser session | A room's own tab in the server's headless browser, driven by the `browser` tools and watched live | |

This document describes the layers, the rules that keep them honest, and
the end-to-end path of one turn. Companion documents go deeper:
[the domain model](./domain-model.md) covers aggregates, entities, and
enums; [the persistence layer](./persistence.md) covers storage formats;
[adapters](./adapters.md) covers provider wires and tools;
[the CLI guide](./cli-guide.md) covers the admin commands; and
[extending](./extending.md) walks through adding a provider or tool.

## Layer map

```mermaid
flowchart TB
    main["cmd/nusashell — composition root"]

    subgraph delivery["infrastructure/delivery — transport boundary"]
        adm["cli/admin — onboard · provider · agent · config · serve"]
        httpd["http — REST reads/writes · WebUI assets"]
        wsd["websocket — multiplexed turn channel"]
    end

    subgraph app["application — use cases"]
        conv["conversation/ — per-room worker broker · approvals"]
        job["job/ — Send · Edit · Resume · Compact · Delete"]
        mgmt["provider/ · agent/ · setting/ · setup/"]
    end

    subgraph domain["infrastructure/domain — pure DDD, no I/O"]
        model["aggregate · entity · valueobject · enum"]
        ports["ports: repository/ · service/ · event/"]
    end

    subgraph adapters["infrastructure — adapters & mechanisms"]
        repo["repository/ — JSONL conversations · provider & agent JSON · sqlite secrets"]
        svc["service/ — four text wire adapters · ACP agent runtime · tools"]
        mech["config · worker · prompt · error · redact · system"]
    end

    main --> adm
    main --> httpd
    main --> wsd
    main -. wires .-> repo
    main -. wires .-> svc
    httpd --> conv
    httpd --> mgmt
    wsd --> conv
    adm --> mgmt
    conv --> job
    job --> model
    job --> ports
    repo -. implements .-> ports
    svc -. implements .-> ports
    job --> mech
```

| Package | Role |
|---|---|
| `cmd/nusashell` | Composition root: argv mux, then wires repositories, adapters, tools, and apps in `wire.go` |
| `infrastructure/delivery/cli/admin` | Operator subcommands (`onboard`, `provider`, `agent`, `config`, `serve install`, …) and `term/` ANSI safety |
| `infrastructure/delivery/http`, `infrastructure/delivery/websocket` | WebUI transport — Gin REST (`nusashell serve`), embedded assets, loopback `Host`/`Origin` guards, and the multiplexed turn WebSocket |
| `application/conversation` | Broker: maps conversation ids to per-room `worker.Worker`s, owns queue order, preemption, eviction, shutdown, and answers agent approvals and elicitations |
| `application/job` | The use-case bodies: `Send`, `Edit`, `Resume`, `Compact`, `Delete`, `Rename`; `runTurn` (model runtime), `runAgentTurn` (agent runtime), and the `Approvals` and `Elicitations` brokers |
| `application/provider` | Provider management: upserts, vault key-reference writes, sanitized `ProviderInfo` projections |
| `application/agent` | Agent management: upserts with env values vaulted, host detection, model listing, process status, sign-in and sign-out |
| `application/setting`, `application/setup` | Operator view/mutation of the JSON config file; first-run config provisioning |
| `infrastructure/domain` | Pure domain: `aggregate/`, `entity/`, `enum/`, `valueobject/`, `event/`, plus ports in `repository/` and `service/` |
| `infrastructure/repository` | Storage adapters: conversation JSONL and tool output, provider and agent JSON, sqlite secrets, logs, config documents, workspace files, and directory metadata |
| `infrastructure/service` | Outbound adapters: four `core/text/*` wire adapters (completion, responses, messages, generatecontent), the ACP agent runtime (`agent/`, protocol in `agent/acp/`), `tool/` implementations, and `wire/` encoding helpers; storage goes through injected repository ports |
| `infrastructure/config`, `worker`, `prompt`, `error`, `redact`, `system` | Mechanisms: settings parsing, the serial job executor, embedded prompts, the error contract, credential scrubbing, host-OS integration (the service-manager port and its per-manager implementations — systemd today, selected by build tag + presence probe) |

## The dependency rule

Dependencies point inward. `infrastructure/domain` imports nothing
outside the standard library and itself: the ports for persistence
(`infrastructure/domain/repository`), provider calls and tools
(`infrastructure/domain/service`), and streaming (`infrastructure/domain/event`)
live inside the domain as interfaces, and every implementation lives
outside it. `TextModelService.Send` in `infrastructure/domain/service/text.go`
is the canonical example — each registered execution-environment driver owns
its `map[enum.Style]dservice.TextModelService`, never an `*http.Client` in the
application.

The application layer speaks almost only to those ports.
`application/job.Deps` (`application/job/job.go`) is the whole reach of a
use case: two repository ports, a map of environment drivers, injected
use-case tools, and normalized config. Each driver bundles its workspace
repository, provider adapters, and tool executors. Compaction's scratch
dialogue carries the room's whole call surface — the `summary` tool the
model must answer through rides every room's catalog, and only the fold
executes it — and lives in `infrastructure/service/tool/summary` like
every tool implementation, reaching the job as an injected
`service.Tool` port on `Deps`. Everything else in `application/` is port-shaped: nothing
there knows what JSONL is or what SSE stands for.

Everything concrete meets in `cmd/nusashell`. `run` and `serve` load
config and open the sqlite secret store through `admin.LoadBoot`;
`compose` (`wire.go`) constructs the local filesystem repositories, builds the
four `enum.Style` text adapters (completion, responses, messages,
generatecontent), constructs the agent tools, and registers them as the
`local` environment driver for `appconversation.New`. Each room persists its
environment identity; Send/Edit/Compact select the corresponding bundle for
that room. An unavailable driver fails explicitly instead of falling back.
The result is surfaced through the `serve` HTTP/WebSocket stack. `main.go`'s own comment sets the tone:
for admin subcommands "this file is the mux, not the handler" — routing
to `infrastructure/delivery/cli/admin` functions that return exit codes,
keeping even argv dispatch a delivery concern.

Storage access is injected by capability: file tools and provider-time
media resolution use `repository.Workspace`; terminal spill
output uses a conversation-owned `repository.ToolOutput`; settings and setup
use `config.Store`; directory browsing uses its own store.
The process runner and HTTP/WebSocket transports remain separate from storage.
`ExecTool` receives a `terminal.Runner` alongside its output repository.
Registering a new environment means composing its workspace repository,
runner-backed tools, and media-aware provider adapters as one bundle; tool
and provider code need no per-backend branches. The current filesystem picker
and CLI attachment session remain local-only delivery features until a remote
driver and its browsing/attachment UX are implemented.

A consequence worth internalizing: `application/conversation` could host
a CLI, an HTTP handler, or a test harness with identical results — the
http and websocket packages are live transports on the same use cases,
not a parallel product.

## Who owns a rule

The repository's `AGENTS.md` files do something unusual: they assign every
*decision* an owner before assigning code a home. The root file states it
plainly — "the package's location does not make a new rule appropriate
there" — and the per-layer files refine it:

- **Domain** (`infrastructure/domain/AGENTS.md`) owns every invariant that
  should hold for any caller and any provider: whether a message may be
  edited (`Conversation.RewriteFrom`), whether a tool may be offered to the
  model (`ToolSchema.CallableByAgent`), how token accounting adds up
  (`Usage.Add`). It is "thin and pure" — business rules and normalized
  state, no I/O, no wire formats, no provider vocabulary in field names.
- **Application** (`application/AGENTS.md`) owns sequencing and policy:
  queue order and preemption live in `conversation/`; provider selection,
  when to persist, when to compact, tool execution, and event emission
  live in `job/`; provider lifecycle and sanitized projections live in
  `provider/`. It *enforces* domain decisions but must never reimplement
  them — the file warns explicitly that "existing code is not proof of
  correct ownership", citing `provider/buildModel`'s negative-parameter
  check as input validation that would belong on `entity.Model` if it
  ever became a model-wide rule.
- **Repositories** (`infrastructure/repository/AGENTS.md`) own storage
  mechanics — record shapes, hydration, atomic writes, segment surgery —
  and may re-guard storage constraints (an id about to become a path
  segment is revalidated), but never restate a business rule. Shared
  decisions live in domain: `rewriteCut` applies the editability rule by
  calling `entity.EditableMessage` on the storage tuple — the same
  function `Message.Editable` delegates to — so the check has one owner
  even though the repository runs it pre-hydration.
- **Services** (`infrastructure/service/AGENTS.md`) own protocol
  translation and side effects: one request/response leg on the wire,
  one tool execution, one agent process. Provider selection, retries,
  conversation mutation, and tool *permission* are all explicitly owned
  elsewhere.
- **Mechanisms** (`infrastructure/AGENTS.md`) — `config`, `worker`,
  `prompt`, `error`, `redact` — implement contracts and nothing else.
  `prompt/` loading text must not silently redefine a domain invariant;
  `worker/` schedules interruptible jobs "without knowledge of
  conversations"; `config/` defaults are configuration, "not domain
  meaning".

The practical upshot for anyone editing the tree: when a change spans
layers, trace from use case through port to adapter, put each decision at
its owner, and update the callers. Do not mirror the check in the outer
layer because that is where the stack trace happened.

## Anatomy of a turn

Everything below is the real path, traced through the code. The cast:
`infrastructure/delivery/websocket/conversation/hub.go` (the turn
channel), `application/conversation/send.go` (the broker entry),
`application/job/send.go` and `turn.go` (the use case),
`infrastructure/domain/service/text.go` (the port), and
`infrastructure/service/core/text/completion/` (the adapter). An agent
room takes the same path to `job.Send`, then branches to `runAgentTurn`
(`application/job/agent.go`) and the `AgentRuntime` port, implemented
over ACP in `infrastructure/service/agent/`.

The client surface advertised to agents is narrow and enforced, not just
declared. `fs` reads are size-capped. `fs` writes require an active turn and
go through NusaShell's approval policy, except writes inside the session
folders when the agent reports an active bypass mode. Explicit agent
permission requests, writes outside the session folders, and protected
paths keep their existing handling. `terminal/wait_for_exit` is capped at
**15 minutes** —
a timed-out wait kills the process tree and releases the terminal, so a
child that never exits cannot hang the turn. Agents running longer
commands are expected to poll `terminal/output` instead of waiting.

### 1. Delivery: input becomes a submission

The WebUI sends a `turn.send` command over the WebSocket
(`docs/api/websocket.md`). `Hub.turnSend` decodes it strictly, parses the
per-turn selections — `providerId`/`modelId` or `agentId`/`modelId`,
effort, upstream, workspace, environment — into `job.SendOptions`, binds an
exact-turn steering mailbox, and admits the turn: a `turnId`, a seq-0
`turn.opened`, and a bounded journal for reattach. The hub then calls
`ConversationApp.Send` with an event handler that projects each
`TurnEvent` onto sequenced frames. Validation — an empty submission, a
broken or missing provider or agent, a model outside the catalog — is the
use case's call in `ConversationApp.Send`/`job.Send`, not the hub's.

### 2. Broker: the conversation is a room with one worker

`ConversationApp.Send` (`application/conversation/send.go`) mints a
`c_<base32>` id when the caller passes none — the returned `SendResult`
always names the room so streamed events can be attributed — then posts
an `appjob.Send` to the room's worker through `post`.

`post` (`application/conversation/conversation.go`) owns the worker map:
spawn on demand, `Submit` FIFO for sends, `Preempt` for edit/delete —
preemption interrupts the running job *and* cuts ahead of the wait line,
so an edit lands on the turn it just killed while queued sends still run
against rewritten history. A full mailbox answers 429; a submit racing
teardown gets `ErrClosed` and is reposted onto the successor worker —
"a job that arrives after the room died belongs to the next room, not the
corpse." Workers are reaped when idle, and `Delete` retires one
explicitly by returning `worker.ErrTerminate`, which drains the queue to
410 replies and frees the id.

The worker itself (`infrastructure/worker/worker.go`) is deliberately
dumb: one goroutine, a bounded queue, `Execute` on its own context,
`Interrupt` as the soft stop and `Terminate` as the hard one. It knows
nothing about conversations — which is exactly why conversation policy
stays testable in the application layer.

### 3. The job: load, bind, persist the user line

`Send.Execute` (`application/job/send.go`) runs on the worker's goroutine
under a ctx that dies on caller cancel, `Interrupt`, or worker kill —
`Base.Cancellable` composes all three, and `finish` guarantees a reply so
a wedged waiter never happens.

The body reads plainly because the rules are already placed:

1. `Convs.Load` the aggregate; a 404 means create it (an FE-minted id
   becomes the room's name, a job-level 400 covers an invalid one).
2. `resolveProvider` picks the provider and model — job overrides win, then the
   stored binding — and resolves them to live objects: the `Provider`
   aggregate via `Providers.Load` (key refs dereference here, and only
   here), the `Model` from `gw.Model(modelID)`, and the adapter from
   `Services[model.WireStyle(gw.Style())]` — a model may pin a style that
   overrides the provider default. No adapter registered for the style is
   a 500 "deployment defect, not a user error."
3. Build the user `entity.Message`, attach uploads and annotation
   screenshots, record the owner's references and annotations,
   `conv.Append`. `Message.AsModelReplay` spells references and
   annotations out after the text for every later model call.
4. On a fresh room, bind provider/model and derive the title from the first
   line *before* the first write — a failed send still leaves a room that
   can retry with empty overrides.
5. Apply the embedded system prompt when the aggregate lacks one. This is
   deliberate: the prompt "is code, not data," shipped in the binary via
   `infrastructure/prompt` (embedded `system/conversation.md`) and never
   persisted, so a template upgrade reaches every room on its next send.
6. `AppendMessage` the user line under the `PersistenceReceipt` — the
   receipt answers "did my message commit?" even when the caller's ctx
   won the race, which is what lets the UI distinguish "your message is
   in history but the turn died" from "nothing happened." A fresh room
   whose user line never committed is rolled back via `Delete`.

### 4. The agent loop: `runTurn`

`Deps.runTurn` (`application/job/turn.go`) is shared by Send and Edit —
the one extraction the layer's own method-shape rule sanctions, since it
is reused. Each iteration:

- **Maybe compact.** `maybeCompact` compares `conv.EstimatedTokens()`
  (a chars/4 heuristic plus a flat 3000 per attachment, sized for an
  image as the wire sends it — a budgeting number, never billing truth) against `model.CompactionBudgetTokens(
  CompactBudgetPct)`. The budget is computed per call so a mid-session
  model switch applies immediately. At most one compaction per turn; a
  tail that still overflows after folding is "the provider's call."
- **Bind one workspace per turn.** `TurnWorkspace` resolves the room's
  bound workspace, else the driver's `FallbackRoot()`, and `runTurn`
  binds it into `dservice.WithWorkspaceDir` for file tools and the `exec`
  cwd. The same resolution feeds the committed head's workspace section —
  the directory the model sees is the one the tools obey, and a rebind
  reaches it as a section-change reminder, never a rewritten prompt.
- **Record where the turn came from.** `SendOptions.Origin` carries the
  web/channel/automation/thread source through Send, Edit, and Resume;
  `runTurn` announces it as a harness reminder before the provider call.
  The origin lives in per-turn history, never in the system prompt, so
  the cached prompt prefix does not change with the transport. The same
  origin already announced is not repeated; a different origin, or one
  sealed by compaction, records again. ACP agents receive the same value
  as a prompt context block, since their sessions do not read NusaShell
  history.
- **Add notes for a model line, never a second prompt.** Every model gets
  the same `conversation.md`. A line that needs more (today only hosted GPT,
  read from the model id by `enum.ModelLineageOf`) also gets
  `infrastructure/prompt/system/model-<line>.md` as the head's first section,
  before the persona and the project's instructions. Switching a thread to
  another line announces the new notes or their removal in one reminder. To
  add a line, add its constant, its id rule, and its file; a rule every model
  should follow goes in `conversation.md`.
- **Build the system prompt, store none of it.** The committed head — the base
  prompt and its standing sections — is built on a room's first turn after a
  start and kept in memory (`job.RoomHeads`), so it stays byte-identical while
  the server runs and a new version's rules reach every room at once. What
  changes meanwhile arrives as a reminder. A head built over older section
  reminders adds one that says it replaces them
  ([ADR-0032](adr/0032-the-harness-owns-the-system-prompt.md)).
- **Carry the skills catalog in the head.** The committed system head's
  skills section renders the effective catalog as one compact line per
  skill — name, source, single-line description — the same text the
  `skills` tool answers when the agent calls it. A catalog change lands
  as one harness reminder carrying a line-based delta (added, changed,
  removed skills), diffed against the announced baseline; fields the
  render does not carry cannot produce a notice. `read_skill` loads
  selected bodies on demand in a provider room. ACP rooms receive the
  builtin, learned, and plugin slice of that catalog through the
  read-only `skill` MCP server (`list`, `read`, `read_resource`), scoped
  to the thread's effective workspace — the harness already exposes the
  workspace and global roots itself, and hidden names answer as unknown;
  the duplicate MCP wrapper tools are deliberately not exposed to
  provider rooms. The system prompt teaches selection; skill metadata
  stays in the head section rather than being appended per step.
- **Hydrate system context.** The same executed hydration phase runs every
  enabled system-callable tool on the driver — the bundle's `ToolContexts`
  renders them sorted by name. Each record dedups against its announced
  baseline under the same name and input; a tool may implement
  `job.ToolDeduper` (`DedupKey`) to normalize volatile output fields so a
  ticking timestamp never forces a re-record, a `job.DeltaHydration`
  producer sends only its own notice while a baseline stands, and every
  changed record lands as one harness reminder. Private Python provisioning is lazy
  through the CLI interpreter entrypoint; its process/network work belongs to
  `service/runtime`, while launchers, extraction, staging, and cache
  publication belong to `repository/runtime` through the `PythonRuntime`
  repository port.
- **Call the provider.** `svc.Send(ctx, conv, prov, key, accountID, wireModel, captureEvent)`
  — one attempt. It reads `conv` and changes nothing: the reply it answers
  is recorded once with `conv.ApplyReply(reply)`, beside an error too.
  `captureEvent` is the ADR-0031 boundary: an event that becomes
  transcript data goes into the room's history as `reply_stream` lines
  while the reply is written. Text and tool output are shown at once and
  written within a second; a steer, a decision, and media are written
  before they are shown. A failed write cancels only that attempt, and a
  reply that showed anything is not retried. Before the loop, `conv.SetTools` reapplies the room's
  declaration view every turn because a stored conversation can predate
  the catalog; without it "the model invents names it was never offered."
  The view is `roomToolSchemas`: the driver's fixed tools plus the
  harness-owned `ask_owner`, `mcp_search`, and `mcp_call`, the compaction
  `summary` schema last — the same list the fold's scratch request
  carries. The owner's external MCP tools (`EnvironmentBundle.Extra`)
  never ride `tools[]`: they stay byte-stable as servers change, reachable
  only through `mcp_search` (discovery, `select:<ref>` for full schemas)
  and `mcp_call` (the sole execution path, arguments validated against
  the live target schema), with an `mcp_inventory` record snapshotting
  the reachable refs when the name set changes.
- **413 means believe the provider.** If the estimate said fine but the
  provider returned `StatusPayloadTooLarge` and no compaction ran yet,
  `runTurn` compacts once and retries — the one place the error
  contract's status drives a behavior today.
- **Verify the port contract.** The port promises one assistant append
  per call; `runTurn` diffs `conv.Messages()[before:]` rather than
  trusting `conv.Last()`, so persistence follows the adapter's actual
  appends and a zero-append return fails loudly.
- **Persist immediately.** Each appended message goes through the
  stream-aware commit — a streamed reply's message line closes its
  `reply_stream` lines under the ID they reserved and repeats none of
  their text, any other uses ordinary `AppendMessage` — then `Save`
  flushes meta (bindings, usage). A stream without its message line is
  what a crash left; the next boot makes an interrupted reply of it.
- **Execute pending calls.** `pendingCalls` selects `TooltypeOrigin`
  calls with no output on the last message. For each, the turn checks
  the schema's `CallableByAgent` — the permission decision lives on the
  `ToolSchema` value object and fails closed — then runs
  `tool.Execute(ctx, call, emit)`. Executor failures become the tool's
  output ("the model deserves honest results"); only cancellation aborts
  the turn. While the executor streams output, it is recorded in
  `tool_stream` lines on that already canonical call, up to 64 KB; a
  hard death lets boot recovery patch the same call as failed evidence
  instead of rerunning it. `msg.SetToolOutput` records raw text and fixed
  latency; `UpdateToolCallOutput` persists a patch
  record keyed by call id — resolvable globally, so a call sealed into an
  archive segment before its output arrived still patches correctly. That
  patch closes the recording, and only then does the terminal result
  event publish.
- **Loop or stop.** No pending calls ends the turn. Hitting
  `MaxTurnStep` (default 512) returns a 500 and *keeps* the unanswered
  calls in history — "the model did ask," and a retry replays them.

Back in `Send.Execute`, a successful turn re-binds the resolved
provider/model and `Save`s — an existing room adopts an override only when
the turn under it succeeded, so a failed retry leaves the old binding
intact.

### 5. The adapter: one wire leg

`textcompletion.Service.Send`
(`infrastructure/service/core/text/completion/completion.go`) is a
stateless translator — endpoint, key, and stream flag come off the `gw`
argument every call, so a re-`Load`ed provider (rotated key, moved
endpoint) takes effect without touching the service.

`encodeRequest` maps domain state onto the OpenAI-shaped body: system
prompt to a system message, messages through `encodeMessage` (model-origin
calls become `tool_calls` plus `tool` role messages; harness reminders —
user-role lines wrapped in `<system-reminder>` — encode as user text;
output media ride
a synthetic user message after the tool block because the tool role is
text-only), only `CallableByAgent` schemas reach the wire, pointer-based
generation params omit themselves when unset, and `optionalContent` keys
namespaced `completion.*` land verbatim as extra request fields.
Attachments — `file://`, `https://`, `data:` — are materialized here by
`infrastructure/service/wire` helpers: local files reopen under the
workspace root, per-modality byte caps apply, and a recorded `sha256` pin
must still match the resolved bytes or the part degrades to a text
placeholder.

The POST goes to `{endpoint}/chat/completions` with the resolved key.
In stream mode (`gw.StreamMode()`), `streamResponse` consumes SSE frames
with a per-chunk idle deadline — reasoning models think for minutes, so
only first-byte and between-chunk deadlines exist, never a total timeout.
Deltas and reasoning chunks become `TurnEvent`s as they arrive;
`tool_calls` fragments merge by index (capped — the index is
provider-controlled); the terminal `finish_reason`/`[DONE]` is the only
commit point, so EOF without one is a 502 "upstream stream truncated,"
not half a message. `commitStream` appends exactly one assistant message
and the usage onto `conv`, then emits tool-call and finished events.
Non-stream mode emits the synthetic delta+finished pair the port promises
so both modes consume uniformly.

Every failure is `apperror`: upstream statuses pass through
`wire.StatusError` with a frontend-safe `Message` and the raw body in
`Cause`; an unreachable host is 502; a dead stream is 502; ctx death is
always 408 — "a cancel landing mid-body-read" can surface as an upstream
error inside the adapter, so `runTurn` re-normalizes on `ctx.Err()`
before the status can misroute.

### 6. Events flow back; history lands

Events travel `adapter → onEvent → turnPump.Handle → tea.Program.Send →
turnEventMsg → applyEvent`, which folds them into the live region: deltas
accumulate markdown, reasoning text stays in arrival order in the
transcript, tool calls and output render as activity, and `Finished`
seals the block with a usage line. `finishTurn`
flushes the live block to scrollback and drains the input queue.

The product exposes reasoning and tool activity received from providers as
transcript data. The system prompt does not ask the model to suppress that
data. The rule that a coding agent must not invent an unrequested
data-hiding boundary lives in the builtin `coding-workflow` skill — guidance
for the assistant implementing this product, not a restriction on the
product's event stream.

On disk the whole time: `data/conversations/<id>/` holds `meta.json`,
`active.jsonl` (the live tail), and numbered sealed segments. Messages,
their patches, the pieces of a reply while it streams, and background
finishes share one append-only line stream (ADR-0031); line writes are
fsynced, while whole-file replacement goes through tmp+fsync+rename. At
boot, before death-settle or input drain, a stream without its end becomes
an interrupted reply, or failed output on the exact tool call it
recorded. A truncated final line
on read is treated as a crash signature and dropped; interior corruption
fails closed. `Compact` seals a prefix into the next numbered segment;
`RewriteFrom` truncates `active.jsonl` or repromotes a sealed era when
the edit target predates it. Details live in
[persistence.md](./persistence.md).

### 7. Agent sessions: held runs, follows, and the reaper

An agent room's turns ride the same path to `job.Send`, then branch to
`runAgentTurn` (`application/job/agent.go`) and the `AgentRuntime` port —
implemented over ACP in `infrastructure/service/agent/`, one child
process per agent, one live session per room. `runAgentTurn` serializes
the runtime's callbacks and records every transcript event the same way
(ADR-0031) — text, media, plan entries, tool activity, and resolved
approval, elicitation, or steer parts — while still leaving every
`Conversation` mutation to the turn owner under ADR-0008. What makes the
agent path its own lifecycle is that the session outlives the turn: the agent keeps
working between prompts — background tasks it launched finish and wake
it — and those wakes arrive as `session/update` notifications with no
prompt in flight.

Restoration has a sharper boundary. When a replacement process opens the
room's stored agent session, ACP v1 `session/load` streams the retained
history as `session/update` notifications before its response. Those
frames are synchronization noise, not new work: the room's own transcript
is authoritative. The runtime therefore drops agent activity whose wire
position predates the session-open response, while control updates that
describe the live session surface (commands, config, modes) still apply
in wire order. Some agents answer first and replay after that, or go on
replaying, and nothing on the wire marks the end. So history that keeps
arriving after the response is dropped too, until the agent has sent none
for 200 ms, and the prompt that opened the session waits for that, 30
seconds at most. Only agent activity after that boundary may open a held
run. A v1 `session/resume` is different: it reattaches without history
replay, so activity it synchronizes before answering remains live session
state and is not dropped.

Post-boundary wakes are held rather than dropped
(`infrastructure/service/agent/follow.go`). Content updates arriving
while no turn is claimed open a **held run**: decoded updates buffered
in order, capped at 2000 per run and 16 runs per session. A run closes
on the adapter's own terminator — Claude Code marks it with a
`_meta._claude/origin` usage update — or, for adapters without the
marker, after 60 seconds of quiet with no tool call still pending. Each
opening fires `OnAgentRun` once; `ConversationApp.OnAgentRun` answers
with one `AgentFollow` job (`application/job/follow.go`) posted through
the ordinary room queue, so the follow waits behind whatever the room is
running and claims the **oldest** held run when it executes — runs held
before it ran all get their turns, in order. `runAgentTurnMode` runs the
same turn path with `follow=true`: the runtime's `Follow` attaches to
the held run, replays the buffer then streams live updates through the
same sink Prompt builds, and appends the assistant message itself. The
follow skips every input-only step — no user line, no steering, no
contact or always-ask context, no model pick to normalize or retry —
and records origin `agent`, which like `completion` and `continue` does
not reset the machine-turn budget, carries no durable input, stays
visible to notify and channel mirroring, and answers elicitations the
same way a prompted turn does. A `Prompt` that claims the session while
runs are held drains them all into its own sink first — the agent
merges an in-flight notification into the prompt's run anyway.

A permission or elicitation request that arrives while a run is held —
and no turn is claimed — waits for a sink to attach, up to two minutes,
then routes to whoever claims the run: the Follow's approver, or the
absorbing Prompt's. Unanswered at the deadline it cancels, exactly as it
would have with no run held.

The turn leaves no trace when there is nothing to follow: `Follow`
returns nil having appended nothing, the job hands the room's previous
outcome triple back (the `running` word `startOutcome` stored is
restored), skips the settle, and publishes no `TurnFact` — no listener
announces a turn that did not happen. The websocket hub's in-memory live
journal still opens and closes around the attempt, the same as any
job-opened turn; that replay buffer is separate from the history.

`ReapIdle` reads the same state before stopping a process. Per session
the runtime tracks the agent-launched background tasks it has seen — a
set of task ids, deduplicated across repeated updates, retiring
oldest-first on each task-notification terminator — plus the last
background activity. A process stays alive while any session has open
tasks within a six-hour ceiling, **or** while any session holds runs
nobody has claimed: held updates never touch the session's last-use
stamp, so without the second rule a room busy past the idle timeout
would lose its buffered run to the reaper. The stated limit: a process
that dies — crash, restart, shutdown — loses its pending notifications
with it; there is no replay, and the room simply never sees that run.

## Decisions worth their rationale

**Aggregates reference by id, never by object.** `Conversation` stores
`providerId` and `modelID` strings; resolving them to a `Provider` happens
through the provider repository at turn time (`aggregate/conversation.go`).
Two wins: conversation records carry no credentials — you can read or
ship a history file without leaking an apiKey — and a provider edit
propagates to every room that names it. The mirror-image rule is that
`Provider` owns style, endpoint, key, and catalog (`aggregate/provider.go`)
because "a provider may translate paradigms internally" — OpenRouter
accepts completion-style requests and routes them to messages-style
backends — so the same model id is legitimately spoken through different
styles depending on the provider. Style on `Provider`, not `Model`, is what
makes that true.

**Secrets are references.** Persisted apiKeys are `"env:NAME"` or
`"secret:<key>"` (`valueobject/keyref.go`); `repoprovider.Load` is the
single point of dereference. Literal keys are vaulted under the canonical
name `provider/<id>/api_key` by `ProviderApp.Upsert`, which sequences vault
write → record save → stale-ref cleanup so a dangling ref can't brick a
provider. Reads answer `ProviderInfo` — `KeyRef`, `KeySet`, `Broken`, and
`Credential`, the decoded sign-in kind/state/account — which is why
`toInfo` reads through `Inspect`, the management-plane hydration that
resolves the stored value only far enough to classify the credential and
never attaches material to the provider aggregate. An unset env
var fails the load rather than resolving to `""`, because a silent empty
key becomes a misleading upstream 401.

**One error contract.** `infrastructure/error` defines `IAppError`:
`StatusCode()` for routing, `Message` for the frontend, `Cause` for
internal diagnostics, plus the capture-site `Caller`. The taxonomy is the
routing table — 413 compact, 429 fallback, 401/403 dead credential —
and adapters uphold it mechanically (`statusHint` even derives a status
from mid-stream error envelopes, which carry no HTTP status). Honesty
demands noting what consumes it *today*: the turn loop acts on 413
(compact-and-retry once, `turn.go`), the broker uses 429 for a full
mailbox and 410 for a dead room, and everything else surfaces its public
message. The contract is built for a multi-provider application that can
mark credentials dead or fall over to another provider; the current engine
binds one provider per turn, so 429s and 401s reach the operator rather than
a fallback path that does not yet exist.

**Tool output is untrusted evidence.** `ToolCall.SetOutput` retains raw text
and fixes latency. Provider getters apply the domain's context budget,
neutralize embedded delimiter strings, and wrap the chosen view in an
`<untrusted_tool>` envelope (`entity/toolcall.go`). Hydration restores raw
text and latency; the envelope is derived at provider replay, not stored.

**Unset is not zero.** Generation params are pointers; `enum.Effort`
carries an `IsUnset()` sentinel. "Absent" means "don't send," so provider
defaults apply per model — a codebase-level acknowledgment that parameter
support differs per provider and inventing a zero would send a wrong one.

**Fail-closed vs. fail-open is deliberate.** `ToolSchema.CallableBy*`
refuses on disabled or unknown permission — a schema you can't classify
never reaches the wire. `Model.Accepts*` returns true on an empty modality
list — an undeclared catalog defers to the provider as final validator.
The asymmetry is the point: permission is our rule to enforce, capability
is theirs.

**Usage counts uncached input.** `Usage.inputTokens` excludes cache hits;
`NewUsage` takes disjoint counters while `NewUsageFromTotal` splits an
inclusive total. Mapping an inclusive total into `inputTokens`
double-counts, which is why the rule lives on the value object
(`valueobject/usage.go`) instead of in each adapter's decoder.

**A room is a single-writer cell.** The worker-per-conversation model is
what lets `Send.Execute` read-mutate-save without locks on the aggregate:
serialization is structural. The interesting consequences — preemption
semantics, the persistence receipt, 410-on-delete — all fall out of that
one choice.

**The system prompt is code.** The API room commits the embedded template
and its standing context once, and rebuilds that head after compaction.
The workspace section names the directory and its OS: the local build's
`runtime.GOOS` or the OS learned by the SSH driver. Changes to the workspace
section and turn origin reach the model as reminders, preserving the cached
prompt prefix. ACP sessions get the local OS in their standing instructions.

## Composition root specifics

`main` strips leading argv noise first — people retype the binary name or
a `go run` source path as an argument, and `go run ./cmd/nusashell`
substitutes a temp binary for argv[0], so the invoked name is matched
rather than assumed. Then it routes admin verbs — `onboard`, `provider`,
`agent`, `config`, `conversation repair`, `serve install|…`, `uninstall`,
`version` — to `delivery/cli/admin` handlers and exits with their code.
Those handlers use `LoadBoot(false)` for config, the secret store, and the
provider app, and nothing conversation-shaped. Anything else, including no
argument at all, runs `serve`.

`serve` boots strict, generates a missing config once via
`application/setup.EnsureConfig`, and `compose` (`cmd/nusashell/wire.go`)
wires: `repoprovider` + `reposecret` (sqlite, `0600`, busy-timeout so a
one-shot `provider add` retries behind a running server),
`repoconversation`, `repolog` (JSONL with line-count rotation into
compressed archives; diagnostic bodies are always omitted so conversation
content is not duplicated), the `services` map (all four `enum.Style`
values sharing one `coretext.Options`), the tools (`read_file`,
`write_file`, `apply_patch`, `read_media`, `exec`, `exec_session`,
`write_stdin`, `stop_session`, `skills`, `read_skill`, `web_search`, `web_fetch`,
`web_search_media`, `web_search_products`, `web_search_places`, plus the
harness-side `workspace` record), `repoagent` and the
ACP `serviceagent.Runtime`, then `appconversation.New(…, WithAgents(…))`
and `appagent.New`. The owner's home is the local driver's `FallbackRoot`:
a room with no bound workspace runs its tools there, and the injected
`workspace` context record cites it. File tools are `os.Root`-confined
inside whatever folder a call resolves to — the workspace for a relative
path, the path's own folder for an absolute one; `exec` is intentionally
unsandboxed, gated instead by its
`ToolPermissionAgent` schema, which the application turn checks before
`Execute` runs.

Config resolves as an exported `CONFIG_PATH`, then the user file at
`~/.config/nusashell/config.json` when this process is the installed
binary, then a `.env` in cwd for a source build, then `default` struct
tags. On shutdown the hub drains sockets and lands terminal frames, the
HTTP server stops, the conversation app shuts down (reject posts,
terminate every worker, stop agent processes), and the boot resources —
including the sqlite secret store — close last.

## Working in this codebase

Two cultural rules from the root `AGENTS.md` shape every diff. The
breaking-changes policy is absolute: the current code is the single
source of truth, so refactors break old contracts cleanly rather than
growing shims, compat paths, or versioned APIs — tests validate intended
behavior, not history. The method-boundary rule is subtler: keep one
coherent flow in its calling method even when long, and extract only for
reuse, a DI seam, a separately testable invariant, or a named phase —
never for length alone. Both rules exist to keep a turn readable as one
flow; this document is the map, but the `AGENTS.md` chain (root →
`application/` → `infrastructure/` → `domain` / `service` /
`repository`) carries the constitution.

The read-only verification loop:

```sh
make check
```
