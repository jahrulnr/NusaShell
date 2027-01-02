# WebUI API contract

**Status: phases 1–4 implemented; the Swagger UI (phase 5) remains
proposed.** The HTTP surface — all `GET` routes, the mutations
(`PATCH`/`PUT`/`DELETE`/`POST`), the `Host`/`Origin` security envelope,
and problem+json error mapping — is wired in
`infrastructure/delivery/http`, and the WebSocket surface — upgrade
validation, `turn.send`/`turn.edit`/`turn.resume` turns, `turn.cancel`/`turn.watch`
turn control, bounded journals with replay, and the full stream/terminal
lifecycle — is wired in `infrastructure/delivery/websocket`; both are
served by `nusashell serve` (loopback `127.0.0.1` only). This document,
the OpenAPI specification in [`openapi.yaml`](./openapi.yaml), and the
WebSocket spec describe the interface the delivery layer must satisfy;
where the current engine cannot yet supply a behavior, the
[implementation
work](#implementation-work-required) section says so explicitly.

## What this is

A single-seat, single-machine web UI for the conversation engine — one
intended user on the loopback host. (Anything on the host can reach the
socket; see [trust model](#deployment-and-trust-model).) The
engine already exposes everything a UI needs through the application
layer — `application/conversation` for turns and room lifecycle,
`application/provider` for provider management, `application/setting` for
the JSON config — so the WebUI is a transport, not a product change. The
contract has two halves:

- **HTTP** (Gin, OpenAPI-described): resource reads and management
  writes — conversations, messages, providers, settings, tools, health.
- **One multiplexed WebSocket**: the live channel — streaming turn
  events and the commands that drive turns (send, edit, cancel,
  reattach). There is deliberately **no client-facing SSE**: provider
  streaming stays inside `infrastructure/service` adapters, and turn
  progress reaches the browser only as WS frames. One socket carries
  every conversation's events; events are attributed by
  `conversationId`/`turnId`.

## Scope and non-goals

**In scope** — one intended user on the loopback host:

- Conversation list/detail/history reads, rename, delete, on-demand
  compaction.
- Sending and editing messages, canceling turns, reattaching to a turn
  after a reconnect — all over the one WebSocket.
- Provider management: list, inspect, upsert, delete —
  with write-only credential handling.
- Settings read and leaf-level write through `application/setting`.
- Tool catalog read.
- A locally-served Swagger UI rendering `openapi.yaml`.

**Out of scope, explicitly:**

- **Multi-user, remote access, or any listen address other than
  `127.0.0.1`.** There is no remotely-configurable listen address and no
  authentication or token layer in this contract — see
  [trust model](#deployment-and-trust-model). If remote access is ever
  wanted, that is a new contract, not a flag on this one.
- **Client-facing SSE.** Not offered, ever, on this transport.
- **Browser-supplied paths as attachments.** No `file://` and no `data:`
  URIs cross the API as attachments — a browser that could hand the engine
  a local file path would turn every local process into a file
  exfiltration path. Files are uploaded first (`POST /api/uploads`) and
  `turn.send` names the server-held upload ids.
- **Tool approval prompts, settings-change events, and room-wide
  broadcast events.** Not in the initial frame set.
- **API versioning.** Per the root breaking-changes policy there is one
  contract at a time — no `/v1` path segments, no shims, no deprecated
  fields. Breaking changes land as contract revisions of these
  documents.

**Server-owned hidden field — provider `optionalContent`.** The API
never serializes `optionalContent` in either direction — the transport
does not expose or accept it, full stop. But `PUT /api/providers/{id}`
is a full replace of the *readable* document, and a plain replace would
destroy each stored model's hidden provider params (e.g. a
`gemini.thinking_budget` written by the CLI). The contract therefore
requires the application layer to **preserve** it: on upsert, each model
in the replacement catalog that shares an `id` with a stored model keeps
that stored model's `optionalContent`; a model dropped from the catalog
loses it with the record. `application/provider.Upsert` implements this:
it reads the stored snapshot under its mutex and carries matching
models' hidden field forward — application-layer work, not a transport
merge (the wire never carries the field), serialized against the stored
record because provider writes do not pass through a room worker.
Exposing the field on the API remains future work.

## Deployment and trust model

- The server binds `server.bind` (default `127.0.0.1`) on `server.port`
  (default `10994`, changeable in Settings; applies after restart).
  `--port` remains a one-process CLI override.
- `server.hosts` is the list of hostname/IP aliases accepted in `Host`
  and `Origin` headers; defaults are `127.0.0.1` and `localhost`.
  Entries omit the port, which is taken from `server.port`. A host that is
  not a loopback name is a reverse proxy's public name; for those the bare
  host (no port) and an `https://` origin are also accepted.
- **Login.** `server.auth` decides whether requests need a session:
  `auto` (default) when the server is reachable beyond this machine — a
  non-loopback `server.bind`, or a non-loopback name in `server.hosts` —
  `on` always, `off` never (refused at startup on a reachable server).
  With a login required, every `/api` route except `/api/health` and
  `/api/auth/*` needs the `nusashell_session` cookie (HttpOnly,
  `SameSite=Strict`; `401 unauthenticated` without it), and every unsafe
  method also needs the session's token in `X-CSRF-Token`
  (`403 csrf`). The page itself and its assets are always served so the
  login screen can load. On loopback without a login the trust boundary
  is the machine: any local process can reach the socket, and the checks
  below are what keep *other websites* out:

  - **`Host` validation.** Every request must carry a `Host` header
    matching one configured `server.hosts` entry with the configured
    port (for example, `localhost:10994`). Anything else is rejected
    `403`.
  - **`Origin` on unsafe HTTP.** `POST`, `PUT`, `PATCH`, `DELETE`
    requests must carry an `Origin` header matching the same configured
    host and port, such as `http://localhost:10994`. Missing or
    mismatched origins are rejected `403`. Non-browser callers (curl,
    scripts) must supply `Origin` explicitly; there is no "CLI
    exemption" path.
  - **`Origin` on the WebSocket handshake.** The upgrade request must
    carry an `Origin` matching one configured host and port; a missing
    or foreign origin is rejected before the socket opens. This is the
    standard WebSocket CSRF defense — browsers send `Origin` on every
    WS handshake.
  - **Safe methods** (`GET`, `HEAD`) do not require `Origin` — they are
    reads, and the responses are ordinary JSON that a cross-origin page
    could not read anyway under CORS rules (the server sends no CORS
    allow-headers).

  These checks are implementation work — Gin middleware — and are not
  optional plumbing; they are the security model.

- **Not found.** A `GET`/`HEAD` that did not match a route or asset is
  answered with the app shell and `404` when it asked for HTML (`Accept:
  text/html`) — a browser opening an address — so the app renders its own
  not-found view instead of a problem+json body a browser shows as a dead
  page. A path-style thread link (`/c/<id>`) is taken over on boot and
  rewritten to `/#/c/<id>`, so a shared address still opens its thread.
  `/api` paths, missing assets (`/components/…`, `/vendor/…`), and
  requests that did not ask for HTML keep the `404` problem+json.
  An `/api` path that matched no mounted route is `route_not_mounted`.
  A resource that is missing on a route that is mounted stays
  `not_found`. The words in `detail` are not that distinction.

- Swagger UI is served by the same server on loopback only, alongside
  the JSON/YAML form of the spec. It documents the HTTP surface; it does
  **not** define WebSocket frames — [`websocket.md`](./websocket.md) is
  normative for those.

## Projection rules — what the server never serializes

Every response body is a sanitized projection. The guarantee is scoped
honestly: it covers **server-held fields**, not message text. The
following never leave the server on any endpoint or frame:

- **API key material and raw key references.** Provider responses expose a `credential` object: `kind` (`none` | `api_key` | `oauth` | `cloud_identity`), `state` (`unset` | `api_key_set` | `signed_in` | `needs_sign_in` | `broken`), `source` (`env` | `vaulted` for api keys; `adc` | `service_account` for cloud identities), and `account` (`email`, `name`, oauth only). They never expose the stored `apiKey`, the raw `"env:NAME"` or `"secret:<key>"` reference, a service-account JSON document, or any token. `apiKey` is write-only; `credential` on the write document carries a cloud identity (`{source, serviceAccount}`) and conflicts with a present `apiKey`.
- **Internal error causes.** `apperror.Cause` (upstream bodies, stack
  details) stays server-side; the wire sees `code` + `detail` only.
- **Provider `optionalContent`.** Adapter-namespaced replay artifacts
  (`gemini.thought_signature`, `deepseek.reasoning_content`, …) are
  internal state — omitted from message and model read projections and
  not accepted on write. On provider `PUT` the application preserves it
  per surviving model `id` — see the
  [hidden-field rule](#scope-and-non-goals).
- **Normalized message parts.** Assistant history exposes ordered
  `parts`: answer text, raw or summarized reasoning text, and tool-call
  positions. A `media` part carries one stored attachment — the
  `mediaType`/`modality`/`uri`/`name` projection described below —
  serialized into `text` as JSON; a chat model that declares audio
  output answers with an `audio/*` media part beside its text. Live
  reasoning crosses in order as `turn.reasoning` chunks.
  Provider replay artifacts in `optionalContent` remain internal.
- **Who answered, and how fast.** An assistant message carries `author`
  — `{agentId, providerId, modelId}`, each omitted when empty — naming
  the runtime that wrote it: an agent's id or a provider's id, and the
  model it ran on. The reply that closed a completed turn also carries
  `turnStats` — `{durationMs, outputTokens, modelMs?}`: the whole
  turn's wall time, tool calls and waits included; the tokens the model
  generated, reasoning and tool arguments included; and the time the
  model had the work. A turn's speed is `outputTokens / modelMs`, the same
  for both runtimes: a provider turn sums its requests, an agent turn is
  its wall time less tool runs and questions to the owner. The wait for the
  first token stays in, because hidden reasoning happens there. The count
  is the reported one; it is estimated from the streamed text (bytes/4)
  when the runtime reported none, or when an agent reported clearly less
  than it streamed. `modelMs` is absent when not measured. Both keys are
  absent on every other message, on failed or interrupted turns, and on
  replies stored before the fields existed; a reply stored by 0.2.1 or
  earlier answers its duration with `outputTokens` 0.
- **A steer's two identities, and whether a line was a steer.** A user message a
  client request submitted carries `inputId` — a `turn.steer`'s requestId, or
  the durable acceptance id an ordinary send carries (ADR-0006) — at the
  message's top level. That is the **submission**: the id every ack, recall, and
  receipt snapshot correlates by. It is **not** a join key and **not** a claim
  that the line was steered. `steer: true` is that claim, written only on a line
  a running turn folded from its steering mailbox, so a client never infers it
  from `inputId`.
  The join between a folded input and history is the stored line's **message
  id**: the assistant message's `steer` part carries it as `steerInput`, and the
  journaled `turn.steer` frame carries it as `recordId`, so one submission
  renders once — the stored line, at the fold position — live and after a
  reload. A `steer` part with no `steerInput` names no line (it was written
  before the key existed, or its fold persisted none): a client draws it as its
  own steering bubble unless the history it holds already draws a steered line
  of identical text, so those words are never lost and never drawn twice.
  Both ids are owner-side bookkeeping only: provider replay and agent prompts
  see the message content alone. A steered line that is not the owner's
  also carries its `userType` and sender record on the journaled `turn.steer`
  frame — same fields as the stored line;
  normative in [`websocket.md`](./websocket.md) (`turn.steer` fold frame).
- **Who sent a line.** Every user-role message the owner
  did not write names its sender in a record beside `content`, and `content`
  stays the sender's words alone. `userType` says which record to read:
  `relay` with `relay` (another thread) or `handoff` (a fusion lead's brief,
  with the lead's `id`, `label`, and `title`), `event` with `event` (a system
  event), and `dispatch` with `dispatch` (a prompt an automation or the project
  board sent: `source`, and when known `id`, `name`, `ref`, `projectId`, and
  `by`, who assigned the ticket). None of them is editable. A linked chat's
  message keeps its `chat` record. A message's `editable` field says whether
  `turn.edit` accepts it as its target — true only for text the owner typed in
  this thread, absent on these lines and on a linked chat's message. The head
  a model reads above such a line is built from the record at request time.
  When the record names nobody, a client shows the kind of sender
  ("Automation", "Board", "Another thread") and never an owner message. For
  agents, `conversation_read` answers `userType` and
  `from` on each user message: one line that names the sender, `owner` for the
  owner's own. The thread export (JSONL) carries `from` and the records.
  { #who-sent-a-line }
- **A reply the assistant chose not to send.** An assistant message carries
  `noReply: true` when its turn answered a linked chat with a reserved word
  alone (`NO_REPLY`, or `HEARTBEAT_OK`), or answered a system event with
  `NO_REPLY`. The key is absent otherwise; a web turn that says the word is an
  ordinary message without it. The message's last text part is then that word,
  and the chat never received it: a client draws a "no reply" marker in its
  place, and offers no copy or rating for it (rating it is `409`). When the
  message also holds a `media` part, the file did go out, so the client only
  hides the word. The marker needs no frame of its own: it arrives with the
  history read after `turn.completed`.
- **Whether a live turn takes steering.** `turn.opened` and the active
  resync snapshot carry `steerable` as `true` or `false`, and `false` is
  written, never omitted. Absent means unknown: the client queues the
  draft and does not call `turn.steer`. A submission the server does not
  accept is queued by the client, once. An accepted steer the turn never
  consumes becomes the next turn. Draft return is only an explicit recall.
  Frames and error codes are normative in [`websocket.md`](./websocket.md).
- **Attachment references, not bytes.** Message and tool-output
  attachments project `mediaType`, `modality`, `uri`, and optional
  `name` — the stored reference (including `file://` local paths)
  serializes to the loopback owner by design, and a stored name can
  carry path-shaped data, so clients render both as escaped text.
  Attachment bytes are never served over the API, and the `sha256`
  content pin stays internal. An assistant message that went out to a
  linked chat also carries `sentFiles` (the files sent with it, same
  shape), `receipt` (`"delivered"` or `"read"` once the chat confirms;
  WhatsApp only), and `deliveryFailures` (`{channel, chat?, reason}` —
  the chats that refused this reply, recorded on the reply itself, so a
  client draws a refusal line from the record instead of inferring
  delivery from the absence of a receipt). Changes arrive as a
  `resource.changed` socket notice.
- **What intentionally crosses: tool I/O.** This is a single-user
  loopback UI for its owner — tool `input` (exact argument string) and
  `output` (live chunks over WS; plain result text over HTTP) are part of
  the contract. Each `toolCalls[]` entry carries `type`: `origin` for a
  model-issued call, `delegated` for a call an external ACP
  agent ran inside its own turn — its `name` is the tool name the agent
  reported, else the ACP kind, and its `description` carries the agent's
  own title when that names the action rather than the kind — and `keys`
  for the `acp.subagent` family when the call is a Devin subagent run or one
  of its members ([ACP subagent](#acp-subagent)). Other `optionalContent`
  stays internal.
  Each entry also carries `description`: what the call does, as one
  bounded line with its verb (at most 120 runes, control characters and
  extra space collapsed, `…` when cut). It is the server's projection of the
  stored call — derived on read, never stored, never replayed, never read
  by execution — so it is not a second copy of `input`: an `exec` reads as
  its `description` argument when the model wrote one, else its command's
  first line with any `VAR=value` prefix stripped; a file tool reads as
  its path; search/web tools as their pattern or URL; an agent's delegated
  call as its title when that names the action rather than the kind, else
  the salient argument. A line that looks like it carries a credential,
  and a call with nothing safe to say, read as the tool's `name`.
  The provider still receives the
  stored untrusted-evidence envelope; its delimiter and latency tag are
  not sent to the UI.
  They are untrusted data — can contain paths, commands, secrets — and
  must render as escaped text, never markup. Any loopback process can
  reach the API; SOP/Host checks guard browsers, they are not OS-user
  auth.
- **Server internals.** No config file location, no `storage.dir`, no
  app metadata (see [settings](#settings-semantics)).

What the contract **cannot** guarantee — and does not promise: text
fields are untrusted data. `Message.content`, `turn.delta` text, tool
catalog `description`/`parameters`, and similar fields are produced by
the model, the user, or tool execution and can contain arbitrary
strings — credentials, paths, anything. The guarantee above is about
fields the server *holds*; it is not a content filter. Clients must
render every text field as escaped, sanitized content, never as markup.

## HTTP surface

Full schemas, typed errors, and examples live in
[`openapi.yaml`](./openapi.yaml). Summary:

| Method & path | Purpose |
|---|---|
| `GET /api/health` | Liveness — `200 {"status":"ok"}`. |
| `POST /api/system/stop` | Begins the server's shutdown sequence and answers `202 {"stopping":true}` while it drains — the graceful stop `nusashell serve stop` prefers over the service manager's kill. |
| `GET /api/auth/status` | `{ required, authenticated, csrfToken?, hasPassword? }` — whether a login is needed, the CSRF token of the session the cookie names, and (for a signed-in caller) whether an owner password is set. |
| `POST /api/auth/login` | Body `{password}`; sets the session cookie and answers `{ required, authenticated, csrfToken }`. Wrong password `401 unauthenticated`; five failures per client per 15 minutes `429 too_many_attempts`. |
| `POST /api/auth/logout` | Ends the session and clears the cookie; `204`. |
| `POST /api/owner/password` | Body `{current, new}`: sets the owner password. Behind the session and CSRF check like any other route; `current` must match the password set now (`403 wrong_password`, counted with failed logins, `429 too_many_attempts` after five) and is ignored while none is set; a new one outside 4 characters to 72 bytes is `400`. Every session ends; when logins are required the caller gets a new session cookie and answers `{ required, authenticated, csrfToken, hasPassword }`. |
| `GET /api/agents` · `GET /api/agents/{id}` | Agent projections: `id`, `name`, `command`, `args`, `env` (`[{name, ref}]`, never values), `policy`. |
| `GET /api/usage` | Cached subscription-plan usage readings for every configured agent and provider — `{ "readings": [{ kind, id, name, provider, plan, primary, secondary, others, balance, spend, readAt, error, stale }] }`. `kind` is `agent` for an ACP agent or `provider` for an API provider. Each window is `{ label, usedPercent, windowMinutes, resetsAt }`; `primary` is the short/headline window or bucket and `secondary` the long one, either may be `null`, `others` is an array of additional windows, and `windowMinutes`/`resetsAt`/`readAt` are `null` when unknown. A failed read keeps the last successful windows and `readAt` and sets `error`; `stale` marks that state. A subject with no usage meter is listed with its brand in `provider`, no windows, `readAt` `null`, and an empty `error`. A billing-based key reports `balance` instead of windows: `balance` is `{amount, currency, asOf, tone}`, where `amount` is a decimal string in `currency` (for example `"4.21"` and `"USD"`), and `tone` is `neutral`, `warn`, or `bad` from the provider's warn and bad levels. `spend` is `{today, month, currency}`, decimal strings, present for OpenRouter. Both are omitted when there is no such figure. A key with a limit reports a `Key limit` window as its ring. The web never computes a tone or a percentage from `balance` or `spend`. Claude and Codex agents report their own usage over ACP (`quota/status`) without a prompt, and NusaShell never reads their sign-in files. A Devin agent reports its daily quota as `primary` and its weekly quota as `secondary`; a Devin plan without those windows has no usage meter. When Cursor refuses its stored sign-in, NusaShell runs the configured Cursor command with `models` once, which makes the Cursor CLI renew it without a prompt, and reads again; a sign-in the CLI cannot renew keeps the expired error. Cursor is recognized when the command is `cursor-agent`, or when that command resolves to `cursor-agent`. A subject is read at server start, after a turn, on a refresh, and about a minute after one of its windows resets. |
| `GET /api/usage/provider/{id}/icon` | Favicon bytes for a provider endpoint host whose brand is otherwise unmapped — sniffed `png`, `ico`, `gif`, `jpeg`, `webp`, or `svg`; `Cache-Control: private, max-age=86400`, `X-Content-Type-Options: nosniff`, and SVG adds a sandboxing CSP. A provider whose site has no acceptable image, or cannot be read, answers `204` with no body, and that miss is cached for an hour; an unknown provider is `404`. |
| `POST /api/usage/{kind}/{id}/refresh` | Forces one usage read and answers the same reading object. An unknown kind is `400`; an unknown subject is `404`; a subject with no usage meter answers its empty reading (its brand, no windows, no error) with `200`. A provider that is limiting usage checks answers `429` (`upstream_error`); until its wait is over — `Retry-After`, and at least five minutes, doubling to an hour while it keeps answering `429` — every refresh answers `429` again without calling the provider, and the cached reading keeps its last windows with `error` set. After a turn a subject is read at most once every five minutes. |
| `PUT /api/agents/{id}` · `DELETE /api/agents/{id}` | Full-replace upsert (body `{name, command, args, env, policy, autoStart, defaults}`; an env value that is a stored ref is kept, anything else is vaulted) and removal. `defaults` is an ordered array of `{id,value}` entries. Session-option ids are checked against the options the agent offers; the reserved `model` id is the agent default model and is checked against its model catalog. |
| `GET /api/agents/detect` · `POST /api/agents/import` | Known agent CLIs found on `PATH`, and registering the ones not configured yet. |
| `GET /api/agents/catalog` | The curated harnesses NusaShell can install on this host, `{hostPlatform, data:[{id, label, installCommand, command, install, login, acpArgs, freeLabel, quotaNote, termsNote, docsUrl, verifiedAt}]}`. `hostPlatform` is the platform of the machine running the server, the install target: `darwin`, `linux`, or `windows` (any other Go OS reports `linux`). `installCommand` is the vendor's own command for that platform, a bash line or PowerShell; it is exactly what `POST …/install` runs, and empty when there is none. `command` is the detected executable, empty while the agent is not installed. `install` is `{state, progress, elapsedSeconds, message, output}`: `state` is `idle`, `installing`, or `failed`; `progress` is the installer's own percentage or `null`; `message` and `output` (the end of what the installer printed) explain a failure. The state lives in memory, and a server restart clears it. An entry joins only after its install, sign-in, and ACP invocation are checked against the vendor (`verifiedAt` is that check's date). |
| `POST /api/agents/catalog/{id}/install` · `DELETE /api/agents/catalog/{id}/install` | Installs one catalog agent on the machine running the server, as the user that runs it. `POST` takes no body and never carries a command: the server runs the catalog's `installCommand`. It answers `202` with the `install` object at once; read the catalog for progress. A second `POST` while it runs answers the same run. An installed agent is `409` `agent_installed`, a platform without a command `409` `agent_install_unavailable`, an unknown id `404`. The run is stopped after an hour. `DELETE` stops a running install, or clears a failed one, and answers `200` with the `install` object. |
| `POST /api/hello` | Asks one connected model or agent for its first words — proof that it answers, which a model list is not (some providers list models without checking the key). Body `{providerId, modelId, language}` or `{agentId, modelId, language}`: exactly one of `providerId` and `agentId`; `modelId` is required with a provider and optional with an agent, whose own default runs then. `language` is an optional BCP 47 tag for the greeting (`id-ID`); an absent or malformed one means `en`. `200 {reply, latencyMs}`: `reply` is plain text of at most 280 characters. A body naming both, neither, or a provider without a model is `400`; an unknown provider or agent `404`; an empty answer `502`. An answer cut at the output limit or withheld by a content filter is `502`. A provider or agent failure is the usual problem document with its own message. The server gives up after 90 s with `504`, and an abandoned request cancels the call. It makes one billed model call (recorded in telemetry as `hello`) and stores no conversation. |
| `POST /api/agents/probe` | Proves an agent definition — body either `{id}`, a stored agent the server resolves with its vaulted values, or a candidate `{command, args, env}`, the same fields `PUT` stores; exactly one of the two forms per request. A stored-agent probe starts its own disposable process; the agent's running process is not touched. One initialize-and-list attempt starts the agent, reads its answer, and closes it: nothing is saved and no process is left. Answers `{ok, authNeeded, authMethods, models, error, timedOut}` — `ok` only when initialize succeeded, no sign-in is needed, and at least one model is reported; `authNeeded` with `authMethods` is the "installed but not signed in" state; a failed launch, a failed session, or an empty model list fills `error` and still answers `200`. `authNeeded` is set when the agent reports `auth/status` `unauthenticated`, or — for an agent without that capability — when the session opens, it lists no model, and it advertises at least one sign-in method. The probe is bounded by the server — 90 s, the same budget the ACP client gives one initialize — so the request never outlives it: on expiry the answer is still `200` with `timedOut: true` and an `error` naming the deadline, the process it started is stopped, and nothing is saved. `id` together with any of `command`, `args`, or `env` is `400`; an empty `command` without `id` is `400`; an unknown `id` is `404`; no runtime is `503`. |
| `GET /api/agents/{id}/models` | The agent's stored model catalog (`ModelCatalog`). The route reads that record and does not start the agent. `status` is `known` or `unknown` and is always written. `known` carries `data` (empty means the stored list is empty; `current` marks the one the agent is on). Every `data[].id` is a model the agent accepts for a turn: a plain id, a group's base id (a row that carries `members`), or a split base whose bracket keys the agent declares as options ([Agent model ids](#agent-model-ids)). A row with `members` lists in `members` the advertised ids the group stands for, in advertised order, each `{id, options: [{id, value}]}`, where `options` are the member's bracket keys the agent does not declare as options. A `members[].id` is the only id this endpoint returns with `[`, and it is the value a turn sends when that member is chosen. `unknown` omits `data` and carries `default` (`by: agent`, `id` the stored current id or `""` when none was stored) plus `reason`. A missing catalog, or one that never reported a model list, stays `unknown`. An unknown agent is `404`; the catalog store being unavailable is `503`. Neither is `200` with `data: []`. |
| `GET /api/agents/{id}/options` | The agent's own session options before any room exists — `{ "data": […], "status", "source" }` in the same shape and `status`/`source` contract as a room's agent-options. Optional query `modelId`: when set, a throwaway session applies that model and the answer is that model's offered list with `source` `agent-default`; the stored catalog is skipped and not overwritten. Without `modelId`, the read is unchanged: `source` is `catalog` or `agent-default`, never `session`. An unknown model is `400`. The values are the agent's, and a thread's overrides are read from its own agent-options. Starts the agent on first use, which can take a while. |
| `GET /api/agents/{id}/sessions` · `POST /api/agents/{id}/sessions/import` | The sessions the agent keeps from work outside this install (a terminal, an editor, another client), and copying one into a new thread. `GET` answers `{supported, more, own, sessions:[{id, title, folder, updatedAt, conversationId}]}`, newest first. `supported` is `false` for an agent that cannot list its sessions or cannot hand one over, which is not the same as an empty list; `more` says the list was cut at 2,000; `own` counts the sessions left out because a thread here works in them; `updatedAt` is `null` when the agent names no time; `conversationId` is present when that session is a thread already. `POST` takes `{sessionId}` and answers `201` `{id, title, messageCount}`. Both start the agent in a process of their own and end it; nothing is prompted, and the original session is not changed. The thread is bound to the agent without the session's handle, so its first message opens a new session that gets the record as a recap and a history folder. Every message carries the session's last activity as its time, because agents name none per message, and the thread starts with a system event (`source` `import`) that says so. An imported session is `409` `agent_session_imported`, one without messages `422` `agent_session_empty`, one the agent no longer lists `404`, an agent that needs a sign-in `401`. |
| `POST /api/conversations/{id}/catch-up` | Adds to an agent thread what its agent did after the server died (`died`) or lost the connection (`transient`) in the middle of a turn. Body `{again?}`; answers `{state, messages, results, agentId?, sessionId?}`. The server reads the session's history from the agent in a process of its own, prompts nothing, and compares it with the end of the thread. `state` is `added`, `current` (nothing was missing), `unmatched` (the two do not line up, so nothing was added; the session can be imported as a thread), `unsupported` (the agent cannot hand a session over), or `""` (the last turn was not cut that way). `messages` and `results` count what this request added: whole messages below a system event (`source` `catch-up`), and results of calls the thread had as cut. Nothing stored before is changed or removed. The answer is kept as `interruption.caughtUp` and repeated until the next turn; `again: true` reads once more, for an agent that was still working. The thread's next message does the same look first, so a thread nobody opened catches up too. A working thread is `409` `conversation_busy`, an agent that cannot start or read the session `502`, one that needs a sign-in `401`; a failed look is not kept. |
| `GET /api/agents/{id}/status` | The agent's process without starting it: `state` (`stopped`, `running`, `error`), `pid`, `uptimeMs`, `lastError`, `authNeeded`, `canLogout`, `logs` (its latest 400 stderr lines, kept across restarts), `authMethods` (see Agents sign-in), and — while an `authenticate` call waits on the agent — `signInPrompt` `{url, message}`: the sign-in page the agent asked the owner to open (a URL elicitation), cleared when that call returns. |
| `GET /api/agents/{id}/update` · `POST /api/agents/{id}/update` | Whether the agent's installation has an update, and installing it. Both answer `{state, installedVersion, latestVersion, message, progress, elapsedSeconds}`; `state` is `checking`, `unknown`, `current`, `unchecked`, `available`, `waiting`, `updating`, `updated`, or `error`. The first `GET` starts a background check; a finished result stands for 10 seconds, then the next read checks again. `POST` takes no body and answers `202` when accepted: it waits without a time limit until no agent on that installation is working, stops their processes, installs, and reports `updated` only after reading the new version from disk. Messages sent meanwhile wait and start the new version. `progress` is the percentage the agent's own updater reports, 0–100, or `null` when it reports none; `elapsedSeconds` counts while `updating` and is 0 otherwise. An agent's own updater is stopped after 10 minutes without output, or after 1 hour; npm after 10 minutes. `409` codes: `agent_update_unavailable`, `agent_update_running`, `agent_signing_in`. Two kinds of installation can be updated, on Linux and macOS (macOS is untested on a real Mac). npm global installs of `@agentclientprotocol/claude-agent-acp` and `@agentclientprotocol/codex-acp` are compared with the npm registry. Cursor, Devin, OpenCode, and Antigravity installed with their own installer, and OpenCode installed with npm, update themselves: they are `unchecked` with an empty `latestVersion`, `POST` runs the CLI's own updater, and the result is `updated` when the version changed or `current` when it did not. Any other agent is `unknown`, with its installed version when its CLI is a known one. |
| `POST /api/agents/{id}/authenticate` · `POST /api/agents/{id}/logout` · `POST /api/agents/{id}/restart` | Sign the agent in with body `{methodId}` (starts it when needed; a `terminal` method is `400` — it runs through `sign-in`; it may take minutes while the agent runs its own sign-in flow). While it runs, a URL elicitation from the agent — the Codex device-code flow — becomes that agent's `signInPrompt` on `GET …/status` until the call returns, so a page or a phone can show the link and code. Sign it out and stop it (`400` when it does not support that), or stop its process so the next turn starts it again. Each answers `204`. A turn on an agent that needs a sign-in fails with `401 agent_credential`. |
| `GET /api/conversations/{id}/approvals` · `POST /api/conversations/{id}/approvals/{requestId}` | Open permission requests of the room's agent, and answering one with body `{optionId}` (`204`; `404` when nothing waits under that id). Answering with an `allow_always` option stores an approval rule. |
| `GET /api/conversations/{id}/approval-rules` · `DELETE /api/conversations/{id}/approval-rules/{ruleId}` | The room's "always allow" rules — `{ "data": [{ id, action, createdAt }] }`; the agent is not asked again for that kind of action — and forgetting one (`204`). |
| `GET /api/conversations/{id}/elicitations` · `POST /api/conversations/{id}/elicitations/{elicitationId}` | Open requests for input from the room's agent (`[{id, mode, message, schema, url, answerType, options, allowCustom, blocking, expiresAt}]`; `mode` is `form`, `url`, or `question`), and answering one with body `{action, content}`: `action` is `accept`, `decline`, or `cancel`; `content` (accept only) follows the mode — a form's values must match its schema (a missing required field, an unknown field, or a wrong type, length, range, pattern, or choice is `400` and the request stays open), while a `question` takes the canonical `{selected: [ids], custom?}` its `answerType` allows: `single_select` is exactly one option XOR one custom text, `multi_select` is one or more options with custom text only alongside them, and `free_text` is the custom text alone — a violation is `400` and the request stays open. `204`; `404` when nothing waits under that id; `409` when another answer already resolved it — whichever answer arrives first wins, and in a sidekick room the fusion lead can answer too (`sidekick_answer`). An open request carries a deadline — fifteen minutes — and one that runs out resolves itself as `cancel` marked `expired`, not as a refusal by the owner; a non-blocking question still unanswered when its turn ends withdraws the same way (`unanswered`); `expiresAt` is absent when a request has no deadline. A `question` request is what the harness-owned `ask_owner` tool produces in a provider room: `blocking: true` parks the turn on the answer under that deadline, outside the 240-second tool-call ceiling; `blocking: false` returns `{questionId, outcome: "pending"}` at once — a resolution that arrives while the turn runs is injected at the next safe hydration boundary, before ordinary steers, as a harness user line, and one that lands after the last boundary rides the next turn; with no answer surface (automation, or a room that emits no events) the question resolves `unattended` immediately. |
| `GET /api/conversations/{id}/agent-options` · `PUT /api/conversations/{id}/agent-options` | The agent's session options for the room — `{ "data": [{ id, name, description, category, type, current, choices: [{value, name, description}] }], "status": "ready" | "empty", "source": "session" | "catalog" | "agent-default" }` — and setting one with body `{id, value}`: `200` when the pick applies now, `202` with the same list plus `pending` when a turn is running and the pick waits for the next one. `source` says where the list came from: only `session` is the room's live session and may be presented as the options in force now; `catalog` is the stored list a real session last reported, and `agent-default` is the agent's probe/default answer. The latter two are fallback evidence for an idle room and must be labelled as such, never as the live session's options. `status` says what the list means: `ready` is definitive (an empty list is the agent truly offering no session options) while `empty` is transient — the agent reports nothing right now and a later read may fill it, so a client offers a refresh and never writes the permanent "no options" line; a failure answers the HTTP error, never a `status` value. The room keeps its picks and applies them before each turn. When a room has a live session and a stored model, the read first applies that model so the offered list matches the model the next turn will run. |
| `GET /api/conversations/{id}/inputs` · `POST /api/conversations/{id}/inputs` · `POST /api/conversations/{id}/inputs/{inputId}/recall` · `POST /api/conversations/{id}/inputs/{inputId}/resume` | The room's durable input queue (ADR-0006): owner inputs committed to the store before their ack but not yet run — `{ "data": [{ inputId, status, text, origin?, userType?, relay?, event?, handoff?, dispatch?, chat?, targetTurnId?, acceptedAt, heldAt?, holdReason?, input? }] }` in strict FIFO order, `status` `waiting` or `held`. `holdReason` names the rule that held it — `aged` (past the hold window) or `failed` (the room's last turn ended failed or owner-stopped, or a queued send failed before dispatch; a chat message whose sender is [no longer admitted](#off-is-not-blocked) is recalled instead) — and `input` carries the restorable submission resolved for the draft — references, live upload refs (`{id, name, mediaType, size}`) for `attachments` and each note's `screenshot`, one readable `notes` line per annotation (the pick id is gone, so a mark restores as text, never as a live annotation), and `missing` naming what could not be restored — so a recalled input returns to the draft as it was sent and nothing is silently dropped. `userType` and the sender records are the ones the stored line will carry ([Who sent a line](#who-sent-a-line)); an input with `userType` is not the owner's, so a client names its sender and offers no edit. A held record blocks everything behind it until resumed or recalled. `POST /inputs` is the explicit queue submission — the `turn.send` payload shape plus a required client-minted `inputId` — answering `201 {inputId, position}` on a new acceptance, `200` with the same answer on an idempotent retry, `409` on a payload conflict, `429 queue_full` at the caps, `410` on a deleted room or on an inputId whose record was recalled — a recalled acceptance is never re-acknowledged as deliverable; it never releases failure holds. `recall` withdraws a waiting or held acceptance before claim (`204`; `409` when already consumed — claimed or persisted), which is also the cancel of a held input; a store failure answers `500` and leaves the record `waiting`, so a `204` always means the withdrawal committed; `resume` returns a held acceptance to waiting at its position and offers it to the drain (`204`; `409` when not held). A record a live turn still holds is not a queue entry: a steer whose target turn is running is left out of this list and out of the `waiting` count — the owner sees that input once, as the pending steer in that turn — and it lists here again from the moment the turn is gone without folding it. `recall` withdraws a steer's mailbox entry together with its record, so a cancelled steer is never delivered. Terminal records never list: their committed lines already carry the same `inputId` in message history. Room projections carry the same state as `inputs` — `{ waiting, held? }` — on detail and list items when the server wires the queue, and `conversation.queued` frames carry it live on every durable-queue transition. |
| `GET /api/commands?conversationId=` | The composer's slash-command catalog — `{ "data": [{ name, description, hint, source, enabled, reason }] }`. A harness room carries the native commands (`compact`, `clear`, `fork`). An agent room carries the thread commands NusaShell owns (`clear`, `fork`) plus exactly the commands its agent session reports; context operations are never invented for it, so `compact` exists there only as an agent-reported row, and an agent-reported name wins a collision with a native thread command. `enabled`/`reason` are the server's verdict for this room; a live turn turns rows off with `reason: "Wait for the turn to finish"`. Without `conversationId` it answers the native set with every row off and `reason: "Send a message first"`. |
| `GET /api/conversations?offset&limit` · `?projectId=` · `?channelLinked=true` · `?automationRooms=true` | List projections: **pinned first**, then newest `updatedAt`, with a stable tiebreak. The same total order applies to every page (`offset`/`limit`) and when `projectId` narrows to one project's threads — a pinned room stays ahead of unpinned ones on later pages too, so paging cannot push it off the first page. Every item carries `lifecycle` (`ThreadLifecycle`, the same value `conversation_list` uses), `runtime` (`harness`, `agent`, or `studio`; clients read `runtime`, never infer it from `agentId`), and `bindingStatus` ([Binding health](#binding-health-bl-35)). When an agent hold applies, the same item also carries `agentClass`, `retry`, `retryAt`, and `agentMessage` (Agent honesty). Items also include `activeTurnId` / `activeTurnKind` while a transport turn is in progress, `waiting` while jobs queue behind it, `pending` while a pick waits for the next turn, and `inputs` — the durable acceptance queue's `{waiting, held?}` state (ADR-0006) — while the server wires it. `failure` is null except on `lifecycle: "failed"`, where it is the stored turn outcome `{status, code, message, at}` — plus `afterText: true` when the failed turn had already written assistant text, so the partial answer is known to be incomplete; it is not an assistant message. `interruption` is null except on `lifecycle: "interrupted"`, where it is the stored outcome `{cause, at}` — `cause` is `restart`, `died`, `user`, `caller-gone`, `no-answer`, or `transient`, plus `attempted: true` once an automatic resume has run, and `caughtUp` once the agent's own history was read (`POST …/catch-up`) — and `autoContinue` is the room's resume pick, always one of `inherit`, `on`, `off` (`inherit` follows the `conversation.auto_continue` setting). `continuing` is `true` while an automatic continuation is outstanding for the room — waiting on a gate or the concurrency cap, or its resume already running — and omitted otherwise. Optional `bindingFallback` when a same-kind role would cover an interactive send and origin is unambiguous (no channel links). `automationRoom` is true exactly when an automation owns the room and no project does; a client reads this server-computed field rather than inferring ownership from a title, origin, or history. `automationRooms=true` narrows the ordinary paged list to project-less rooms owned by automations before ranking and paging; `q`, `offset`, and `limit` combine with it, while `projectId` or `channelLinked` is `400` (`automationRooms cannot be combined …`). Any other value is `400` (`automationRooms must be true`). `channelLinked=true` narrows the list to the rooms a chat answers — the sidebar's Channels section asks for exactly those. It answers the **complete set, not a page**: `offset`/`limit` do not apply and given together with it are `400` (`channelLinked answers every linked room; offset and limit do not apply`), and the page meta is `offset: 0`, `limit` = `total` = the number of rows, `hasMore: false`. Any other value is `400`. Rows for a room a chat answers also carry `links` — `[{channel, chatId, thread?, key, display, group, since}]`, oldest first, the same shape the channel link routes serve — and the rooms no chat answers omit it; a single-room read carries the same `links`, so a row replaced from it keeps its chats. `q` filters threads by title: every whitespace-separated word must appear in the title, case-insensitively; an exact title match ranks first, then a title that starts with the query, then the rest by most recently updated. Paging and `total` apply to the matching threads. `limit` default 30, max 100. |
| `GET /api/conversations/{id}` | One projection (a detached sidekick or critic room, or a prepared one before its first handoff, is hidden as `404` here — see the retained-read note on `messages`), with the same `lifecycle`, `runtime`, `bindingStatus`, and — when a hold applies — the same `agentClass`, `retry`, `retryAt`, and `agentMessage`. Detail adds `localModels` — `{only, refused?}`: `only` mirrors the room's project's `localModelsOnly`, and `refused` carries the gate's refusal text when the room's current runtime is not admissible under the static rule (no probe) — `activeTurnId` / `activeTurnKind` while a transport turn is in progress — with `activeTurnStartedAt`, the turn's admission time, on detail only — `compacting` (`true` only while the room's history is being folded — the one signal a fold gives, since it has no stream), `waiting` for the jobs queued behind it, `pending` while a pick waits for the next turn, `inputs` — the durable acceptance queue's `{waiting, held?}` state (ADR-0006) — while the server wires it, the same `failure` outcome, and `links` when a chat answers the room (see the list row above). |
| `GET /api/conversations/{id}/messages?start&limit` | Ranged history; `start >= 0` absolute, negative counts back from the end. `limit` max 100. A detached sidekick or critic room is not an ordinary room while retained, and a prepared one is not before its first handoff: detail, messages, export, and active thread tools answer `404` (`410` only on execution paths that distinguish a detached room), and the original unscoped lead alone can still reach its exact conversation id through the control tools `conversation_read` and explicit single-thread `conversation_export` until retention expires. Labels, list/search, project-wide export, sends, and mutations do not use that fallback. |
| `PUT /api/conversations/{id}/messages/{messageId}/feedback` · `DELETE /api/conversations/{id}/messages/{messageId}/feedback` | The owner's rating of one assistant reply. `PUT` takes `{ "verdict": "like" \| "dislike", "reason": "<optional>" }` and stores it whole — replacing any rating the reply already had, so a changed rating is read again — answering `200 { "verdict", "reason", "updatedAt" }` (`updatedAt` Unix ms). `reason` is trimmed, may be empty, and over 500 characters is `400`, as is a verdict outside `like`/`dislike`. Only an assistant reply with text is rateable — a user line, a blank assistant line, a tool-only one, or one marked `noReply` is `409`; a missing thread or message is `404`. `DELETE` clears the rating and answers `204` whether the reply had one or not, with the same `404`/`409`. The rating also rides the message read: an assistant message carries `feedback` — the `{verdict, reason, updatedAt}` object when rated, `null` when not — and the key is absent on every other role. Deleting the thread deletes its ratings. |
| `PATCH /api/conversations/{id}` | Any of `title`, `projectId` (`""` takes the room out of its project; an unknown id is `400`, and a room on an SSH machine is `400` `project_local_only`), `pinned`, `label`, `routing` (`null` returns to the defaults), `autoContinue` (`inherit`, `on`, or `off` — the room's pick for resuming an interrupted turn; anything else is `400`), and a runtime binding. A harness binding is `{providerId, modelId}`, an agent binding `{agentId, modelId}`, and a studio binding `{providerId, modelId, studio}` where `studio` is `image`, `video`, `speech`, or `music`; agent and provider/studio ids together are `400`. A sidekick or critic room whose fusion exists refuses a runtime, effort, upstream, or session option with `409` `fusion_owned`. On a room on an SSH machine, a fusion with an agent on either side is `400` `fusion_local_only`, and a persona that suggests an agent switches without its model. Absent fields keep their value. Queued on the room's worker, so it lands after a running turn. A studio room projection also carries `studio`, `studioOptions` (`{endpoint, options, providerOptions}`), and `studioParams` (`{aspectRatio, size, resolution, count, duration, generateAudio}`) when set. |
| `GET /api/conversations/{id}/export` | The whole thread as one JSON download (ordinary export of a detached sidekick or critic room is `404`; only the control-tool exception above reads it), (`Content-Disposition: attachment; filename=nusashell-<id>.json`): `{ exportedAt, conversation, messages }`, in the shapes the projection and messages routes serve. |
| `POST /api/conversations/import/preview` · `POST /api/conversations/import` | Import one released export document — the same `{exportedAt, conversation, messages}` shape the export route serves, sent raw as `application/json` (media-type parameters allowed), at most 64 MiB, exactly one document (a JSONL stream or trailing data is `400 conversation_import_invalid_document`). Both answers are `Cache-Control: no-store`. **Preview** writes nothing and answers the plan: `{id, title, label, projectId, agentId, providerId, modelId, runtime, studio?, messageCount, existing, willOverwrite, noOp, busy?, renames, fallbacks, warnings, exportedAt, state, missingUploads}` — the effective names after fallbacks, `existing`/`willOverwrite`/`noOp` verdicts, ordered `renames` (`label`/`title`) and `fallbacks` (`projectId`/`agentId`/`providerId`/`modelId`/`runtime`, each `{field, from, to}`), `warnings` naming what an overwrite removes (picks and their screenshots, saved thread view, media descriptions — uploads not linked to picks remain; nothing merges) and what could not be carried, `missingUploads` counting distinct upload ids this install does not store (they import as unavailable references), `studio` present only when the effective runtime is `studio`, and `state`, the opaque confirm token `<application-state>.<sha256 of the exact request bytes>` — trailing whitespace included. The exported `workspace` is a source-install path and is never carried over: an existing room keeps the workspace, environment, and execution target this install already selected for it, any other room lands with an empty workspace so the matched project or the environment driver's default applies, an exported `ssh` binding is kept verbatim — its target id included, possibly empty — even with no registered driver (a room whose ssh binding names no target reads fine but refuses execution until one is bound), and any other non-default environment with no registered driver falls back to the default — each adjustment named in `warnings` without echoing the source path. A studio document keeps its media binding only when this install's catalog holds the exported provider+model pair serving the exported kind (`image`, `video`, `speech`, or `music`) — kind, `studioOptions`, and `studioParams` then carry verbatim. A missing or wrong-kind pair falls back to the configured same-kind role when its model really serves the kind: the binding moves, options reset to that model's saved defaults (the binding-change rule), the call-owned params stay, and `fallbacks`/`warnings` report it. With no valid same-kind pair the transcript imports as an unbound harness room — `runtime` falls back, studio fields clear, and a warning says so; threads, agent, and fusion roles are never consulted for a studio room. **Confirm** requires `If-Match: "<state>"` — one strong quoted token, no wildcard, list, or weak tag: absent is `428 conversation_import_preview_required`, malformed `400 conversation_import_bad_state`, and a byte digest that differs from the body's is `409 conversation_import_stale` before the application is asked. The application re-digests under the room reservation, so a room that changed, appeared, or vanished since the preview is also `409 conversation_import_stale`; a busy room (turn, import, or open durable input) is `409 conversation_import_busy` and is never preempted; a room reserved for a live role — NusaBoss, its heartbeat room, a fusion's sidekick or critic, or a sandboxed automation's room — is `409 conversation_import_protected`, and the preview already says so in `warnings`. Confirm answers the same fields plus `overwritten` — whether stored content was actually replaced. An identical document is a no-op: nothing is written, cleaned up, or notified, and the stored generation stays. |
| `POST /api/uploads` | Multipart `file`, or JSON `{ "path" }` naming an absolute readable path, or a relative one resolved in the place's primary folder (the place is the query's `conversationId`, `projectId`, or `workspace`). The server reads the path itself and stores it like a multipart upload, so the browser never fetches its bytes. Keeps one file for the next message — `201 { "upload": { id, name, mediaType, size } }`. At most 25 MB (`413`); empty `400`; a missing or unreadable path `404`. A missing or generic media type is sniffed from the name, then the bytes. `turn.send` and `turn.edit` name it in `payload.uploads`. |
| `GET /api/uploads/{id}?download=` | Serves the stored upload by its ID for the owner's preview, with the same inline/download, range, `nosniff`, and sandbox rules as file previews. `download=1` forces a download. Missing, invalid, non-regular, or integrity-mismatched uploads return `404`; an unavailable upload store returns `503`. The endpoint never accepts a filesystem path. |
| `POST /api/transcriptions` | Speech to text for the composer's voice input. It runs the cloud model Settings assigns to transcription when one is assigned; otherwise the installed offline Whisper model (`media.stt_offline_model`) when `GET /api/media/offline` reports `stt.ready`; otherwise `409` "no speech-to-text is set", or, when the selected model is installed and its engine cannot start, `409` naming the reason. A failing cloud model is the answer — it never falls back to offline. Every speech path (this route, `read_file`/`read_media` audio, the media MCP `transcribe` and `speak` tools, and text to speech) follows the same rule. Multipart `audio` (an audio type, or `video/webm`) and optional `language` (ISO-639-1). `200 { "text" }`. Missing or unreadable `400`; not audio `415`; over 25 MB `413`. |
| `POST /api/media/describe` | Multipart `kind` (`image`, `video`, or `audio`), exactly one `file`, optional `prompt` and optional `model` (`provider-id/model-id`, split at the first slash). The file part must use an explicit matching `image/*`, `video/*`, or `audio/*` media type; missing or `application/octet-stream` is `400`. The prompt is passed as-is; application rules decide whether it applies. Per-file caps are image 10 MiB, audio 50 MiB, video 100 MiB; body cap is the selected file cap plus 1 MiB framing. Answers `200 { "text", "model" }`; malformed input `400`, refused model/consent `409`, oversized input `413`, unavailable adapter `501`, upstream failure `502`. |
| `POST /api/media/embeddings` | JSON `{ "model"?: "provider-id/model-id", "texts": [string] }`, body at most 1 MiB. Requires 1–256 non-blank texts; model splits at the first slash. Answers `{ "model": "p/m", "vectors": [[number, …], …] }` in input order. Invalid input `400`, request body over limit `413`, unavailable model/adapter `409`/`501`, upstream failure `502`. |
| `POST /api/media/rerank` | JSON `{ "model"?: "provider-id/model-id", "query": string, "documents": [string] }`, body at most 1 MiB. Query and 1–256 documents must be non-blank; model splits at the first slash. Answers `{ "model": "p/m", "results": [{ "index", "score", "document" }] }` in returned order (score descending, ties by index ascending). Invalid input `400`, request body over limit `413`, unavailable model/adapter `409`/`501`, upstream failure `502`. |
| `POST /api/media/generations` | Multipart `kind` (`image`, `video`, `tts`, or `music`), non-blank `prompt`, optional `model` (`provider-id/model-id`, split at the first slash). Image accepts repeatable image `reference`; video accepts up to one image `first_frame`, up to one image `last_frame`, and repeatable audio `audio_reference`; TTS accepts no files; music accepts at most one image `reference`. Per-file caps: image 10 MiB, audio 50 MiB, video 100 MiB. Body caps: image/music 20 MiB, video 100 MiB, TTS 1 MiB. Invalid/wrong/inapplicable file fields `400`; oversized input `413`; unavailable model/adapter `409`/`501`; upstream failure `502`. On success, `200` returns generated bytes with their media type and `X-NusaShell-Model: p/m`; the header is omitted for empty identity and may be `offline` for TTS. If image generation returns no image, `502 the model returned no image`; multiple returned images are reduced to the first. Video progress is not streamed. |
| `GET /api/media/offline` | Offline speech install status — `{ platform, stt: { supported, engineInstalled, engineUsable, enginePath, engineReason, models: [{ id, label, sizeBytes, installed }], selectedModel, language, ready, installing }, tts: { supported, engineInstalled, engineUsable, engineReason, pythonFound, pythonVersion, voices: [{ id, label, language, sizeBytes, installed, licence }], selectedVoice, ready, installing } }`. STT `ready` means the engine a call would run (`WHISPER_BIN`, the managed copy, or PATH, in that order) starts on this host and the selected model is on disk. A file that resolves is not enough: NusaShell runs the engine's `--help`, and when that fails `engineUsable` is false and `engineReason` says why in one clause (`missing system libraries: libgomp.so.1`, `a DLL it needs is missing; …`) for the engine at `enginePath`. A pass is remembered while the file and its folder are unchanged, for ten minutes at most; a failed run asks again. `engineInstalled` reports only that the managed copy's files are there, and `supported` only that the one-click install has an engine for this platform: on macOS it is false, while an engine the owner installed can still be usable and ready. TTS `ready` means the `media.tts_offline_voice` selection is installed and the managed piper starts, with the same `engineUsable` and `engineReason`; `pythonFound`/`pythonVersion` report the first interpreter the installer's discovery order finds, supported or not; a voice's `licence` is `{ name, url }` or `null` when the voice needs no consent. |
| `POST /api/media/offline/stt/install` | Body `{ "model": "<catalog id>" }` — starts the whisper.cpp engine and model install in the background. An engine that is there but cannot start is replaced, a downloaded one is published only after it starts, and a model already on disk is verified instead of downloaded again. `202 { "kind": "stt" }`; unknown model, or a platform with neither a one-click engine nor a usable one of the owner's, `400`; an install already running `409`. Progress and the final `done`/`failed` arrive as `offline.install` frames on `/api/ws`. |
| `POST /api/media/offline/stt/cancel` | Stops the running STT install. `204` whether or not one ran. |
| `DELETE /api/media/offline/stt` | Removes the managed engine and every installed STT model. `204`; an install running `409`. |
| `POST /api/media/offline/tts/install` | Body `{ "voice": "<catalog id>", "consent": bool }` — starts the piper engine and voice install in the background. A Python without its `venv` or `pip` module is refused before anything is created, and an environment that cannot run is rebuilt. `202 { "kind": "tts" }`; unknown voice `400`; a voice whose licence requires consent without `consent: true` `400`; unsupported platform `400`; an install already running `409`. Installing never changes the selection: the owner picks an installed voice in the speech role picker, which clears `models.speech` and sets `media.tts_offline_voice` in one `PATCH /api/settings`. Progress and the final `done`/`failed` arrive as `offline.install` frames on `/api/ws`. |
| `POST /api/media/offline/tts/cancel` | Stops the running TTS install. `204` whether or not one ran. |
| `DELETE /api/media/offline/tts` | Removes the piper engine and every installed voice, and clears the selected voice. `204`; an install running `409`. |
| `GET /api/computer` | Computer use status — `{ platform, supported, pinnedVersion, installedVersion, updateAvailable, installing, enabled, pace, overlay, licence: { name, url }, runtime: { connected, tools, error? }, readiness: { checked, ready, text } }`. `platform` is `goos/goarch`; `supported` is false where no pinned Optimus asset exists for it; `installedVersion` is the staged release on disk (`""` when none); `updateAvailable` is an installed version that differs from `pinnedVersion`; `installing` reports a download in flight; `enabled`/`pace`/`overlay` mirror the `computer.*` settings leaves; `licence` names the licence Optimus ships under; `runtime` is the model runtime's connection to the built-in `computer` MCP server (`tools` counts the tools it offers; `error` is set when the server could not start); `readiness` is the screen probe's answer — `checked`/`ready` are false until the server is connected, then a `look` call with capture disabled must enumerate a display before `permissions` runs; `ready` false means the server has no reachable screen and `text` carries the probe's error or answer. |
| `POST /api/computer/install` | Checks requirements on the NusaShell host, then starts the pinned Optimus download, verify, and extract in the background (`202 {}`). A manual requirement answers `412` with problem code `computer_install_requirements` and `requirement: { name, guidance, url? }`; no download or progress frames are started. Repeat the same POST after completing the guidance. Unsupported platform `400`; request canceled `408`; an install already running `409`; a failed requirements check `500`; a build without the installer `501`. Accepted installs report progress and the final `done`/`failed` as `computer.install` frames on `/api/ws`. |
| `DELETE /api/computer` | Removes the install and turns `computer.enabled` off. `204`; an install running `409`; a build without the installer `501`. |
| `POST /api/computer/permissions` | Runs the same screen probe as the status read — `look` with capture disabled must enumerate a display first — then asks Optimus to raise the OS permissions the desktop needs — the macOS Accessibility and Screen Recording prompts — and answers the readiness object `{ checked, ready, text }` (`200`; a tool-side failure still answers `200` with the error as `text` and `ready` false). `409` while the runtime is not connected. |
| `GET /api/llama` | Local models — `{ providerId, machine, runtime, models, picks, jobs }`, read without asking the internet. `machine` is `{ os, arch, cpu, cores, memoryBytes, diskFreeBytes, gpus: [{ name, memoryBytes }], graphics }`; `graphics` is true when a card fast enough to answer a chat is there. `runtime` is `{ installed, versions: [{ id, build, buildLabel, version, tag, commit, active, usable, reason, installedAt }], builds: [{ id, label, recommended }], buildReason, latest: { version, tag, checkedAt } \| null, updateAvailable, server: { state, port, reason }, enabled, idleMinutes, maxLoaded, maxLoadedAuto }`; `server.state` is `off`, `starting`, `running`, or `failed` with its `reason`. A model is `{ id, kind, label, repo, path, licence, sizeBytes, haveBytes, state, problem, load, roles, context, contextSet, contextLimit, contextBytes, dimensions, images }`: `kind` is `embedding`, `rerank`, `decision`, `tts`, `stt`, or `llm`; `state` is `ready`, `partial` (a download that can go on), or `problem` with the reason; `load` is the running server's word (`unloaded`, `loading`, `loaded`, `sleeping`, `failed`); `context` is the window it runs with and `contextSet` the owner's own figure (`0` is automatic). A pick is one suggested model, `{ kind, repo, page, quant, label, sizeBytes, licence, languages, speaks, limit, fit: { level, reason }, recommended, installedId }`: `page` is the model's own Hugging Face page, `fit.level` is `good`, `slow`, `tight`, `too_big`, or `unknown`, and both `fit` and `recommended` go by the computer's fixed memory, processor, and graphics card, never by what is free. `jobs` holds queued, running, and failed work; a finished job leaves the list. |
| `GET /api/llama/latest?refresh=true` | The published llama.cpp, `{ version, tag }`, asked at most every few hours unless `refresh=true`. GitHub out of reach `502 llama_releases_unreachable`; its request limit `429 github_busy`. |
| `GET /api/llama/toolchain` | Whether llama.cpp can be built here — `{ ready, found: [string], missing: [{ name, hint }] }`. Nothing is installed; `hint` says how to get a missing tool. |
| `GET /api/llama/neighbours` | llama.cpp servers somebody else runs on this computer's usual ports — `{ items: [{ endpoint, models }] }`, without the ones already stored as a provider. |
| `GET /api/llama/log` | The end of the server's own output, `{ log }`. |
| `POST /api/llama/runtime/install` | Body `{ "build", "tag" }`, both optional: `""` is the build that suits the computer and the published version. `202` with the job. The build is checked against its published checksum and started once before it is used; when the server does not come up with it, the version before is back in use and the job fails with `llama_rolled_back`. No build for the platform `409 llama_no_build`; the same work already running `409 llama_busy`. |
| `POST /api/llama/runtime/build` | Body `{ "ref", "build" }` — builds a branch, tag, full commit, or `pull/<n>/head` of the llama.cpp repository. `202` with the job; a ref it does not take `400`; missing tools end the job with `llama_toolchain_missing`, a failed build with `llama_build_failed` and the end of its output in `log`. |
| `POST /api/llama/runtime/restart` | Restarts the server. `204`; it does not start `409 llama_start_failed`. |
| `POST /api/llama/runtime/versions/{id}/use` · `DELETE /api/llama/runtime/versions/{id}` | Switches to an installed version, or removes one. `204`. Removing the last one stops the server and removes the provider; models and their roles stay. |
| `GET /api/llama/catalog?kind=&q=&cursor=` | One page of GGUF repositories on Hugging Face for a kind of model — `{ items: [{ id, licence, nonCommercial, gated, downloads, likes, updatedAt, parameters, context, architecture }], next }`. `q` may be `owner/name` or a model page's address. `next` is the cursor of the following page, `""` on the last. Hugging Face out of reach `502 hugging_face_unreachable`; its request limit `429 hugging_face_busy`. |
| `GET /api/llama/catalog/repo?id=&kind=` | One repository with what can be installed from it — the fields above and `variants: [{ quant, sizeBytes, files, fit, default, installedId }]`. |
| `POST /api/llama/models` | Installs a model: `{ "repo", "quant", "kind", "use", "force" }`, or adds a file that is already on the server's disk: `{ "path", "projector", "use" }`. `202` with the job; llama.cpp is installed first when it is missing. `use` gives the model its role when nothing holds it — for `llm`, never by itself. A model the computer's memory cannot hold is `409 model_too_big` until `force` is true. A repository that asks for an account `403 model_gated`; none with that name `404 model_gone`; no GGUF in it `409 no_gguf`; already here `409 model_installed`. What the file says it is decides its `kind`, whatever the request named. |
| `PATCH /api/llama/models/{id}` | Body `{ "context" }` — the window in tokens, `0` for automatic. `204`. |
| `POST /api/llama/models/{id}/resume?use=true` | Goes on with a partial download, or checks a model with a problem again. `202` with the job. |
| `POST /api/llama/models/{id}/unload` | Frees the model's memory until the next call. `204`. |
| `DELETE /api/llama/models/{id}?force=true` | Removes the model and its files; a file added by `path` stays where it is. A model that holds a role is `409 model_in_use` with `roles: [string]` until `force=true`, which clears the roles. `204`. |
| `DELETE /api/llama/jobs/{id}` | Stops a job; what a download already fetched is kept. `204`. |
| `GET /api/references?q=&kinds=&conversationId=&projectId=&workspace=&environmentTargetId=&browserId=` | Composer `@`/`/`/`#` choices for the place the draft belongs to — `{ "items": [{ kind, id, name, detail }], "truncated" }`: skills, MCP servers, the open browser tabs of the named thread, or of `browserId` for a thread not started yet (`kind: "browser_tab"`, `id` the server tab id, `name` its title, `detail` its URL), the memories the place's enabled scopes see (`kind: "memory"`, `id` the memory id, `name` its name, `detail` its description; a project's memory gates close their scopes here too), the automations whose name matches (`kind: "automation"`, `id` the automation id, `name` its name), the files and folders of the place's folders (the thread's or project's, else the workspace; `.gitignore` respected, `.git` skipped; the walk stops at a time budget and then reports `truncated`), and — only when `kinds` names `ticket` — the live tickets of the place's project (`kind: "ticket"`, `id` the ticket id, `name` its title, `detail` its board ref `#12`; archived tickets never list, and a query that is exactly a number or `#`-number names that ticket and leads the kind). `kinds` is a comma-separated list of candidate kind names (`skill`, `mcp`, `browser_tab`, `memory`, `automation`, `folder`, `file`, `ticket`); omitted or empty it defaults to every kind but `ticket`, so `/` and `@` results do not change, and an unknown name is `400`. Items are ordered by kind — command, skill, MCP, browser tab, memory, automation, folder, file, ticket — then inside each kind by name with `q`-prefix matches first. At most 25 per kind and 100 in all, `truncated` says some were left out. A `browser_tab` selection on `turn.send` may carry `url`, the tab URL the client last saw; the send resolves it — a live tab stores the server's URL, a closed one keeps the client's URL (or none) — and is never refused for a stale tab. |
| `GET /api/roots?conversationId=&projectId=&workspace=&environmentTargetId=` | The place's folders, primary first — `{ "data": ["/abs/dir", …] }`. |
| `GET /api/files?path=&from=&conversationId=&projectId=&download=` · `GET /api/conversations/{id}/files?path=&from=` | Serves one file for preview: an absolute path, `~/…`, a `file:` URL, or a path relative to the place's primary folder (a trailing `:line` or `#fragment` is tried off when the file is missing). `from=` names the document a link is written in: a relative `path` then resolves from that document's folder, parent folders included, while an absolute, `~/…`, or `file:` path ignores it. Media and PDF open inline, and any other text file opens inline as `text/plain`, unless `download=1`; everything else downloads. `nosniff` and a sandboxing CSP (not on PDF); range requests work. Missing `404`; a live database file (`nusashell.db`, `secrets.db`, `whatsapp.db`, or their `-wal`/`-shm`/`-journal`) `409 live_database_file`. With `resolve=1` the same request answers `200 { "kind": "file"|"folder", "path": "<absolute>" }` instead of bytes — what the link names without streaming it: `file` for what the file read would serve (same live-database `409`), `folder` for a directory inside the place's folders (a trailing `:line` or `#fragment` is tried off the same way); a folder outside them or behind a symlink that leaves them is `404 The linked path is missing, unreadable, or outside the workspace folders.`, and a folder on a remote thread is `400 The Files tab is not available on a remote thread.` (a remote file still answers `file`). |
| `GET /api/ssh-targets` · `POST /api/ssh-targets` · `PUT\|DELETE /api/ssh-targets/{id}` | The machines threads can run on over SSH — list `{ "items": [SSHTarget] }` by name; the body is the whole machine `{ name, host, port, username, auth, identityFile, knownHostsFile, workspace, updatedAt }` plus the write-only `password`, `privateKey`, and `passphrase`. `auth` is `local` (this computer's keys; the default), `private_key`, or `password`; the last two keep their secret in the encrypted vault, never return it, and delete it when the machine stops using it or is removed. An empty secret keeps the stored one; a machine that starts using a method needs it (`400`). `identityFile` and `knownHostsFile` are paths on this machine, never contents. `host`, `port`, and `username` cannot be edited (`400`); a stale `updatedAt` is `409`. |
| `POST /api/ssh-targets/{id}/check` · `POST /api/ssh-targets/{id}/trust` | Connect now and answer `{ state, message?, hostKey?, system?, home? }`; a machine that cannot be used is a `200` whose `state` says why. `trust` takes `{ fingerprint }`, stores the host key when the machine still answers with it, and checks again; anything else is `409 host_key_not_accepted`. |
| `GET /api/docker` · `PUT /api/docker/endpoint` · `POST /api/docker/setup` | The Docker on this computer — `{ state, message?, endpoint, chosen, choices, version?, product?, arch?, rootless, remote, group, limits: { memory, cpu }, cpus?, memory?, needsLogin, setup?, guide, job? }`. `state` is `ready`, `missing`, `stopped`, `no_access`, `relogin` (this user was let in after NusaShell started), `windows_containers`, or `error`; a Docker that does not work is a `200`, with `setup` as the next step (`{ action: "install"\|"start"\|"join"\|"linux"\|"", canRun, title, text, steps?, notes?, commands?, terms? }`) and `guide` as the written way for this system. `endpoint` `{ "endpoint" }` picks which Docker new images and containers go to: `context/<name>`, an address, or empty for the one the `docker` command uses. `setup` `{ "action", "acceptTerms" }` takes the step on offer → `202` with the job `setup`; `409` when it is not on offer or cannot be taken from here, `400` until `terms` are accepted. Progress is the [`docker.update`](./websocket.md#docker-machines) frame. |
| `DELETE /api/docker/jobs/{id}` · `GET /api/docker/usage` | Stops a build (the id of its template) or the installation (`setup`), `204`. `usage` is the disk our own things take, on every host that answers, measured on every read: `{ templates: { id: bytes }, containers: { id: bytes }, cache }`. |
| `GET\|POST /api/docker/hosts` · `PUT\|DELETE /api/docker/hosts/{id}` · `GET …/{id}/status` | The Dockers on other computers — list `{ "items": [DockerHost] }`, which contacts none of them. The body is the whole host `{ name, machineId, address, certs, updatedAt }`: with `machineId` it goes through that SSH machine and `address` is a socket path there, empty for the one that is found; without it `address` is `host:port`, `ssh://user@host`, or a socket here, and `certs` is the folder on this computer with `ca.pem`, `cert.pem`, and `key.pem`. `open: true` marks a tcp address without certificates: anyone who reaches it is root there. A stale `updatedAt` is `409`. `DELETE` is `409 docker_host_in_use` while containers are on it; `?forget=true` takes them off the list with it, and its templates come back to this computer. `status` connects now and answers `{ state, message?, version?, product?, arch?, rootless, limits, cpus?, memory?, needsLogin }`; one that cannot be used is a `200`. |
| `GET\|POST /api/docker/registries` · `DELETE /api/docker/registries?host=` | Where Docker is signed in — `{ "items": [{ host, username? }] }`. `POST` takes `{ host, username, password }` and hands the password to `docker login`; NusaShell keeps no copy and containers never get it. |
| `GET\|POST /api/docker/templates` · `PUT\|DELETE /api/docker/templates/{id}` | What containers are made from — list `{ "items": [DockerTemplate], "starters": [{ id, name, description, template }] }`. The body is the whole template `{ name, dockerfile \| image, hostId, settings: { folder, memoryMb, cpus, internet, setup, env, secrets, idleMinutes }, secretValues, updatedAt }`; `hostId` is the host it is built on and its containers run on, empty for this computer; `secrets` are names, their values go to the encrypted vault through the write-only `secretValues`, and one left out keeps its value. Saving keeps the text first and builds second, as a job with the template's id; a failed build keeps the image before it (`state: "outdated"`, `error`, `code`). `state` is `ready`, `outdated`, or `not_built`. A stale `updatedAt` is `409`. Containers that exist keep what they were made with, also after `DELETE`. |
| `POST /api/docker/templates/{id}/build` · `GET …/{id}/export` · `POST /api/docker/templates/import` | Builds again (`202`, the job). `export` is a Dockerfile that works without NusaShell, with the settings in a comment at its end and secrets by name only. `import` `{ name, text }` answers the template a file describes and keeps nothing. |
| `GET\|POST /api/docker/containers` · `GET\|PATCH\|DELETE /api/docker/containers/{id}` | The containers threads work in — list `{ "items": [DockerContainer] }`. `POST` `{ templateId, name? }` → `201`; Docker makes it when a thread first works in it, and a template with no image there is `409 docker_not_built`. `state` is `running`, `stopped`, `new`, `missing` (deleted outside NusaShell; made again on use), or `unknown` (its Docker does not answer, or not within two seconds; a later answer is announced). `host` and `hostId` name the Docker it is on when that is another one. `PATCH` `{ name }`. `DELETE` removes the container and its files and leaves its threads, which need another place; while its Docker does not answer it is `503 docker_unavailable`, and `?forget=true` only takes it off the list. |
| `POST /api/docker/containers/{id}/stop` · `POST …/{id}/setup` · `GET …/{id}/files` | Stops a container (the next use starts it again), runs its setup command again, or streams its working folder as a tar. |
| `GET /api/docker/containers/{id}/ports` · `PUT\|DELETE …/ports/{port}` | What listens in a running container — `{ "items": [{ port, local? }] }`. `PUT` makes a port reachable at `127.0.0.1:<local>` on this computer and nowhere else, on the same number when it is free; `DELETE` takes it back, and so does a stop. |
| `GET /api/git?conversationId=&projectId=&workspace=` | The place's folders, primary first, each with whether the host's git serves it — `{ roots: [{ path, available, repoRoot?, reason?, detail? }], truncated? }`. `reason` is `git_missing`, `missing`, `not_a_repository`, or `error`; `detail` carries the reason's own words — git's for a refusal, the OS's or the executor's for `missing`, `git_missing`, and `error`. Each available folder is followed by the nested repositories found under it (`path` equal to `repoRoot`, `available: true`), each listed once; a repository is any folder holding its own `.git`, and a folder ignored by the repository that holds it (`.gitignore`, `.git/info/exclude`, the global excludes) is not entered. Dependency and cache folders (`node_modules`, `__pycache__`, `.venv`, `venv`, `.tox`, `.mypy_cache`, `.pytest_cache`, `.ruff_cache`, `.next`, `.nuxt`, `.gradle`, `.cache`) are not entered either. Symlinks are not followed and `.git` is never entered. A repository whose ignore list git cannot read is still listed; its child folders are skipped. Discovery is bounded to 8 folders deep, 20,000 folders, 200 repositories, and one second of walking; a scan that runs out of time answers what it found with `truncated: true`. |
| `GET /api/git/status?root=` | One repository's reading — `{ root, repoRoot, branch, detached?, upstream?, ahead, behind, truncated?, changes: [{ path, index?, worktree?, untracked?, conflict? }] }`. Every path is relative to `repoRoot`. An untracked file is listed by its own path; an untracked folder is never a path here, and a repository nested inside this one is left out. `root` names one of the place's folders, or a nested repository the scan lists under one of them (accepted only when git reports that path as its own root); any other folder is `400`. |
| `GET /api/git/diff?root=&path=&staged=1` | Both sides of one changed path — `{ path, staged, before, after }`, each side `{ text, mediaType?, missing?, binary?, truncated? }`. The sides follow the baseline table under *Source control*. An SVG side carries both its source in `text` and `mediaType: image/svg+xml`: the preview draws it, and the source stays readable. |
| `GET /api/git/diff/media?root=&path=&staged=1&side=before` | The raw, bounded contents of one side of the same live diff, served with its detected media type for inline preview — an SVG is served as `image/svg+xml`. `side` is `before` or `after`; a missing side is `404`, a changed path `409`, and content over 25 MiB `413`. |
| `POST /api/git/stage` | Body `{ root, paths: [...] }` (1–200 paths) or `{ root, all: true }` — the two are exclusive. Each path must still be stageable; `all` stages every work-tree change and is `409` while a conflict is unresolved. Answers the fresh status. |
| `POST /api/git/unstage` | Body `{ root, paths: [...] }` or `{ root, all: true }`. Each path must hold an index change; `all` drops every index change. Answers the fresh status. |
| `POST /api/git/discard` | Body `{ root, paths: [...], untracked }`. `untracked: false` restores tracked changes; `untracked: true` deletes untracked files from disk. Answers the fresh status. |
| `POST /api/git/commit` | Body `{ root, message }`. Commits the index; answers `{ hash, subject, status }`. Nothing staged, and git's own refusal, are `409`. |
| `POST /api/git/pull` | Body `{ root }`. `git pull --ff-only`; answers `{ output, status }`. |
| `POST /api/git/push` | Body `{ root }`. `git push` to the branch's upstream; answers `{ output, status }`. |
| `POST /api/git/message` | Body `{ root }`. Asks the utility model for a commit message describing the staged changes and answers `{ message }`. It never stages or commits. Asking again after a dropped connection joins the call still running. |
| `POST /api/enhance` | Body `{ kind, text, name? }`. Asks the utility model to rewrite one of the owner's instruction texts and answers `{ text }`; nothing is stored. `kind` is `persona`, `project`, `guard`, `contact-brief`, or `automation`, and picks the prompt and the length limit of that field. `name` is what the text belongs to, as context only. Empty text, an unknown kind, or text over the field's limit is `400`; no utility model `409 utility_unassigned`; no answer in 2 minutes `504`; an empty, cut-off, or over-limit answer `502`. Text is never truncated. |
| `GET /api/conversations/{id}/terminal` · `GET /api/terminal?workspace=` | The owner's detachable terminal sessions: a WebSocket joined to one shell session in a pty (local environment only — a thread on an SSH machine is `400 remote_thread`, as on every `/api/git` route; `cwd` must be inside one of the place's folders, empty is the primary one — it applies to a new session only). Query `cwd`, `cols`, `rows`, `session`, plus `projectId`/`workspace` on `/api/terminal`. `session=<id>` reattaches a live session: the server first replays its scrollback — the last 256 KiB — as binary messages, then streams live; without it a new session starts (caps: 8 per place, 32 per install; a refusal is `409` with the reason). The client sends JSON `{type:"input", data}` and `{type:"resize", cols, rows}`; the server sends binary output, `{type:"ready", cwd, session, state}` once, and `{type:"exit", ok, message}` when the shell ends — the session then stays listed as `exited` until killed. Several viewers may attach to one session; the most recently resized viewer's size wins. Sessions are in memory only: a server restart ends them all. A new session's shell keeps its command history per project — per primary folder outside a project — when it is bash, zsh, fish, or PowerShell; another shell keeps its own. The shell is the owner's login shell; on Windows it is Git Bash when Git for Windows is installed, then PowerShell, then cmd. Same Origin rule as `/api/ws`. On a Linux host whose workload boundary is unavailable the upgrade is refused before the handshake: `503 workload_unavailable`, the detail the host's one-sentence cause, and a `blocked` object beside it (same shape as on the session list below); a sign-in terminal refuses with the same cause; `exec` and `exec_session` do not depend on this boundary. |
| `GET /api/terminal/sessions` · `DELETE /api/terminal/sessions/{id}` | The place's owner terminal sessions — the place from the `conversationId`/`projectId`/`workspace` query — as `{ "data": [{ "id", "cwd", "state", "viewers" }], "placeUsed", "placeMax", "totalUsed", "totalMax", blocked? }`; `state` is `live` or `exited`, `viewers` counts attached sockets. `blocked` is present only while the Linux host cannot bound supervised workloads: `{code, message, commands?, note?}` — `code` is `no_user_manager`, `container_cgroup`, `cpu_not_delegated`, `memory_not_delegated` or `other`; `message` is one plain sentence; `commands` are the administrator's fix (empty when there is none); `note` says what running them ends, or, without commands, what to change (the container option for `container_cgroup`). A browser cannot read the body of a refused WebSocket, so the pane reads the block from this list, and reading the list probes the host again — at most once every few seconds — so a host fixed while the server runs recovers without a restart. `DELETE` kills the session for every viewer (`204`); an unknown id, or one of another place, is `404`. |
| `GET /api/conversations/{id}/exec-sessions` · `DELETE /api/conversations/{id}/exec-sessions/{sessionId}` | The room's live agent background sessions — the `exec_session` processes still running even if their turn has ended, in memory only — as `{ "items": [{ "id", "label", "startedAt" }] }` oldest first; `label` is the agent's `description` or its command. A session has no time limit. `DELETE` stops the session with its whole process tree and waits for the leader to be reaped (`204`); a process that already detached from that tree can remain running. On Windows the session uses a lifecycle Job Object; a malformed `sessionId` is `400`, a session that already exited or belongs to another room is `404`, and a kill that fails is `500` with the session still live. Every roster change — a session registered or exited — broadcasts a `resource.changed` notice of kind `exec-sessions` carrying the room id. The room reads an owner's stop as a `stopped` completion: a session opened with `wake: true` wakes it, any other waits for its next turn. |
| `POST /api/conversations/{id}/commands/stop` | Stop the one command a live turn is running: `{ "callId" }` from a [`turn.tool_started`](./websocket.md) frame. The command's whole process tree ends, its output so far becomes the result with `(interrupted by user after …)`, and the turn goes on. `204` once the stop is accepted; `400` without a `callId`, `404` when that call is not running in this room. |
| `POST /api/conversations/{id}/sides/{sideId}/stop` | The owner's cancel of the running turn in a lead room's sidekick or critic room, addressed by the exact room id so a stale row cannot stop a replacement. `204` once the cancel is accepted; the turn's own notifications carry the terminal outcome. A room that is not a current attachment is `404`; an attached one with no live turn is `409` (`the sidekick is no longer working`, or `the critic …`). Queued handoffs stay — only the running turn ends. |
| `GET /api/agents/{id}/sign-in?methodId=&cols=&rows=` | An agent's `terminal` sign-in method as a WebSocket terminal: the argv and env from that method (see Agents sign-in), in a pty in the owner's home folder. Same messages as the owner's terminal (`ready` has no `cwd`). When it exits the agent's process stops, so its next start reads the new login. An unknown or non-terminal method is `400`. Same Origin rule as `/api/ws`. The client opens this socket only after the owner has seen the method's program, args, and env (and approved any sensitive keys). |
| `GET /api/conversations/{id}/view` · `PUT /api/conversations/{id}/view` · `GET /api/view` · `PUT /api/view` | What the owner left in a thread's view — the WebUI's own JSON object (the unsent draft, its references, quotes and ready attachments, the side pane, the browser's last page, the closed questions the owner dismissed) — kept so a reload or another device opens the thread as it was; `/api/view` is the composer of a thread not started yet. `GET` answers `{ "view": { document, updatedAt } }` (`{}` and `0` when nothing is kept); `PUT` takes `{document}`, replaces it (`{}` forgets it), and answers the same. Not an object `400`; over 256 KB `413`; a thread that does not exist `404`. Deleting the thread deletes its view. |
| `GET /api/conversations/{id}/links` · `DELETE /api/conversations/{id}/links?chat={key}` | Chats linked to the room — `{ "data": [{ "key", "channel", "chatId", "thread", "display", "group", "since" }] }` — and unlinking one by its `key` (`204`). |
| `GET /api/channels` | Channel statuses — `{ "data": [{ name, label, enabled, connected, state, detail, account, hasQr, pairPhone?, pairing?, ingestOnly?, updatedAt }] }`. `pairPhone` marks a channel that offers phone-number pairing; `pairing` is the live attempt — `{ method: "qr" }` while a QR is offered, `{ method: "phone", code? }` while a linking code waits (absent `code` means the request is still in flight). Senders turned away are `GET /api/contact-requests`. |
| `GET /api/channels/{name}/settings` · `PUT /api/channels/{name}/settings` | How the channel answers: `enabled`, `groupPolicy`; WhatsApp also `ingestOnly`, `readReceipts`, `sendTyping`, `retentionDays`, `sendPacing`, `queueCap`; secrets show only as `tokenSet`. Who may talk is not here — see [Channel contacts](#channel-contacts). `PUT` changes the fields given and answers the stored document; an unknown field (including the removed `allowed…`/`owner…` keys) is `400`; Telegram's `token` is tri-state write-only (absent keeps, `""` deletes, a value replaces). Deleting a set Telegram token (`token: ""`) is an unlink: it forgets the channel's unconfigured contacts, groups, requests, and archived chats exactly as logout does. Unknown channel `404`. |
| `POST /api/channels/{name}/connect` · `…/disconnect` · `…/logout` | Start pairing or reconnect, drop the connection, or forget the account (WhatsApp unpairs the device; Telegram deletes the token). Answers the channel status; a refused action is `400`. Unlinking (logout, or Telegram's `token: ""`) also forgets what the channel showed and the owner never configured — its unconfigured (`configured: false`) contacts and groups, their `contact_requests`, and their archived chats; the owner, configured records, and their requests and archive stay. |
| `GET /api/channels/{name}/qr` | The current WhatsApp pairing QR as `image/png` (`Cache-Control: no-store`); `404` when none is pending. |
| `POST /api/channels/{name}/pair-phone` · `DELETE /api/channels/{name}/pair-phone` | WhatsApp's phone-number pairing, the alternative to the QR. `POST` takes `{"phone": "+62…"}` — international digits; a leading `+`, spaces, and `-()` separators are normalized, anything else, a leading `0`, or a length outside 7–15 digits is `400`. It brings up the pairing socket when needed, asks WhatsApp for a linking code, and answers the channel status once `pairing {method:"phone", code:"XXXX-XXXX"}` is live (the request can take a few seconds). One attempt at a time: the same number again answers the live state, a different one is `409`; an already-paired device is `409`, a channel without the capability `404`. `DELETE` abandons the attempt — `404` when none is active — and the status falls back to `pairing {method:"qr"}` while the socket still offers it. The attempt is transient and server-owned: the status poll carries it across reloads, it is never written to settings, the submitted number and the code are never logged, and it clears on success, cancel, disconnect, logout, or the socket's timeout. |
| `GET /api/channels/{name}/groups` | Groups the WhatsApp account is in — `{ "data": [{ jid, name, participants }] }` — for picking contact groups; `404` for channels without groups. |
| `GET /api/channels/{name}/group?id=` | One group's detail through the connection — `{ jid, name, topic, topicSetAt?, participants, owner? }` for a group JID (`…@g.us`); `topic` is always present and may be `""`, `topicSetAt` is absent when WhatsApp reports none, and `owner` uses the owner JID (never the phone number). Missing `id` or a JID that is not a group is `400`; a channel without group lookup is `404`; a disconnected channel is `503`; another lookup failure is `502`. |
| `GET /api/contacts?q=&offset=&limit=` · `POST /api/contacts` | Contacts — one page ordered by name (case-insensitive), then id: `{ items: [Contact], page: { offset, limit, total, hasMore } }`. `q` is case-insensitive; every whitespace-separated word must appear in the name or an identity's `externalId`; empty is no filter. `offset` ≥ 0 (default 0), `limit` 1–200 (default 50); anything else is `400`. `total` counts the records matching `q`. `Contact` is `{ id, name, notes, brief, model, policy, enabled, offChannels, accessOverride, identities: [{channel, externalId}], createdAt, updatedAt }`. `POST {name, policy, notes?, brief?, model?, enabled?, offChannels?, accessOverride?, identities?}` answers `201` with the contact; `enabled` omitted is on, `offChannels` omitted is none. `policy` is `owner`, `trusted`, `guest`, `blocked`, or a custom id; an identity is a WhatsApp JID without its device part (`…@s.whatsapp.net`, `…@lid`, `…@hosted`, `…@hosted.lid`) or a Telegram user id. An identity another contact holds is `409 identity_taken`; a second owner is `409 owner_exists`. Creating, editing, or merging a contact dismisses the requests of the identities it now holds. `enabled: false` is **Off** — see [Off is not Blocked](#off-is-not-blocked). See [Channel contacts](#channel-contacts). |
| `GET /api/contacts/{id}` · `PATCH /api/contacts/{id}` · `DELETE /api/contacts/{id}` | One contact. `PATCH {name?, notes?, brief?, model?, policy?, enabled?, offChannels?, accessOverride?, identities?, expectUpdatedAt?}` changes the fields given; `identities` and `offChannels` replace the set ([Off on one channel](#off-is-not-blocked)). `expectUpdatedAt` is the `updatedAt` the editor opened: when the stored contact has moved since, the whole patch is refused `409 save_conflict` ("this contact changed since you opened it") and nothing lands. Deleting the owner's contact is `409 owner_contact`; moving the owner off the `owner` policy, or an unknown channel in `offChannels`, is `400`. |
| `POST /api/contacts/{id}/merge` | `{from}` — moves `from`'s identities into this contact and deletes `from`; this contact keeps its name, notes, and policy. Merging the owner's contact away, or a contact into itself, is `400`. |
| `GET /api/contact-suggestions` | `{ "items": [{ contacts: [Contact], reason: "same_name" }] }` — contacts that may be one person. Nothing is merged on its own. |
| `GET /api/contact-groups` · `PUT /api/contact-groups` · `DELETE /api/contact-groups?channel=&chatId=` | Groups the assistant may answer in — `{ channel, chatId, name, brief, model, guard, ceiling, enabled, memberDefault, createdAt, updatedAt }`. `PUT` creates or replaces by `channel` + `chatId` with the whole record; `enabled: false` is **Off** (nobody in the group is answered, and it keeps its ceiling, member default, brief, model, and guard), `enabled` omitted keeps an existing group's state and starts a new one on, and projections always carry it; `ceiling` is `owner`, `trusted`, `guest`, or a custom id (`blocked` is `400`: use `memberDefault: "refuse"`); `memberDefault` is `refuse`, `ask`, or `guest`. `expectUpdatedAt` on an existing group refuses a save against a moved record with `409 save_conflict`; a new group ignores it. |
| `GET /api/contacts/directory?kind=&q=&filter=&cursor=&limit=` | One page of the unified directory (ADR-0015 §1) — `{ items: [DirectoryEntry], owner, next, matched, counts: { people, groups }, coverage: [ChannelCoverage] }`. `kind` is `person` (default) or `group`; `q` is a case-insensitive substring over name, channels, identities, and ids (a leading `+` also matches the bare digits, so `+62…` finds `62…@s.whatsapp.net`); `filter` is `all` (default), and for people `allowed`, `off`, `blocked`, `attention`, for groups `answering`, `off`, `attention`; `limit` defaults to 50, at most 200; `cursor` is the opaque `next` of the previous page — a keyset position in the directory's stable order (owner first, recorded, newest activity, name, key), so rows arriving between pages never shift what a page showed; a malformed kind, filter, cursor, or limit is `400 invalid_query`. `matched` counts this kind under `q`+`filter`; `counts` is the unfiltered totals. `owner` is the owner's entry on every `kind=person` page, whatever `q`, `filter`, and `cursor` are, and `null` without an owner contact or on `kind=group`. A `DirectoryEntry` is `{ key, kind (person\|group), channels, name, nameSource?, externalId? (person), chatId? (group), identities?, sources, lastSeenAt?, status, statusReason, recorded, configured, enabled, contactId?, policy?, ceiling?, memberDefault?, participants?, updatedAt?, health, duplicates?, request? }` — `status` is the permission decision (`owner\|trusted\|guest\|blocked\|off\|custom` for a person, `contacts_only\|guests_allowed\|off` for a group), `health` the separate metadata badges (`unnamed\|lid_only\|duplicate\|not_joined\|stale\|model_missing`). A `ChannelCoverage` row per registered channel is `{ channel, connected, people ("address_book"\|"seen_only"), groups ("joined"\|"seen_only"), error?, strangerRule }`: Telegram can list nobody (a bot cannot enumerate users or chats), so it is always `seen_only`. A channel's trouble rides its coverage row — the endpoint is `200` — and a failure to read the stored records is the normal error. `configured` is true only for a record the owner saved: an imported record never opened is `false`, and unlinking its channel forgets it. **Visibility is not permission**: the directory never creates, enables, or merges a record; a discovered person with no record shows the decision the channel's stranger rule would make now, and a joined group with no record shows `off`/`not_added`. |
| `GET /api/contacts/directory/entry?key=` | One directory entry's own page — `{ entry: DirectoryEntry, duplicates: [DirectoryEntry], coverage: [ChannelCoverage] }` — with the `duplicates` keys resolved to the entries they name (still-existing ones only, `[]` when none), so the page can offer a merge. A missing `key` is `400`; a key the projection does not hold is `404`. |
| `GET /api/contact-rules/{channel}` · `PUT /api/contact-rules/{channel}` | `{ channel, unknownSender, intake, replies }`. `unknownSender` is what a direct chat from someone who is not a contact gets: `refuse` (the default), `ask`, or `guest`. `intake` is what a message that arrives while the room's turn runs does (ADR-0015 §7): `queue` (the default) makes every message its own durable input run in order; `steer` lets an eligible plain-text message (no files, no references) fold into the running turn at its next safe point. `replies` is what a chat gets back from a turn it started (ADR-0015 §9): `final` (the default) sends the text the turn closes with; `progress` also sends the answer text the assistant writes before each tool call, plan, approval, question, file, or folded message, as text and to that chat only. A turn whose reply the guard checks sends its final reply only, whatever the setting. The PUT body carries any of `unknownSender`, `intake`, and `replies` — each present field is applied on its own and at least one is required (`400` when none, or when a value is unknown) — and answers the full stored `{ channel, unknownSender, intake, replies }`. A `steer` fold is the running turn's call, not the transport's: the sender's own access must cover the turn's, the sender must carry no daily quota, the turn must not be input-denied, and the sender's input checkpoint (when on) must allow the text; anything refused waits in the queue as its own input, exactly once. |
| `GET /api/contact-requests` · `DELETE /api/contact-requests?channel=&externalId=` | Senders recently turned away, newest first (the newest 200 are kept) — `{ "items": [{ channel, externalId, chatId, name, group, firstAt, lastAt, count }] }`; `chatId` names the group for a group message. `DELETE` forgets every request of that identity. |
| `GET /api/telemetry/usage?range=&runtime=&runtimeId=&model=&service=&purpose=&conversation=` | Model-call usage over `range` (`24h`/`7d`/`30d`/`90d`, default `7d`; anything else `400`) — `{ range, from, to, bucket ("hour" for 24h, else "day"), zone, buckets[] (every bucket start the window touches, local-zone times), totals: T, previous: T (the equal window before), series: [{ at, runtime, runtimeId, model, service, …T }], models: [{ runtime, runtimeId, model, service, …T }] (by total tokens), purposes: [{ purpose, …T }] (by requests), threads: [{ conversationId, title, deleted, …T }] (top 10) }`. `T` is `{ requests, failed, input, cacheRead, cacheWrite, output, costUsd (null when nothing in the set was priced), pricedRequests, estimatedRequests, estimatedCostUsd, images, characters, seconds, searches, avgDurationMs, avgTtftMs }`; `input` is uncached. `output` sums every row's count, so it includes the estimated counts of ACP agent rows (see `/api/telemetry/calls`); `costUsd` sums every row's cost too — an agent row's is the agent-reported per-turn cost in USD, null when the agent reports none. A call whose provider or agent reported no price gets a cost estimated from a public price list: a text call from OpenRouter's, every other kind from LiteLLM's. The model is matched by name without its vendor prefix, effort or tier markers (`-high`, `-free`, …), release date, and the packaging of a local copy (`llama3.1:8b`, `Qwen3-8B-Q4_K_M.gguf`); a name that fits two prices, or none, stays unpriced. A call on a ChatGPT plan is priced at API rates and always counts as an estimate, because the plan bills flat; a model on this machine is priced as its public namesake. `estimatedRequests` counts the estimated calls and `estimatedCostUsd` is their part of `costUsd`. A text model on an OpenRouter provider without a price there is never estimated. `images`, `characters`, `seconds`, and `searches` sum what media, rerank, and search calls counted besides tokens. A room that no longer exists reads `deleted: true`, `title: ""`. `service` is the billing service the call's provider endpoint belonged to at dispatch — `openai_api`, `chatgpt_plan`, `other`, or `unknown` for agent calls and rows written before migration 0089 — so one provider id and model never merge a ChatGPT-plan row into an OpenAI-API one after the endpoint is edited; it is part of every model group's and series row's identity, and the optional `service` query filter narrows to one value (`unknown`, `openai_api`, `chatgpt_plan`, `other`; anything else `400`). `models` is capped at the 50 model groups with the most total tokens; the rest are folded into `modelsOther`, present only when some were folded, with the same numeric fields summed and a `count` of the folded models. `GET /api/telemetry/usage/models?range=&q=&offset=&limit=` pages every model group with calls in the range (limit default 50, at most 200) and answers `{data, total, offset, limit}`; `q` matches every whitespace-separated word against the model id or provider name, case-insensitively, and each row carries `service` like the report's `models`. `series` keeps the 50 models with the most total tokens per bucket and folds the rest into one `other` entry per bucket, present only when something was folded. |
| `GET /api/telemetry/calls?range=&before=&limit=&runtime=&runtimeId=&model=&service=&purpose=&conversation=&status=` | Recorded model calls in `range`, newest first — `{ calls: [{ id, at, conversationId, title, deleted, runtime, runtimeId, model, service, purpose, stream, failed, statusCode, errorKind, error, finishReason, input, cacheRead, cacheWrite, output, mediaInput, images, characters, seconds, searches, resolution, rawUsage, outputEstimated, modelMs, costUsd, costEstimated, durationMs, ttftMs, requestBytes, messages, tools, toolSchemaBytes }], next }`. `service` is the billing service captured at dispatch (`openai_api`, `chatgpt_plan`, `other`, `unknown` for agent calls and pre-0089 rows) and filters like the other identity fields; bad values are `400`. `at` is the attempt start. For `runtime: agent`, `model` is the model the agent reports it served the turn with (`_meta.quota.model_usage`; of several, the one with the most tokens among those matching the picked name), or the picked model when the agent reports none or the turn failed. For `runtime: harness`, `durationMs` is one provider HTTP request; for `runtime: agent`, it is the full ACP turn and includes local tools and waits such as `sidekick_wait`. `ttftMs` is the first provider stream payload time for harness streams, and for an agent row the prompt write to the agent's first activity (which may be a tool call, not text); a unary harness request has none. `outputEstimated` marks an agent row's `output` as an estimate — about four characters per token of the reasoning, tool input, and answer it streamed, used only when the agent reported no usage. `modelMs` is the time the model had the work, and `output / modelMs` is the row's speed: the whole request for a harness row, the turn less its tool runs and owner waits for an agent row (printed `~x tok/s` in the WebUI). It is `0`, and no speed shows, for an agent row written before migration 0082 and for one whose reported `output` covers only part of the turn. `rawUsage` is always an object `{ input, cacheRead, cacheWrite, cacheCreationInput, output, total }`: each counter is the latest integer the runtime reported on the wire, or null when that counter was not reported (including rows written before migration 0080). A numeric `0` is a reported zero, not an omission. Raw output and total are recorded for ACP turns and for media, embedding, rerank, and search calls. These raw counters never change the normalized `input`, `cacheRead`, `cacheWrite`, or `output` totals and are not summed across wire snapshots. `costUsd` is what the provider reported or its own price for the model times the usage, or for an agent row the agent-reported per-turn cost in USD — an estimate when nobody gave a price or the call ran on a ChatGPT plan (`costEstimated: true`), or null when no public list names the model. An agent row that reported its input but not its output is estimated with its estimated output. For an agent row whose agent is Devin, `input`, `cacheRead`, `cacheWrite`, and `output` come from ACP `PromptResponse.usage`, which covers only the prompt turn's last model request — a turn that ran several requests is undercounted — and Devin reports no cost, so its `costUsd` is an estimate over those counts or null. `limit` defaults to 50, at most 200; `before` is a call id cursor (older rows); `next` is the last row's id on a full page, else `null`. `status=ok|error` filters failures. Bad `range`/`runtime`/`purpose`/`status`/`before`/`limit` are `400`. Image, video, speech, transcription, music, embedding, and rerank calls are recorded like chat calls, speech on this machine included (`runtimeId` `offline`). They carry the tokens the provider reported, and `images`, `characters`, `seconds`, or `searches` where it bills those; a counter it left out is 0 with a null `rawUsage`, never a guess. `mediaInput` is the image and audio part of `input`, `resolution` the size asked for. Their cost is the one the provider reported, else its own price, else the public estimate. A one-shot text task records its own `purpose`: `title`, `hello` (the setup wizard's model check), `commit_message`, `enhance`, `memory` (suggestions after a compaction and the nightly pass), and `agent_search` (one web search answered by the search agent of the `acp` backend, against the thread whose turn asked for it). `utility` is a call that carries no purpose, and every row a one-shot task recorded before migration 0091. |
| `GET /api/telemetry/server-log?level=&q=&before=&limit=` | The server's own slog records, newest first, from a 5000-entry in-memory ring (attr values redacted at capture) — `{ entries: [{ seq, at, level ("DEBUG"|"INFO"|"WARN"|"ERROR"), message, attrs: [{ key, value }] }], next, startedAt, capacity, counts: { debug, info, warn, error } }`. `level` (`debug`/`info`/`warn`/`error`, default `debug`) is a minimum; `q` is a case-insensitive substring over message and attrs; `before` is a seq cursor; `limit` defaults to 100, at most 500; `next` is the last entry's seq on a full page, else `null`. Counts are since process start and never decrement on ring overwrite. Times are RFC3339Nano. Bad params are `400`. |
| `GET /api/telemetry/diagnostics?kind=&q=&before=&limit=` | Diagnostic-log records (`<storage>/logs`, live file then sealed gzip archives), newest first — `{ entries: [{ at, kind, data }], next, kinds: [{ kind, count }] }`. `kind` matches exactly or as a prefix ending in `.` (e.g. `provider.`); `q` is a case-insensitive substring of the raw line; `before` is an RFC3339Nano cursor (strictly older); `limit` defaults to 100, at most 500; `next` is the last entry's timestamp on a full page, else `null`. `kinds` (every retained kind, count descending) rides only the first page (no `before`) and is `[]` after. `data` is the stored, scrubbed payload. Bad params are `400`. |
| `GET /api/telemetry/system` | Process + storage snapshot — `{ version, goVersion, os, arch, pid, startedAt, uptimeSec, goroutines, heapAlloc, heapInuse, sys, numGc, lastGc (null before the first GC), pauseTotalMs, storageDir, storageTotal, storage: [{ name, bytes, files }] (bytes descending), measuredAt }`. Storage groups top-level entries by directory name, with `nusashell.db*`→`database`, `whatsapp.db*`→`whatsapp`, `secrets.*`→`secrets`, and any other top-level file→`other`; symlinks are not followed. The storage walk is cached for 60 s; runtime stats are fresh. |
| `GET /api/leaderboard?tab=&q=&mapped=&tier=&sort=&offset=&limit=` | One page of the benchmark leaderboard — cache read only, never fetches upstream — `{ refreshing, sources: [{ id ("arena"), name, sourceUrl, fetchedAt (RFC3339 or null), upstreamDate, lastError, lastErrorAt (RFC3339 or null) }], tab, page: { offset, limit, total, hasMore }, counts: { mine, mapped, unmapped, arena }, models: [M], arena: [E] }`. LMArena is the only benchmark source, so `sources` always holds exactly its one record. `tab` is `mine` (default) or `arena`; anything else is `400`. `q` is case-insensitive — on `mine` it is split on whitespace and every word must appear in `modelName`, `modelId`, or `providerName`; on `arena` it is a substring of `modelDisplay` or `key`; empty is no filter. `mapped` is mine-only: `all` (default), `mapped` (the verdict matched an Arena entry), or `unmapped`; on `tab=arena` it must be empty or `all`, anything else is `400`. `tier` is mine-only and repeatable (`tier=frontier&tier=mid`); it matches any supplied verdict tier, in addition to `q` and `mapped`. Omit it to include all tiers. The only values are `frontier`, `mid`, `small`, and `unknown`; anything else (including empty) or any `tier` on Arena is `400`. `sort` is arena-only: `cache` (default, also when empty), `rating` (descending by numeric `score`), or `rating-asc` (ascending). Both rating sorts keep ties in cache order and apply to the matching rows before paging. Invalid `sort` or any `sort` on Mine is `400`. `offset` ≥ 0 (default 0), `limit` 1–200 (default 50). Mine rows run from the highest Arena rating to the lowest, rows without one last; ties and unrated rows are in provider, model, then effort order (default row first). `page.total` counts the filtered rows; `counts` ignores `q`, `mapped`, and `tier` — `mine` is every configured model row, `mapped`/`unmapped` split it, `arena` is every cache entry. `hasMore` is true while rows follow the page, and an `offset` past the end answers an empty page with `hasMore: false`. `models` carries the page on the mine tab and is `[]` on arena; `arena` carries the page on the arena tab and is `[]` on mine. `E` is `{ source ("arena"), modelDisplay, key, score, effort?, submitted?, ratingLower?, ratingUpper?, voteCount?, ambiguous? }` — one deduplicated row per (key, effort); `score` is the Arena rating; `effort` is the reasoning effort the upstream name stated (absent when unstated); `submitted` is the row's upstream publish date; `ratingLower`/`ratingUpper`/`voteCount` are Arena display metadata; `ambiguous` marks rows whose key is claimed by more than one display or duplicated upstream — they never match silently. `M` is one provider row — a model at one effort — `{ providerId, providerName, modelId, modelName, effort, tier, reason, source, score, matchedDisplay, arena, candidates }`: `effort` is `"default"` for the effort-unset row, else the effort level. `tier`/`reason`/`source`/`score`/`matchedDisplay` describe the deciding match — owner override first, then LMArena (key+effort match, or the owner's `leaderboard.aliases` pin on the exact upstream display for that row) — a match always gets a tier: a `leaderboard.thresholds.arena` bound that is not set is derived from the cached snapshot (`frontier` within 100 points of its best rating, `mid` within 200) — `reason` is `override`\|`arena`\|`unmatched`\|`not_fetched`\|`ambiguous_match`\|`alias_not_found`; an `override` still shows the Arena match's `score`/`source`/`matchedDisplay` when exactly one unambiguous match exists; `ambiguous_match` sets `source` to `arena` with `score`/`matchedDisplay` null and `candidates` listing every `E` it could have meant (`[]` on every other reason); `matchedDisplay` is the upstream display the deciding match used (null when none). `arena` is `{ rating, display, ratingLower, ratingUpper, voteCount }` or null — the Arena entry the verdict matched this row to (null when unmatched, ambiguous, or an override with several candidates); `ratingLower`/`ratingUpper`/`voteCount` are display-only and never feed `tier`. `arena` and `models` are always arrays (`[]` when empty). A cache read failure is the usual problem (`500`). For an aggregator provider, entries that share a `canonical` form one model: the mine rows are per provider, canonical model, and effort, so route and fast variants create no rows, and the `<providerId>:<canonical>[:<effort>]` override and alias keys address the canonical model; an id that does not parse as a variant keeps its own row. |
| `POST /api/leaderboard/refresh` | Starts a leaderboard refresh — LMArena fetched in the background and merged into the cache (a failed fetch keeps the previous rows and records `lastError`/`lastErrorAt`). Answers `202 { joined, refreshing }` immediately: `joined` is true when a refresh was already in flight and this call reused it. The outcome lands on `sources[0].lastError`/`fetchedAt` in the next `GET /api/leaderboard`. |
| `POST /api/channels/{name}/send` | One message the owner sends apart from any room (the CLI's `channel … send`): WhatsApp's send request (`target`, `type`, and the type's fields; files as base64 `data`, up to the channel file limit). Answers `{ "messageId" }`. A malformed request or a channel that is off or disconnected is `400`; a failure past that is `502`; channels without explicit sends `404`. |
| `GET /api/channels/{name}/user?id=` | A WhatsApp user's profile through the connection: `{ jid, found, user: { status, pictureId, devices, lid?, verifiedName? }, contact: { jid, firstName, fullName, pushName, businessName } }`. |
| `GET /api/channels/{name}/contacts?q=&page=&limit=` | Contacts the linked device synced whose JID or names contain `q`: `{ contacts: [contact…], page, hasMore }`. `limit` 1-500 (50). |
| `GET /api/channels/{name}/messages?q=&chat=&sender=&kind=&cursor=&limit=&raw=` | The channel's kept messages, newest first: `{ "data": [{ chat, chatName, id, sender, senderName, at, fromMe, group, text, receipt, explicit, raw?, media? }], "nextCursor" }`. `q` matches as one phrase (case-insensitive); `limit` 1-500 (50); `raw=1` adds the channel's own payload; `kind` (`image`, `video`, `audio`, `document`) keeps only messages carrying media of that kind, their own or quoted — any other value is `400`. `media` appears only on a message that carries or quotes media: one `{ mediaId, kind, mediaType?, quoted? }` per payload, own first — `mediaId` is the id a media download resolves, `quoted` marks a payload the message quotes rather than carries. Only WhatsApp keeps messages. |
| `GET /api/channels/{name}/media?chat=&id=` | The first media payload of one kept WhatsApp message, downloaded through the running connection and returned as bytes (the server keeps no copy). Headers: the payload's content type, `Content-Disposition: attachment` with the resolved file name, and `X-Content-Sha256` (lowercase hex of the body). Missing `chat`/`id` is `400` before the channel is resolved; an unknown channel is `404`; a channel without media download is `404`; no archive row or no media is `404`; a bad chat JID is `400`; expired WhatsApp media is `410`; over 25 MB is `413`; a disconnected channel/archive is `503`; another download failure is `502`. |
| `GET /api/channels/{name}/picture?chat=&full=` | A chat's profile picture — user (`…@s.whatsapp.net`), LID (`…@lid`), or group (`…@g.us`) JID — downloaded on demand through the running connection and returned as bytes (the server keeps no copy and never exposes the signed URL it fetched). Headers: the picture's content type, `Content-Disposition: attachment` with the file name, and `X-Content-Sha256` (lowercase hex of the body). `full=1` (or `true`) asks for the full image; anything else is the preview. Missing `chat` or a bad JID is `400`; a channel without picture download is `404`; no picture set is `404`; a picture hidden by privacy settings is `403`; over 5 MB is `413`; a disconnected channel is `503`; another failure is `502`. |
| `GET /api/chats?q=&offset=&limit=` · `?key=<key>` | One page of the chats a room may send a result to, in the links shape. `q`: every whitespace-separated word must appear in the chat's name, chat id, or channel, case-insensitively. `offset`/`limit` page with the conversations list's page meta (`limit` default 30, max 100). `key` answers the single chat with that key (`data` has 0 or 1 items) and does not combine with `q`, `offset`, or `limit` (`400`). |
| `GET /api/automations` | `{ "data": [automation…], "timezone", "sandbox" }` — `timezone` is the server's, the default for new schedules; `sandbox` is `{available, reason?}`, whether this host can confine a sandboxed run and why not when it cannot. An automation: `id`, `name`, `prompt`, `agentId`, `providerId` + `modelId`, or `fusionId` (the three runtime forms exclude each other), `schedule` (`once` with `runAt`, `cron` with `cron`, or `webhook`), `timezone` (IANA), webhook `events` and `webhookPath`, `thread` (`new` or `same`), `conversationId` (the kept thread of a `same` automation), `projectId`, `notify` (`{channel, chatId, thread}`), `next` (the automation a successful run chains into), `gate` (`{when}` — `always` or `changed`; absent means `always`), `quiet`, `check` (`{kind, target, when, pattern}`; absent when the automation has none) with its read-only `checkState` (`{status, detail, checkedAt}`; `status` is `new`, `idle` — nothing to do at the last look, `started` — it started a run, or `broken` — it could not look, with the reason in `detail`), `expiresAt`, `enabled`, `expired`, `nextRunAt`, `lastRun`, `sandboxed`, `createdAt`, `updatedAt`. |
| `GET /api/automations/{id}` | One automation (without `lastRun`). |
| `POST /api/automations` | Body `{name, prompt, agentId, providerId, modelId, fusionId, schedule, runAt, cron, timezone, events, thread, projectId, notify, next, gate, quiet, sandboxed, check, expiresAt, enabled}`; times are RFC 3339, an empty `timezone` takes the server's, `thread` defaults to `new`, `enabled` to `true`. The runtime is exactly one of `agentId`, `providerId` + `modelId`, or `fusionId` — mixing them is `400`. A `fusionId` run leads that fusion: the run's thread starts on the fusion's lead (the sidekick starts lazily on first use), a fusion that no longer exists fails the run naming the id, and changing the runtime — fusion included — starts a new kept thread. `events` is a webhook-only filter of up to 20 `event` or `event.action` names; empty takes every event. `next` chains a successful run's final reply into that automation — a cycle or a chain deeper than five is `400` naming the cycle or depth. `gate.when` is `always` or `changed`; `changed` compares the reply's normalized hash with the previous completed run's and, on a match, suppresses only the chat notification and the chain — the run still completes and is marked `skipped`. `quiet` sends no chat message on success; a failed run still notifies. `sandboxed` (default `false`) confines every run to the project's folders (ADR-0019 §8): it needs `projectId` and a harness runtime — an agent or fusion is `400` — a host that cannot confine answers `409 sandbox_unavailable` with the reason, and flipping it in either direction starts a new kept thread so confined and unconfined history never share a room. Each run's room carries `sandboxed: true` on its projection: file tools and `exec` reach only the project's folders behind a private per-room folder, the network stays open, and browser, computer use, plugins, MCP servers, memory, skills, board, other conversations, and agent or fusion runtimes are neither offered nor executed; the owner writing in that thread by hand is confined the same way, a move to an agent, a fusion, or another project answers `409 room_sandboxed`, the mark never comes off, and fork, import, resume, and retry carry it. `check` belongs to a `cron` automation only and runs before the model when a firing is due: `kind` `tcp` (`target` is `host:port`) or `url` (an http or https address, GET, redirects not followed), `when` `change`, `match` with a `pattern` (regular expression), or `fail`. When the condition does not hold, or the check cannot tell, the firing passes without a run, a history row, a chat message, or a chain. `change` starts a run when no earlier answer was handled, and an answer counts as handled only after its run completes. The check's output, at most 16 KiB, joins the run's message as outside data. `POST /api/automations/{id}/runs` and a chained start skip the check. An absent or `null` `check` means none. An invalid cron or zone, a one-time moment more than a minute past, a past expiry, or an unknown project is `400`. `201` with the automation. |
| `PUT /api/automations/{id}` | Full edit with the same body plus `updatedAt` from the automation the edit started from (required, `400` without it); an automation the owner saved since answers `409` (a firing does not change `updatedAt`). An absent `enabled` keeps the automation paused or active; an unchanged schedule keeps its next run. |
| `PATCH /api/automations/{id}` | Pause or resume — body `{enabled}`. Resuming a repeating schedule plans from now; firings missed while paused do not run. |
| `DELETE /api/automations/{id}` | Removes the automation and its run history; the threads its runs wrote stay. `204`. |
| `GET /api/automations/{id}/runs` | The 50 most recent runs (100 are kept), newest first — `{ "data": [{ id, scheduledAt, startedAt, endedAt, conversationId, event, status, note, quiet, skipped, causeRunId, nextRunId }] }`; `event` names the webhook event that fired the run and is absent on scheduled/manual runs; `status` is `running`, `completed`, `failed`, `cancelled`, or `interrupted` (the server stopped during the run). `quiet` marks a run of a quiet automation, `skipped` a completed run whose effect the `changed` gate suppressed, and `causeRunId`/`nextRunId` link a chain's runs to each other. |
| `POST /api/automations/{id}/runs` | Run now: starts one run without moving the schedule. `202` with the run (`running`); `409` while a run of the automation is still going, `503` while the server shuts down. |
| `POST /api/automations/{id}/test` | Sends a test message to the automation's result chat. `204`; `400` when it has none, `503` when channels are unavailable. |
| `GET /api/automations/{id}/webhook-secret` · `POST /api/automations/{id}/webhook-secret` | Owner-facing webhook secret management. `GET` answers `200 {"secret":"…"}` (minting the vault entry when it is missing); `POST` rotates it and answers the same shape. A non-webhook automation is `400`. |
| `POST /api/hooks/{id}` | Webhook ingress, outside the login cookie/CSRF and Host/Origin envelope and authenticated per delivery by the automation's secret: GitHub `X-Hub-Signature-256` (`sha256=` + hex HMAC-SHA256 of the raw body), GitLab `X-Gitlab-Token`, or `Authorization: Bearer <secret>`; query-string tokens are not accepted. The event name comes from `X-GitHub-Event`, GitLab payload `object_kind`/header, `X-Event-Type`, or payload `type`/`event`; action from payload `action` or `object_attributes.action`; delivery id from the platforms' delivery headers, `Idempotency-Key`, or `X-Request-Id` (200 bytes maximum). `202 {"status":"started","runId"}` when a run starts; `200 {"status":"ignored","reason"}` when paused, expired, or outside the filter. GitHub `ping` is ignored with `200 {"status":"ignored","reason":"ping"}` before any lookup. Unknown/non-webhook/missing-secret/failed-auth all share `404` with detail `no such hook`; over 1 MiB is `413 payload_too_large`; more than three concurrent runs is `429` and records a dropped failed run; shutdown is `503`. |
| `GET /api/notifications` | Desktop notifications on the server's machine — `{ enabled, available, backend, reason?, sidekick, categories: [{id, on}] }`; `reason` says why they cannot show (for example a headless host), `sidekick` is `notifications.sidekick`, and `categories` lists every notifiable event with its effective state under `notifications.events`. |
| `POST /api/notifications/test` | Shows a test notification whatever `notifications.desktop` says. `204`; `409` when unavailable, `502` when the backend failed. |
| `GET /api/profile` · `PUT /api/profile` | The owner's profile — `{user, soul, dir, clipped[], maxBytes}`: `user.md` (who the owner is) and `soul.md` (the assistant they want), kept beside the config file. `PUT` changes the fields given (absent keeps, `""` empties and removes the file); text is trimmed, and one over `maxBytes` (8 KiB) is `400`. See [Owner profile](#owner-profile). |
| `GET /api/boss` | NusaBoss status — `BossStatus`: `conversationId`, `workspace`, optional `workspaceError`, `heartbeat{on,interval,lastAt?,lastOutcome?,lastError?,nextAt?}`, `enabled`, `incidents[]`, `deliveries[]`, `sources[]`. See [NusaBoss](#nusaboss). |
| `POST /api/boss/heartbeat` | Run one heartbeat now ("Check now"). Answers `{delivery, status}` with `delivery` `turn` or `dropped` (busy — never queued) and the status after the tick. |
| `GET /api/boss/watchers/catalog` | The code-declared safe check catalog (`{data: BossWatcherCheck[]}`); V1 returns only `tcp` and `url`. |
| `GET /api/boss/watchers` · `POST /api/boss/watchers` | List the owner's watchers (`{data: BossWatcher[]}`) · add one (`BossWatcherCreate`; `name`, `check`, `target` required; `check` is `tcp` or `url`) → `201 BossWatcher`. See [Watchers](#nusaboss). |
| `GET` · `PATCH` · `DELETE /api/boss/watchers/{ref}` | One watcher by id or name · edit (`BossWatcherInput`, only the fields given) · delete (`204`, closes its incidents). Legacy `command` records are read/delete only. |
| `POST /api/boss/watchers/{ref}/run` | Run its check now and answer the watcher after the run; `409` while it already runs or the record is unsupported. |
| `POST /api/boss/deliveries/{id}/dismiss` | Drop one tracked report delivery (`204`); unknown id `404`. |
| `POST /api/boss/events` | Report a system event (or close one with `resolved: true`). Body `{key?, source?, severity?, title?, body?, resolved?}`. `200 {delivery:"resolved"}` when closed; `202 {delivery}` with `turn`, `steer`, `after_prompt`, `queued`, or `coalesced` when accepted. |
| `GET /api/conversations/{id}/browser` | The thread's browser — `{ open: false }`, or `{ open: true, native: boolean, agentOpened?, page: { url, title, width, height, loading, canGoBack, canGoForward, stopped?, error?, pendingUrl?, file? }, device: { preset, width, height, dpr, mobile, touch, userAgent? }, lease: { controller?, agentLock }, profile, tabs, loginOffer? }`. `tabs` lists every tab, one entry included, with the current one marked `active`; each entry's `loading` says its page is still loading, and each entry may carry `file` — the local path the tab shows when it is a document, the same `file` `page` carries for the active tab; both are absent on an ordinary page. `loginOffer` is `{ id, origin, username }` — a login the page just submitted, waiting for the owner's save or dismiss, the same object the live view's `state` frame carries — absent when none waits, in both modes; answer it with `POST …/browser/login-offer`. `page.error {url, code}` says the page failed to load: `url` is the address that failed — an address bar shows it in place of `page.url`, which may be the browser's own error page — and `code` is Chromium's error name without `net::`, for example `ERR_NAME_NOT_RESOLVED`. It is absent when the page loaded and stays until another page replaces the failed one; a canceled load is not an error. `page.pendingUrl` is the address a tab still on its blank page was asked to load — an address bar or tab label shows it while `page.url` is still `about:blank`; it stays after a stop (a reload loads it) and is gone once any page commits, including an error page. It is display state only: nothing security-related reads it. `page.canGoBack` and `page.canGoForward` say whether the tab has history in that direction. `native` is `true` while a desktop bridge lease answers; then the desktop shell shows the active tab in the Browser panel. While a lease is live `page` and `device` are the live values the bridge reports for the current tab (`state`, bounded 2 s; a failure answers the fixed `502` problem), `lease.agentLock` is the room's lock, `profile` is the current tab's profile name, `annotation {armed, pick?{epoch, x, y, seq, kind, width?, height?}}` reports the annotate mode (below). On a desktop native tab, `annotation.result` `{epoch, seq, action, comment, screenshot}` is the comment the owner submitted in the page's annotate card (`action` `add` or `cancel`); it is absent when none is pending, and no remembered page state is returned; `certificate` `{host, code}` is the current tab's untrusted certificate that stopped its last load, absent when none, desktop-native only; `authPrompt` `{id, origin, realm}` is a sign-in the current tab waits on, absent when none, in both modes. `agentOpened` is `true` while the active tab is still the foreground page NusaShell opened for the thread's agent — a local server the turn started, or the single document it produced; it clears when the owner navigates or switches tabs, and is absent otherwise. `page.stopped` (and a tab entry's own `stopped`) marks a page whose local server stopped listening; it clears when the port listens again. The whole behavior is [ADR-0025](../adr/0025-agent-pages.md). See [Desktop native browser](#desktop-native-browser). |
| `POST /api/conversations/{id}/browser` | Opens the thread's browser for its owner, body `{url}` — on that address when one is given, a blank tab otherwise — and answers as the status read does; with a `url` it returns as soon as the load has started — `page.loading` and the tab's `loading` still true — rather than when the page finishes, so a slow page never holds up the next address. The owner can enter a domain or IP without a scheme for direct navigation over `https://`, or over `http://` for `localhost`, loopback/private/link-local IPs, and `.local`/`.lan` domains. Other input searches Google. Include `http://` or `https://` to open a single-label Docker hostname directly. Malformed explicit HTTP(S) addresses and other `scheme://` addresses are `400` before a browser starts. The agent's browser tools still take addresses and open the same session. An address that fails to load is still `200`, with `page.error` in the answer. When no Chrome or Chromium can be found the call fails; `GET /api/browser/install` says how to get one. While a desktop bridge lease is live the same address-bar rules apply, but `url` may not carry credentials or be `about:blank` — it navigates the current tab or opens one, and an empty body shows the current tab, or opens a blank one when none is open; see [Desktop native browser](#desktop-native-browser). |
| `POST /api/conversations/{conversationId}/browser/history` | Steps the current tab's history one entry — body `{"delta": -1 \| 1}` — and answers as the status read does. Any other delta `400 invalid_argument` (`browser history delta must be -1 or 1`); no entry to move to answers the status unchanged. With no browser open it answers `409 conflict` (`the thread has no browser open`); a native room with no tab answers `404 not_found` (`the desktop browser preview has no open tab`). |
| `POST /api/conversations/{conversationId}/browser/reload` | Reloads the current tab; answers as the status read does, without waiting for the page to load. The body is optional: `{ "hard": true }` bypasses the browser cache, so the page refetches its assets; cookies, storage, and the profile stay. An unknown field is `400 invalid_argument`. With no browser open it answers `409 conflict` (`the thread has no browser open`); a native room with no tab answers `404 not_found`. |
| `POST /api/conversations/{conversationId}/browser/stop` | Stops the current tab's load and closes an open sign-in prompt; answers as the status read does. With no browser open it answers `409 conflict` (`the thread has no browser open`); a native room with no tab answers `404 not_found`. |
| `PUT /api/conversations/{conversationId}/browser/device` | Applies a device preset — body `{"preset": "responsive" \| "desktop" \| "mobile" \| "tablet"}` (`custom` refused) — the same preset the live view's `emulate` frame applies; answers as the status read does. Anything else `400 invalid_argument` (`browser device preset is not one of responsive, desktop, mobile, tablet`). With no browser open it answers `409 conflict` (`the thread has no browser open`); a native room with no tab answers `404 not_found`. |
| `PUT /api/conversations/{conversationId}/browser/zoom` | Sets the page zoom — body `{ "percent" }`, 50 to 200 — and answers as the status read does. `device.zoom` carries it, absent at 100. The device keeps its `width` and `height`, which are the picture's size; the page lays out on fewer or more CSS px, and `page.width` and `page.height` are that viewport. Zoom belongs to the device: a new tab takes it over, and a preset or an agent's explicit viewport brings it back to 100. Another percent is `400`; with no browser open `409`. |
| `POST /api/conversations/{conversationId}/browser/find` | Finds text in the page and marks its matches there — body `{ "query", "step" }`, `query` at most 200 characters, `step` `1` for the next match, `-1` for the previous, `0` to stay — and answers `{ "matches", "active" }`: how many there are, counted up to 1000, and which one is current, from 1. The search ignores case, takes any run of white space as one space, reads only visible text, and does not look inside form fields or iframes. The current match is scrolled into view. An empty `query` removes the marks. It needs no input lease and changes nothing in the page's document. |
| `GET /api/conversations/{id}/browser/ws` | Live view WebSocket (same Origin rule as `/api/ws`; `404` before the upgrade when no session runs — watching never starts one). The server sends `{type:"hello", viewer}`, `{type:"state", page, device, lease, profile, tabs, agentOpened?, agentPointer?}` when the state changes (`page.loading` is the main frame loading; a failed load arrives as `page.error`, like the status read; `agentPointer {x, y, action, seq}` is where the agent last acted — `click`, `hover`, or `scroll` — sent just before it acts; `seq` grows with each action) (slow viewers may skip intermediate snapshots; `device.preset` is `responsive`, `desktop`, `mobile`, `tablet`, or `custom`), binary JPEG frames (a screenshot first), `{type:"refused", message}`, `{type:"keyboard", editable}` after a touch, and `{type:"closed"}`. The viewer sends `takeover` / `release`, then while it holds the lease (and the agent has not locked input): `move {x,y,buttons}`, `down`/`up`/`click {x,y,button,clickCount}`, `wheel {x,y,deltaX,deltaY}`, `touch {phase,x,y}`, `key {key,modifiers}`, `text {text}`, `paste_files {files:[{name,mime,data}]}` (`data` base64; at most 4 files and 20 MB before encoding), `navigate {url}` (same address-or-search rules as the status POST), `back`, `forward`, `reload {hard?}` (`hard: true` bypasses the browser cache), `stop`, `emulate {preset}` (`responsive`, `desktop`, `mobile`, or `tablet`). A tab showing a document the owner has unsaved edits in is never navigated in place: `navigate` opens a new tab instead, and `back`, `forward`, and `reload` answer `{type:"refused"}` — "This tab has unsaved edits by the owner. Use another tab, or ask the owner to save." — while the owner's own tab close stays allowed (the agent's `browser_tabs close` of that tab and `browser_close` while any tab is dirty refuse with the same text as a `409 unsaved_edits`). Separately, `fit {width,height}` sizes a responsive tab to the sender's pane: it needs no lease — a watching pane reports while no other viewer drives, and the driver, if any, owns the size. Coordinates are CSS pixels of the emulated viewport. A viewer that disconnects releases the lease. While a desktop bridge lease is live there is no live view: the upgrade is refused with the classified problem (`501 not_implemented`) before it starts; see [Desktop native browser](#desktop-native-browser). |
| `POST /api/conversations/{id}/browser/annotate` | Marks the live page for the next message: body `{kind, x, y, width, height, marker}` — `element` (default) at `x,y`, `region` with a positive size, or `page`; coordinates are CSS pixels of the emulated viewport and `marker` is the badge number (≥1). Paints the badge, keeps a full-viewport PNG with it as an upload, removes the badge, and answers `201 { pickId, marker, descriptor, upload }`. The descriptor holds the selector, tag, role, accessible name, text, opening tag, rect, frame path, page URL and title, viewport, scroll, and resolved style. No element at the point `422`; another mark in flight `409`; no running session `409`. `turn.send` names the pick in `payload.annotations`. |
| `POST /api/conversations/{id}/browser/annotate/preview` · `…/annotate/clear` | The element under `{x, y}` for a hover outline — `{ missed, skipped?, rect?, tagName?, name?, selector? }` (`skipped` while a mark is in flight) — and removing a badge left on the page (`204`). |
| `PUT /api/conversations/{id}/browser/annotate/mode` | Arms or disarms the native in-page pick listener — strict body `{"armed": true, "theme": "dark" | "light"}` or `{"armed": false}` (`400` for anything else); the page's comment card and hover label use that theme, answers as the status read does with `annotation` included. While a lease is live the listener is a capture-phase pointer-and-click handler installed on the current tab: hovering outlines the element under the pointer, a click is swallowed before the page sees it and recorded as an `element` pick, and a drag past 4 px is recorded as a `region` pick — `annotation.pick {epoch, x, y, seq, kind, width?, height?}` in viewport CSS pixels (`width`/`height` only on a region), which the annotate routes then consume like viewer coordinates. `epoch` identifies the picker install and `seq` grows per pick inside it, so the `(epoch, seq)` pair — carried by `annotation.result` too — names one pick across a re-arm or navigation. The listener does not survive navigation — the next status read re-installs it while the room stays armed. Without a live lease `409 conflict` (`annotate mode is driven by the live view outside Desktop` — the chromedp view drives picks itself); a native room with no tab `404 not_found`. |
| `GET /api/browser/profiles` | The browser profiles — `{ "data": [{ name, settings, running, tabs, notApplied }] }`, the default one first. `settings` is the profile's `BrowserProfileSettings` (exec, window, userAgent, locale, timezone, proxy, extensions, args, headers, and the import `source` when imported); `notApplied` is always present and names the settings fields this runtime cannot apply — empty under chromedp, and under a live Desktop lease `exec`, `window`, and `args` plus any extension path the Desktop could not load (not a directory, or no `manifest.json`), reported after the profile's tabs first opened. Without a lease `running` is its browser process being up and `tabs` the threads' tabs open in it; under a lease `running` means at least one native tab of the profile is open now and `tabs` counts the distinct threads holding one. |
| `PUT /api/browser/profiles/{name}` | Replace a profile's settings (`BrowserProfileSettings`; `400` naming the field that is invalid, including a switch NusaShell owns). The import `source` is kept from the stored settings. Settings apply on the profile's next browser start — under a live Desktop lease, when a tab of the profile next opens; `POST …/restart` applies them to a running one. Answers `{data: BrowserProfile}`. |
| `POST /api/browser/profiles/{name}/restart` | Closes the tabs in the profile and stops its browser gracefully (`204`; a stopped one is a no-op). Under a live Desktop lease it closes the profile's native tabs in every thread instead; the next open applies the settings again. |
| `DELETE /api/browser/profiles/{name}` | Stops the profile's browser, removes its folder (cookies, storage, settings), forgets its saved logins, and purges its address-bar history (`204`). The default profile cannot be deleted (`400`). Under a live Desktop lease it first closes the profile's native tabs in every thread and clears the partition's storage (cookies, local and session storage, caches); the partition folder itself stays on disk because Electron cannot delete a live partition. |
| `GET /api/browser/import-sources` | The browser profiles on this host that can be imported — `{ "data": [{ kind, browser, label, userDataDir, profile?, exec?, running }] }`. Under a live Desktop lease it answers `501 not_implemented` — `importing a browser profile is not available while the desktop browser is attached`. |
| `POST /api/browser/imports` | Create or replace (`replace: true`) a profile from one of those sources: body `BrowserImportRequest` — `{ name, kind, browser?, userDataDir, profile?, exec?, replace? }`. Answers `{data: { profile, copiedBytes?, cookies?, skipped?, warnings? }}`. `409` when the profile exists and `replace` is not set; a source inside the NusaShell profile folder is `400`. Chromium profiles are copied; a Firefox profile contributes its cookies only. Under a live Desktop lease it answers the same `501 not_implemented` as the sources list. |
| `GET /api/conversations/{conversationId}/browser/tabs` | The thread's tabs in open order — `{ "data": [{ id, url, title, active, loading, icon? }] }`. `loading` is true while the tab's page is still loading. `icon` names the site's icon for the next route and is absent when the site has none. Ids are `t1`, `t2`, … unique while the thread's browser runs; at most 10 per thread. A page's popup becomes a tab and active; it is attached after the browser opened it, so its first request can leave before the opener's header rules, routes, and scripts reach it. While a desktop bridge lease is live the list is the bridge's tabs with the same shape; a popup there needs a click or key press in the page within the last 5 s and uses it up, so a page cannot open one by itself. |
| `GET /api/conversations/{conversationId}/browser/tabs/{tab}/icon/{icon}` | The image a tab's `icon` names, loaded through the tab's own browser profile; at most 256 KB, and its type is read from its bytes. An address answers the same image for as long as it answers (`Cache-Control: immutable`); once the tab shows another icon it is `404`. Served with `nosniff` and a sandboxing `Content-Security-Policy`. |
| `POST /api/conversations/{conversationId}/browser/tabs` | Opens a tab in the active tab's profile, body `{ "url"?, "path"?, "reuse"? }` — at most one of `url` or `path`; both is `400` "Send either a url or a path.", and neither opens a blank tab. It becomes active. With `reuse: true` and a `url` that a tab of the thread already holds — the page is there, failed there, is loading it, or was redirected from it — that tab becomes active and the answer is `200`; it is loaded again only if its load failed or was stopped. Query and fragment must match. Reuse needs no free slot, so it answers `200` even at the tab limit. A `path` — an absolute path, or one relative to the thread's primary folder — opens the file as a document instead: the tab already holding its view is selected, else a new tab opens (the current one is never navigated), and the answer is the same `201`/`200 {data: BrowserState}` shape, the tab's `file` naming the path. With no browser running it starts one and the tab is its first. The answer comes as soon as the load has started — the new tab's `loading` says it is still running — rather than when the page finishes. Answers `201 {data: BrowserState}`; a thread with 10 tabs is `409`. While a desktop bridge lease is live `url` follows the stricter native address rule, the response has no `image`, and `409` means Desktop holds as many tabs as it can. |
| `PUT /api/conversations/{conversationId}/browser/tabs/{tab}/active` | Makes a tab active; the live view follows it. Answers `{data: BrowserState}`. While a desktop bridge lease is live this shows the tab in the desktop window. While a lease is live the response has no `image`. |
| `DELETE /api/conversations/{conversationId}/browser/tabs/{tab}` | Closes a tab (`204`). The most recently active remaining tab becomes active; closing the last one ends the thread's browser. While a desktop bridge lease is live this closes the tab in the desktop window; an already-gone tab is `404`. |
| `PUT /api/conversations/{conversationId}/browser/profile` | Moves the thread's tab to another profile — body `{ "profile": "work" }` (empty is the default one). The page reloads there. Under a live Desktop lease the thread's native tab closes and reopens at the same URL in the target profile — the page reloads there; a thread with no tab only records the profile for its next open. Answers `{data: BrowserState}`, the same state the status read reports. |
| `GET /api/browser/history?q=&profile=&limit=` | Address-bar suggestions: pages the profile's tabs finished loading (http and https only) — `{ "data": [{ url, title, visits, visitedAt }] }`. An empty `q` is the most recent; otherwise every word must match the title or URL in any order. Pages starting with the full query (after the scheme and `www.` for URLs) come first, then the most visited, then the most recent. No `profile` is the default one; `limit` defaults to 8, at most 50. |
| `GET /api/conversations/{id}/browser/console` | What the open page logged and threw since it loaded, oldest first, at most the last 200 — `{ "data": [{ level, text, ts }] }` (`level` is `log`, `info`, `warn`, `error`, or `debug`; `ts` Unix ms). `404` when the thread's browser is not open; it never opens one. |
| `POST /api/conversations/{id}/browser/eval` | Runs the owner's JavaScript in the open page, awaiting a promise: body `{expression}`, answer `{ value }` (the value as JSON). Empty `400`; over 64 KB, or a value over 256 KB, `413`; a thrown error `422` with its message; no open browser `404`. |
| `GET /api/browser/install` | The browser executable: `{missing, execPath, verified, searched, platform, proot, unusable?: [{path, reason}], guide?, commands?: [string], methods: [{id, label, detail, needsRoot?, canRun, commands?: [string]}]}`. On Linux a browser counts only when it starts (`<path> --version` answers, or still runs at the 10 s timeout): a browser that was found and cannot start is listed in `unusable` with one plain line saying why — never as `execPath` — and `missing` stays `true` until one starts; a configured `browser.exec` is not skipped, only reported there. On macOS and Windows `--version` can open a window or hand over to the browser the owner is using, so a browser there counts by its presence and `verified` is `false` until NusaShell saw it start: in an install, in a thread, or in `nusashell browser status`. One that failed to start is listed in `unusable`, the next one found is used instead, and every read of this route asks it again. `verified` is always `true` on Linux. `canRun` says whether NusaShell can run the method here — root, or sudo without a password for exactly those steps; when `false`, `commands` is what an administrator runs. `guide` carries host advice with `commands` — on the RHEL family chromium is an EPEL package, and adding a repository is the administrator's choice, never something NusaShell does. The Chrome for Testing download is offered on linux/amd64 only where `/lib64/ld-linux-x86-64.so.2` exists, so a musl host is offered its package manager alone. |
| `POST /api/browser/install` | Body `{method}` from the offered ids; runs up to 15 minutes. `200` with `{execPath}` or `{error}`, plus `log` (the output's last 32 KB). Success is reported only after the executable started: with the check above on Linux, and on macOS and Windows with a headless launch on an empty profile, which shows no window and leaves the owner's browser alone. A method with `canRun: false` is refused `409 browser_install_manual`, the detail naming its commands. On a host whose `dnf` or `zypper` installs by capability the download first installs the system libraries `ldd` reports missing (`dnf install -y 'libnss3.so()(64bit)' …`), as part of that method; on an apt host it hands the archive's own `deb.deps` list to `apt-get update` and `apt-get satisfy -y --no-install-recommends '<expr>' …` (a missing `deb.deps` fails naming the libraries); a host that cannot run those steps is refused `409 browser_install_manual` with the commands. The apt method is not offered on Ubuntu, where apt's chromium is a snap stub. |
| `GET /api/conversations/{id}/browser/logins` · `GET /api/browser/logins?profile=` | Saved logins without passwords — for the page the thread's tab is on, or for a profile (all when empty): `{ "data": [{ id, profile, origin, username, updatedAt }] }`. The live view answers a save offer with `login {id, save, username?, password?}` and fills one with `autofill {id}` (needs the lease); the REST twins below serve the same decisions in both modes. |
| `POST /api/conversations/{id}/browser/login-offer` | The offer decision — body `{id, save, username?, password?}` (`id` 1–128 chars, `save` required, `username` ≤256, `password` ≤1024; unknown fields `400`). `save` true stores the login — the body fields override the captured values when present — `save` false dismisses; either way the answer is the browser status with `loginOffer` cleared. An unknown offer id is `404 not_found`. |
| `POST /api/conversations/{id}/browser/certificate` | Trusts the untrusted certificate that stopped the current tab's last load — body `{"host": "<1–253 chars>", "trust": true}`; `trust` must be `true`, anything else `400 invalid_argument` (`browser certificate trust must be true`). The desktop shell keeps the approval per profile, host, and certificate fingerprint, so a changed certificate on that host is untrusted again. It does not reload the tab. Answers the status read. No untrusted certificate pending for that host `409 conflict` (`the desktop browser has no untrusted certificate for that host on this tab`); a native room with no tab `404 not_found`; no desktop lease `501 not_implemented`. |
| `POST /api/conversations/{id}/browser/auth` | Answers the sign-in prompt the status read reports as `authPrompt` — body `{"id": "<1–128 chars>", "cancel"?: boolean, "loginId"?: "<≤128 chars>", "username"?: "<≤256 chars>", "password"?: "<≤1024 chars>", "save"?: boolean}`. Exactly one answer: `cancel: true` declines (the server's own 401 page shows); a saved `loginId` for the prompt's origin; or `username` and `password`. `save` stores the typed login for the prompt's origin before the answer; if the store refuses, `500` (`The login could not be saved: <reason>`) and the prompt stays open. Any other shape is `400 invalid_argument` naming the field. A saved login that does not exist `404 not_found` (`the saved login is not found`); one for another site `409 conflict` (`the saved login is for another site`). An id that is no longer open `409 conflict` (`the sign-in prompt is no longer open`). A native room with no tab, or a thread with no browser session, `404 not_found`. |
| `POST /api/conversations/{id}/browser/logins/{loginId}/autofill` | Fills the picked saved login into the page — no body (a stray body is `400 invalid_argument`). `200` answers the browser status; a page with no matching login form is `409` (`the page has no login form to fill`), a login not for this page is `409` (`that login is not for this page`), an unknown login id or a thread with no browser is `404`. Works in both modes. |
| `DELETE /api/browser/logins/{id}` | Removes a saved login and its password. `204`. |
| `DELETE /api/conversations/{id}/browser` | Ends the thread's browser session. `204`, also when none ran. While a desktop bridge lease is live this closes every native tab, best-effort. |
| `GET /api/mcp-runtime` | The model runtime's live MCP connection state for every loaded server, owner-configured and plugin-contributed: `{ "data": { "<serverName>": { "connected": bool, "starting"?: bool, "tools": number, "error"?: string, "errorKind"?: "unreachable" \| "unauthorized" \| "failed" } } }`. `errorKind` classifies the failure — the server did not answer (`unreachable`), refused the credentials (`unauthorized`, an HTTP 401/403), or failed another way (`failed`). A new or changed server is `starting` until its first connect ends; one that is neither connected, starting, nor in error has dropped and reconnects on its next tool call. This is runtime status only; management remains owner-only under `/api/mcp-servers`. |
| `GET /api/plugins` · `GET /api/plugins/{id}` | Installed plugins. List answers `{ "data": [plugin…] }`; one plugin answers the plugin projection: identity `name@marketplace`, `title` (the recommended catalog's display name, present only for built-in recommended plugins), manifest inventory, source, state, config rows, and MCP declarations with `runtimeName` for joining `/api/mcp-runtime`, `address` for remote servers, and `threadEnv` naming the environment variable a stdio server receives the conversation id in (one process per room; omitted otherwise). Sensitive config values never appear — sensitive rows carry only `set`. Non-sensitive rows may carry `default`; a config row's `missing` is the server-owned required-key verdict. A remote (`http`/`sse`) server's `address` is its launch URL with non-secret user-config values filled in and sensitive values rendered `•••` — the secret itself never appears, and `address` is omitted while required config is still missing. `components.missing` (always an array) lists component paths the manifest declares but the installed package does not contain, as `<key>: <declared path>` (`skills`, `commands`, `agents`, `hooks`, `mcpServers`) — for example `skills: ./skills` from a Git checkout whose skills are generated only into the published package. They are reported, never fatal. An MCP declaration's `needs` — `{command, tool?}` — is the program this machine lacks to start the server; `tool` is `node` or `uv` when NusaShell can offer to install it (`/api/plugin-tools`). `catalog`, for a plugin from an added marketplace, is what that marketplace says beside it: `limit`, `notes`, `updateTo` (the version an update brings), `removed` (why it was taken out), `gone` (no longer listed), and for a registry `ref` and `alert` (what it says against the installed version since). In an Agent Plugins package each `${NAME}` in a server's `env` or `headers` is a setting: one in a header is required, one that names a key, token, secret, or password is sensitive, and an unset one is not passed on. `program` reports the pinned program a builtin plugin's `nusashell` block declares (`state` `missing`/`installing`/`ready`/`unsupported`, pinned `version`, `license`, `homepage`, `size` in bytes for this machine's build, `installed` naming any staged version, download `received`/`total`/`phase` while installing, `error`, `checks` when the manifest declares a settings check, and `servers` — each stdio server's resolved `command`/`args` as the runtime will start them, `argsWhen` applied and sensitive config rendered `•••`; omitted while required config is still missing); `presets` carries the manifest's provider presets as data; `requiredWhen` lists the app block's conditional requirements (`{setting, requires}` — a setting required while a named boolean is on) so a client can show and require it before values are stored; `review` is the manifest's one-line note on what enabling costs; `accountScoped` marks a plugin that keeps named accounts instead of one config — its `config` rows are field definitions only (no stored values, no `missing`), `components.mcpServers` is empty because each ready account projects its own server through the accounts API, the program launch preview is not a singleton, and `hasReadyAccount` reports whether at least one account's stored password opens (enable requires it); a `nusashell` block on a non-builtin source is listed in `components.unsupported` and never honoured, and a block that fails validation surfaces as `problem`. `hooks` — present only when the package ships a hook file or inline hooks (ADR-0023 §9) — is `{state, digest, items, ignored, problem?}`: `state` is `off` (the owner allowed none), `allowed` (the answer's digest matches the package's files now), or `changed` (an answer exists but the files moved since); `digest` is the package's content digest now — sha256 over its files, with `.git` and `__pycache__` left out and `node_modules` counting as code the package ships; `items` lists the commands in event order in the same rows `GET /api/lifecycle-hooks` uses (each with `last`), `ignored` the parts kept but not used (each `where` starts with the document's path, or `manifest` for an inline document), and `problem` says why the hooks cannot run — a broken document, unreadable files, or none to run — with `state` `off`. |
| `POST /api/plugins` | Body either `{source}` for a direct install or `{marketplace, name}` for a marketplace entry. A `source` is `path`, `git`, or `npm`; an npm source names `package` and an exact `version`, is packed by the host `npm pack` with its bundled runtime, and runs no install script. `source` kind `builtin` is refused `400` — a builtin plugin is installed by marketplace and name. For a marketplace that is `live`, `name` is the entry's `ref`, and the body may add `version` (the release the owner read; the newest without it) and `acceptScan`: a release whose security scan is not clean is `409` code `plugin_scan_review`, with `scan`, `version`, and `ref` beside the detail, until `acceptScan` is true. One the registry withholds is `409` either way, and a download whose files differ from the registry's list is `409` code `plugin_package_changed`. `{marketplace, name}` resolves entries of stored marketplaces and of the embedded `nusashell-recommended`; an entry whose needs this machine does not meet (a missing program, or `systems` that excludes this OS) is `409` code `plugin_needs_program`, before any fetch. A plugin from a marketplace keeps the name its entry has there. An entry whose source states a `format` installs only as that kind of package: when the fetched commit has none the answer is `409` code `plugin_not_portable` and nothing is stored. `201` with the plugin. A direct `{source}` whose root holds a marketplace manifest (`.claude-plugin/marketplace.json`, `.agents/plugins/marketplace.json`, or `.cursor-plugin/marketplace.json`) and no plugin manifest is refused `409` with code `plugin_source_is_marketplace` — add it with `POST /api/plugin-marketplaces` and install its entries instead; a root with both manifests installs as a plugin. |
| `POST /api/plugins/{id}/enable` · `POST /api/plugins/{id}/disable` | Enable or disable. Enable answers `{view, mcpCommands, mcpAddresses}` — `mcpAddresses` lists each remote server's masked launch address as `{name, address}`; missing required config or a hydration problem is `409`. |
| `POST /api/plugins/{id}/update` | Re-fetch the stored source and answer `{view, upToDate}`. A source that now names another plugin is `409`. For a plugin installed from `nusashell-recommended`, an entry still in the catalog at the same origin is followed — including a moved pin — and an entry that disappeared is `409` ("… is no longer in the recommended list. The installed version keeps working."); an entry moved to another origin is not followed. Any other marketplace that pins commits is followed the same way: the entry's commit is the one an update installs, and an entry that was taken out or is no longer listed is `409`, with the catalog's reason when it gave one. A plugin from a registry moves to the newest version; one whose scan is not clean is `409` code `plugin_scan_review`, and the owner installs it by its `ref` with `acceptScan`. |
| `PATCH /api/plugins/{id}/config` | Body `{set:{key:value}, unset:[key]}`; answers the plugin. Values are validated against the manifest. Sensitive values enter only the secret store and never response bodies. When the plugin's `nusashell` block declares a `check` and an effective check setting changed, the pinned program proves the new values first: a refusal is `422` code `plugin_check_failed` — `detail` is the plain reason and the body carries `output`, the bounded, secret-masked program output (nothing is stored, vault included) — and a missing program is `409` code `plugin_program_missing`. While required settings are still missing the save goes through unchecked; the save that completes them runs the check. |
| `POST /api/plugins/{id}/program` | `202` with the plugin view. Starts the pinned program's download in the background for a builtin plugin whose `nusashell` block declares one; `program.state` in the view reports `installing` → `ready`, or `missing` with `program.error` after a failure. `400` when the plugin has no program block, `409` code `plugin_program_unsupported` on a platform with no pinned build. The program lives under `<storage>/plugins/programs/<plugin>/<version>/`, is excluded from backups, and is removed on uninstall. |
| `POST /api/plugins/{id}/hooks/allow` · `POST /api/plugins/{id}/hooks/block` | The owner's answer for a plugin's hooks (ADR-0023 §9). `allow` takes `{digest}` — the content digest the owner read the commands for (sha256 over the package's files; `.git` and `__pycache__` left out, `node_modules` counting) — and answers the plugin view; the answer holds for that content alone, so a later file change turns it to `changed` until the owner allows again. It works while the plugin is off: the hooks run when it is on. `409` code `plugin_hooks_none` (detail `This plugin has no hooks NusaShell can run.`) when the plugin has a hydration problem, a hooks problem, or no runnable hook; `409` code `plugin_hooks_changed` (detail `The plugin's files changed since you opened this. Read the commands again.`) when the digest is not the package's current one; `400` on an empty digest. `block` withdraws the answer, is idempotent, takes no body, and answers the plugin view. |
| `GET /api/plugins/{id}/accounts` · `POST /api/plugins/{id}/accounts` · `PATCH /api/plugins/{id}/accounts/{account}` · `DELETE /api/plugins/{id}/accounts/{account}` | The named accounts of an account-scoped plugin (`accountScoped` on the view — currently the built-in Email plugin). `GET` pages with `q` (case-insensitive match on the account id or its stored `address`), `limit` (default 25, capped at 100; `0` falls back to the default — unlimited reads are internal-only) and `offset` (both non-negative integers, else `400`), answering `{data:[account…], nextOffset?}`. Each account is `{id, state, runtimeName?, config}`: `state` is `needs_password`, `needs_setup`, or `ready` — `needs_setup` is a stored password whose settings are still incomplete (a migrated partial install), `runtimeName` — the per-account MCP server name, e.g. `email_work` — is present iff ready even while the plugin is disabled, and `config` rows are `PluginConfigRow`s carrying that account's stored non-sensitive values (sensitive rows carry only `set`). `POST` body `{id, set, password?}` creates an account (`201`); `PATCH` takes the same body minus `id` — a nonempty `id` is `400` — and answers `200`; `DELETE` answers `204`. The alias `id` is `^[a-z][a-z0-9_]{0,15}$`. `set` accepts only declared non-sensitive keys — the password travels only in its own write-only `password` field, never inside `set`, and no response body carries it. A `password` on create or edit runs the manifest's settings check when the account becomes ready or a check input changes: a refusal is `422` `plugin_check_failed` (masked `output`, nothing stored), a missing pinned program `409` `plugin_program_missing`, and an account saved without a password lands as `needs_password` without probing. Errors: `400` when the plugin does not take accounts or the body is invalid, `404` unknown plugin or account, `409` duplicate account id. |
| `DELETE /api/plugins/{id}?keepData=` | Uninstall (`204`); `keepData=true` preserves the persistent data directory. |
| `GET /api/plugin-marketplaces` · `GET /api/plugin-marketplaces/{name}` | Marketplace catalogs. `nusashell-recommended` — the catalog embedded in the binary — is listed first with `builtin: true` and no timestamps; it cannot be added, refreshed, or removed (`409` code `plugin_marketplace_builtin`). List answers `{data:[marketplace…], suggested:[…]}` where `suggested` names catalogs the embedded marketplace recommends (`{name,title,description,url,subdir,plugins,downloadMB,live}`), minus ones already added. A marketplace with `live: true` is a registry NusaShell asks and does not count. Each other marketplace has `total`, `usable` (entries that can be installed), and `limited` (usable ones that carry a `limit`); only the embedded catalog also has `entries`, because an added one may hold thousands: read those from `/api/plugin-entries`. The embedded entries have resolved sources, `title`/`publisher`/`homepage`/`needs`, installability/reason, `missing` requirements on this machine, `updateAvailable`, `otherInstalls`, and installed/enabled join state. Recommended entries also carry `program` — `{title,version,license,homepage,size}` for the pinned program the package needs — and are `installable: false` with a reason when the manifest pins no build for this machine. |
| `GET /api/plugin-entries?marketplace=&q=&category=&tier=&all=&uninstalled=&limit=&offset=` | Pages through the catalogs — `{data, total, hidden, categories, tiers}`, `limit` 50 by default and at most 100. Without `marketplace` it searches every one, the embedded catalog included. Every word of `q` must match; the best matches come first, and without `q` the rows are sorted by title. Entries that cannot be installed are left out and counted in `hidden` unless `all=true`; `uninstalled=true` leaves out what is installed. `categories` and `tiers` count the matches of `q`. A row is a marketplace entry with its `marketplace` (and `builtin`), and may carry `unchecked` (nobody knows yet whether it runs here; its install looks first), `limit` (it installs, and this part of it will not work), `tier` (`official`, `verified`, `community`), and `notes`, the catalog's own warnings. An unknown `marketplace` is `404`. A `live` marketplace is asked as the request comes ([ADR-0030](../adr/0030-clawhub-is-asked-not-copied.md)) and answers only when it is named: `kind` is `plugin` (the default) or `skill`, `next` is the `cursor` of the page after, `choices` are its categories as `{key, title}`, `total` counts this page alone, and `offset` and `tier` do nothing. Its rows also carry `ref`, `downloads`, and `scan` (`{verdict, summary?, url?, blocked?}`, `verdict` `clean`, `review`, `malicious`, or `none` while there is no result). It is `502` when the registry cannot be reached, and `503` while it asks for a pause. |
| `GET /api/plugin-releases?marketplace=&ref=&version=` | One package of a `live` marketplace as the registry has it now: a row as above, at an exact version, with its `scan` and whether it can be installed. This is what the owner reads before an install. `version` is the newest without it. `400` for a marketplace that is not a registry, `404` for a package it does not know. |
| `GET /api/plugin-tools/{tool}` · `POST /api/plugin-tools/{tool}/install` | The runtimes plugin servers start with, `node` and `uv`. `GET` answers the offer and changes nothing: `{tool, title, installed, version?, canInstall, method?, steps?, guide?, guideUrl?}`, where `steps` are the changes an install makes, in order. `POST` is the owner's yes to those steps: it installs for the owner's own user, answers the offer as it is now, and starts the servers that waited for it. It goes on when the client leaves. A tool that is there stays as it is. An unknown tool is `404`, a second install while one runs `409` code `tool_install_running`, a machine NusaShell cannot install on `409` code `tool_install_manual` with the guide, and a failed install `502` with the reason. |
| `POST /api/plugin-marketplaces` | Body `{source}`; add a marketplace, or refresh it when the same name is added from the same source. `201`. A source whose folder is Hermes Agent's plugin catalog (YAML files and a `removed.yaml`) is stored as the marketplace `hermes-agent` ([ADR-0029](../adr/0029-catalogs-of-other-agents.md)). A source of kind `clawhub` with the registry's address, or the Git address `https://clawhub.ai`, is the registry `clawhub`; it is added once it answers, and nothing of its list is stored. A `builtin` source is `400`; a fetched manifest naming `nusashell-recommended` is `409` code `plugin_marketplace_builtin`. A same-named marketplace from another source is `409`. |
| `POST /api/plugin-marketplaces/{name}/refresh` · `DELETE /api/plugin-marketplaces/{name}` | Refresh the catalog or remove it (`204`). For a registry, a refresh looks up the newest version and the scan of each plugin installed from it. Removal is `409` while plugins installed from it remain installed, and both are `409` code `plugin_marketplace_builtin` for the embedded catalog. |
| `GET /api/mcp-servers` · `GET /api/mcp-servers/{id}` | The owner's MCP servers — `{ "data": [server…] }`: `id`, `name`, `transport` (`stdio`, `http`, `sse`), `command`, `args`, `env` (names only), `url`, `headers` (names only), `enabled`, `status` (`{connected, starting?, tools, error?, errorKind?}`, the model runtime's connection, enabled servers only), `createdAt`, `updatedAt`. Values of variables and headers never cross. |
| `POST /api/mcp-servers` | Body `{name, transport, command, args, env, url, headers, enabled}`; `env` and `headers` are `[{name, value}]`. A name is 1-32 of `a-z0-9_-` and not `conversation` or `browser`; stdio needs a command, http and sse an http(s) URL (`400`); a taken name is `409`. `201`. |
| `PUT /api/mcp-servers/{id}` | Full edit with the same body plus `updatedAt` (required); a server saved since is `409`. A variable or header sent with an empty value keeps its stored value; one left out is removed. |
| `PATCH /api/mcp-servers/{id}` · `DELETE /api/mcp-servers/{id}` | Turn on or off with `{enabled}`; remove (`204`). The model runtime reconnects in the background (`status.starting` until it ends); agents already working reach the change at once through the built-in `owner_mcp` server, and get it in their own server list with the thread's next message. |
| `GET /api/mcp/{server}` · `POST /api/mcp/{server}` | For agents only: the relay an agent runs as `nusashell mcp run <server>` lists a built-in server's tools (`{ name, tools }`) and calls one (body `{tool, arguments}`, answer an MCP tool result; a failed tool is a `200` with `isError`). `keepAlive: true` tells the server the caller keeps the call alive with MCP progress, so a fusion wait is not windowed. The list is filtered per calling room: tools restricted to the resident conversation are hidden from every other room, and calling one by name is still refused. Authorized by `Authorization: Bearer <thread token>` instead of a login — the token is minted per thread, held in memory, and handed to the agent in its session's MCP server environment. A restricted ACP turn instead gets an expiring turn token; during that turn the standing token for its room cannot be used. Both listing and calling check the token's server grant. `401` for an unknown, expired, or suspended token, `403 mcp_access` for a server outside the grant, and `404` for an unknown server. |
| `GET /api/projects` · `GET /api/projects/{id}` | Projects: `id`, `name`, `folders` (absolute paths; the first is primary), `pinned`, `instructions` (always present; `""` when the owner wrote none), `memoryGlobalEnabled` and `memoryProjectEnabled` (always present booleans), `localModelsOnly` (always present boolean), `threads` (count; the list only), `createdAt`, `updatedAt`. `memoryGlobalEnabled=false` removes global-scope memory reach from agents in the project's threads, and `memoryProjectEnabled=false` does the same for the project scope; neither deletes stored memories nor blocks the owner's Settings → Memory management, and thread-scope memory is unaffected. `localModelsOnly=true` keeps every model call carrying the project's content — threads, files, tickets, automations — on models on this computer: cloud providers and models, models a local server forwards elsewhere, and agents are refused with `409 local_models_only`, and content of its threads is not handed to rooms outside the rule; commands, web tools, the browser, MCP servers, and chat channels can still send data out, and content sent before the switch is not recalled. Pinned first. `GET /api/conversations?projectId=` lists one project's threads. `instructions` are the owner's standing guidance for every thread in the project: plain text kept as written (whitespace-only is stored as `""`), at most 16384 UTF-8 bytes — over the cap is `400 invalid_argument` with `detail` naming the limit, never truncation. They apply from each project thread's next turn: an API-model room reads them as a `# Project instructions` section after its persona in the system prompt, an ACP agent as a standing-context block told once, told again when they change, and revoked in words when they are cleared or the thread leaves the project. Precedence: the owner's current message and NusaShell's safety and access rules win, and the instructions grant no permission and never widen tool, contact, or workspace access. They are owner context, so a contact-scoped turn receives them only when its access grant carries owner memory — the same gate as the owner profile. |
| `POST /api/projects` | Body `{name, folders, pinned, instructions?, memoryGlobalEnabled?, memoryProjectEnabled?, localModelsOnly?}`; every folder must be an existing directory (`400`). An empty name takes the primary folder's name. `instructions` is optional and defaults to none (see `GET /api/projects` for its rules). The memory booleans are optional and default to `true`; `localModelsOnly` is optional and defaults to `false`. `201` with the project. |
| Built-in MCP `conversation/create_project` | Model-facing name `conversation_create_project`. Input `{name?, folders, pinned?}` with the same existing-folder, primary-folder, and fallback-name rules as `POST /api/projects`; it does not create directories and does not move the calling thread into the project. The answer is a receipt `{ok, id}` — never the project fields — and the caller can pass the id as `project` to `conversation_spawn`. Memory gates are owner settings, so this tool has no toggle input and created projects use the default enabled values. |
| Built-in MCP `conversation/edit_project` | Model-facing name `conversation_edit_project`. Resident-only in both tool listing and execution. Input `{id, name?, folders?}`; use the project id, not its name. Only supplied fields change. A new folder list must be nonempty and contain absolute existing directories; its first folder is primary. An empty name uses the primary folder's basename. Answers a receipt `{ok, id}`; no folders on disk are changed. Memory gates are owner settings and are not editable through this tool. |
| Built-in MCP `conversation/delete_project` | Model-facing name `conversation_delete_project`. Resident-only in both tool listing and execution. Input `{id}` — the project id, not its name. Uses the same use case as `DELETE /api/projects/{id}`: only the project record is removed, the folders on disk and their files are untouched, and the project's threads stay, released from it. Answers `{deleted: true, id, released}` where `released` lists the thread ids. Restore is the owner's action, and the WebUI offers Undo only for a delete made there. |
| Built-in MCP `conversation/delete` | Model-facing name `conversation_delete`. Input `{thread, force?}` — `thread` is a conversation id or `@label`, `force` defaults to `false`. Only the resident conversation sees or may call it: the tool is filtered out of every other room's list, and a non-resident call is refused even by name. The resident conversation itself can never be a target. Without `force` the target must be idle (`409` while a turn runs or work is queued); with `force` the preempting delete interrupts the active turn and the answer's `interruptedTurn` names its id and kind. Success answers `{deleted: true, id, label, title, messages, files: {uploads, picks}}` — the `files` counts are room-scoped artifacts physically removed (pick records, the screenshot uploads those picks own); ordinary owner-scoped uploads are never touched because drafts and other rooms may still reference them. |
| Built-in MCP `conversation/search` | Model-facing name `search`. Returns `{hits, semantic, note}`. `semantic` is `on` when meaning search ran, `off` when no embedding model is set or only tool output was asked for, and `unavailable` when the query could not be embedded; word hits still come back then. A hit has `match` (`word` or `meaning`). A meaning hit also has `score`, its cosine similarity, which is at least 0.30. |
| `PUT /api/projects/{id}` | Full edit, body `{name, folders, pinned, instructions, memoryGlobalEnabled, memoryProjectEnabled, localModelsOnly, updatedAt}` — `updatedAt` from the project the edit started from; a project saved since answers `409`. The edit is the whole of the project, so an omitted or empty `instructions` clears them. The three booleans are required; omitting any is `400 invalid_argument` rather than an accidental switch-off. |
| `PATCH /api/projects/{id}` | Pin or unpin — body `{pinned}`. |
| `DELETE /api/projects/{id}` | Removes the project and takes its rooms out of it; the rooms and their history stay. Answers `{released: [conversationId…]}`. |
| `POST /api/projects/{id}/restore` | Undoes a delete: body `{name, folders, pinned, instructions, memoryGlobalEnabled?, memoryProjectEnabled?, localModelsOnly?, released}`. Recreates the project under its id, `instructions` and memory gates included — a restore carries them back; an omitted boolean defaults to its released value (memory enabled, local-models-only off) for older callers. Each released room rejoins while it is still outside any project. `201` with `{project, rejoined: [conversationId…]}`; `409` when the project exists. |
| `/api/projects/{id}/tickets` board routes | The project ticket board — list, get, create, patch, comment, archive, restore, delete, and file routes; full schema in `openapi.yaml`. Ticket detail pages comments by seq cursor and activity newest first. A comment or activity actor whose thread room's stored record no longer exists carries `removed: true` on ticket detail and single-comment reads — `name` stays the write-time snapshot; a room still stored answers `removed: false`, and a lookup failure leaves the flag absent rather than failing the read. Comments: `commentsBefore` (rows older than a seq, returned oldest first within the page; 0 or absent is the newest page, and `commentsPage.nextCursor` feeds the next older page) or `commentsAfter` (rows newer than a seq, ascending; `nextCursor` is the largest seq returned); supplying both is `400`. Activity: `activityBefore` (newest first; 0 starts at the newest); each activity row carries its `seq`, the cursor that resumes after it. `limit` applies to each list (default 100, maximum 500). Each list answers a `TicketPageInfo` (`total`, `returned`, `remaining`, `hasMore`, `nextCursor`) on every `TicketDetail`; follow `nextCursor` while `hasMore`, passing it back as the cursor of the same direction. `blocked` on a ticket is the effective state — the manual flag (`blockedManual`, with `blockedReason`) or any blocker whose status is not done; `blockedBy` lists the blockers that still block and `blocks` the tickets waiting on this one (empty once it is done). Create/update `blockedBy` is the whole replacement set of refs (`#12`, `12`, or an id): new edges refuse self, cross-project, done/canceled targets, and cycles with the chain in the message; finishing a blocker lifts the wait with an activity line, and reopening it blocks again. Links are kept when the blocker completes — only their effect ends. The list filter `blocked=1` keeps effectively blocked tickets. `q` searches titles, descriptions, and comments with every word required, and a query that is exactly a ticket ref (`#N` or `N`, N ≥ 1, no leading zero) returns that one ticket regardless of the status, kind, priority, label, assignee, unread, archived, blocked, or preset filters; the list then holds that ticket alone, or nothing when the number does not exist. A numeric token in a word query ranks the ticket with that number first. For a non-empty `q` the response gains `semantic` — `on` when meaning search ran, `off` when no embedding model is set, `unavailable` when the query could not be embedded — and each row gains `match` (`word` or `meaning`) with `score` (cosine similarity, at least 0.30) on meaning rows only; meaning hits follow the word hits in score order, are never repeated from them, and `total` counts the ones appended to the page. With an empty `q` none of these fields appear. A ticket PATCH is a patch: omitted fields stay unchanged, an empty value is a `400` that fails the whole update atomically (nothing changes), `clear: ["body"\|"labels"]` is the only way to erase those fields, and a patch that changes nothing answers `400` `board_noop`. Create/update `assignee` also accepts `new`: it spawns a new project room (the caller's runtime, or the owner's models.threads role for the owner — which may name a fusion, in which case the spawned room is born as that fusion's lead) and assigns the ticket to the room's label — a spawn failure after the ticket committed answers with `newAgentError`, and `new` is never a list filter. |
| `POST /api/projects/{id}/tickets/actor-status` | Revalidate whether actor rooms still exist — the same fact the detail's `removed` flag carries, for conversation ids a client already holds on loaded rows. Body `{"ids": ["c_..."]}` names at most 100 distinct conversation ids per call (duplicates collapse; more is `400`); the answer `{"removed": {"c_...": true, "c_...": false}}` maps each determined id to whether its room's stored record is gone — `false` also covers a stored-but-detached room the conversation reads hide. A failed lookup leaves its id absent so the caller keeps its previous answer; ids can be re-created, so a later `false` supersedes an earlier `true`. |
| `GET /api/projects/{id}/tickets/{ref}/comments/{commentId}` · `PATCH` · `DELETE` | Read one comment, edit its body, or delete it with its attachments. Edit and delete are limited to owner-authored comments; thread-authored comments return `403`, archived tickets `409`, and missing or wrong-ticket comments `404`. PATCH requires `{ "body": "..." }`, preserves attachments and identity, and permits empty text only when files remain. GET and PATCH return the comment without host file paths; DELETE returns `204`. These changes do not wake watchers. |
| `POST /api/projects/{id}/tickets/{ref}/watch` · `DELETE /api/projects/{id}/tickets/{ref}/watch?thread={id}` | Add a same-project thread as a watcher (JSON `{threadId}`) · remove a watch by thread ID, including a stale watch. Both are idempotent and return `200 TicketDetail` with the current `watchers` array (empty when none); they do not mark the ticket seen, write activity, or wake threads. Removing a watch drops that ticket's queued board notifications not yet dispatched to that thread; an already dispatched notification cannot be recalled, and direct messages are unaffected. |
| `DELETE /api/conversations/{id}` | Delete the room and its storage; queued jobs on it die `410`. Its board state is forgotten too: watches drop and non-done tickets it was assigned are unassigned (statuses and history untouched). A lead's sidekick and critic threads are deleted first, so a failed delete never leaves one hidden. The NusaBoss resident room answers `409` `resident_permanent` — clear or compact it instead. |
| `DELETE /api/conversations` | Delete **every** ordinary room, then purge the artifacts only rooms own — uploads, page-mark picks, and saved views (the fresh-room view included). The resident NusaBoss room is **not** deleted. Body must be `{"confirm":"DELETE"}` — anything else is `400 confirm_required`. Each room's delete preempts a running turn rather than skipping it; a room that refuses to delete aborts the artifact purge so the survivors' files stay, and the error names the failed ids. Answers `{"deleted": N}` and clears the activity log below. |
| `GET /api/conversation-control/activity?caller=&target=&limit=` | The cross-thread activity log — which thread called which `conversation` tool, newest first: `{ "entries": [{ at, caller, tool, target, outcome, durationMs }] }`. Metadata only — no message text or tool arguments. `caller` is a thread id; `target` is the target thread id, or the project id an `edit_project` or `delete_project` call named (and a successful `create_project` created); empty when the call named no target; `limit` default 50, max 500. |
| `POST /api/conversations/{id}/commands` | Run one native command — an action, not a turn: body `{name, args, confirm}`, `200 {command, conversation}` with the room detail projection (the new room for `fork`). `compact` folds the live tail like the old compactions route, in harness/provider rooms that can (never as a native action in an agent room); `clear` empties history, folds, and tool output while keeping the room's identity and drops its agent session (`409 confirmation_required` without `confirm: true`, or the word `confirm` as the only argument); `fork` copies the whole logical history and its tool-output files into a new room titled `<source> (fork)` (a still-default title stays default) and answers that room. Refusals: `400 invalid_argument` for an unknown name or stray arguments, `400 nothing_to_compact` / `nothing_to_clear` / `nothing_to_fork`, `409 busy` while a transport turn runs, `409 unavailable` for a command that does not apply to the room kind (compaction in an agent room). |
| `GET /api/providers?offset&limit` · `GET /api/providers/{id}` | Sanitized provider projections (paged list, sorted by id), including broken records. `aggregator` is the self-hosted aggregator software the provider declares — `""`, `omniroute`, or `9router`. `signInSupported` is true when the server can sign this provider in with an account. `keySignInSupported` is true when the server can sign this provider in through a browser key consent (OpenRouter). `connection` is `oauth` when NusaShell can sign this provider in (a device-code or a browser key sign-in) and `api_key` otherwise; the web Providers page filters on it. `serviceLabel` names the known service the endpoint belongs to — `ChatGPT plan` or `OpenAI API` — and is `""` for every other provider, so two providers sharing a name stay distinguishable; it is derived from the exact endpoint host, never the provider or model name, and is read-only. `service` is the same classification as the closed enum — `openai_api`, `chatgpt_plan`, `other`, or `unknown` for a broken record — the billing service a dispatched call captures and a stored picker preference keys on, so an endpoint edit cannot silently move a pin or recent onto the other service; it is read-only like `serviceLabel`. Each model includes `promptCacheTtl`: `""` (automatic), `5m`, `30m`, `1h`, `12h`, or `24h`, and `addedBy` — `api` for an entry the provider catalog imported, `owner` for one written by hand; read-only provenance the server derives. Each model also carries `free` — true when the declared rate card charges nothing, or, with no declared card, when the id ends in `:free` or `-free` or the model runs on this machine (`away` absent) — and `pricing`, the declared USD-per-million rate card `{inputPerMillionUsd, outputPerMillionUsd, cacheReadPerMillionUsd, cacheWritePerMillionUsd, requestUsd?, otherCharges?}` — `requestUsd` is the per-request USD price, present only when the card declares one and read-only like `free`; `pricing` is absent when no rate card was ever declared, so a missing price reads as unknown rather than free. A catalog refresh updates `pricing` whenever the declared price differs, unless the owner wrote the card through this API. A model may carry `usableContextWindow` — the owner's usable window below the maximum; compaction budgeting, the context footer, and utility-request sizing derive from it, while `contextWindow` stays the maximum every capacity display and validation reads. Omitted means unset, and budgeting follows `contextWindow`. The response is gzip-compressed when the request sends Accept-Encoding: gzip and the body is larger than 1 KiB. It carries an ETag over the uncompressed body; a request whose If-None-Match matches gets 304 with no body. `balanceThresholds` is `{warn, bad}`, decimal strings in the balance's currency, both set or both empty. Omitted when unset. Sending both empty clears them. `bad` must be less than or equal to `warn`. A pair that breaks these rules returns 400 with one of: `set both warn and bad, or neither`; `amounts must be positive decimals such as 5 or 1.50`; `bad must be less than or equal to warn`. |
| `GET /api/providers/{id}/models` | The models a thread can run on through this provider (`ModelCatalog`, the document `GET /api/agents/{id}/models` answers), from the stored record. See [Read-only model list](#read-only-model-list). |
| `GET /api/providers/{id}/upstreams?model={modelId}` | What the upstream pin can name for the model — `{ "data": [{ "name", "slug" }] }`: the backends an aggregator (OpenRouter) can serve it through, or the service tiers of an `api.openai.com` provider (`default`, `flex`, `priority`, `ultrafast`; the same list for every model, and OpenAI refuses a tier the model does not serve). Empty for other providers. `model` is required (`400` without it). The picker echoes `slug` back as `payload.upstream` on `turn.send`/`turn.edit`/`turn.resume`. |
| `GET /api/providers/{id}/media-capabilities?model=&endpoint=&refresh=true` | Options a media model takes, for the Settings editor of a model's `mediaOptions`. A speech or speech-to-text model answers the fields its adapter sends (`voice`, `instructions`, `speed`, or `language`, `prompt`; Mistral speech takes only `voice`) on one implicit endpoint, typed from the adapter, with no read; a music model answers `duration` (integer, 1–180 seconds) on one implicit endpoint the same way; an API style that cannot serve that media answers `status: unsupported`. For an image or video model: `{media, status: ready\|unsupported\|endpoint_unavailable, reason, aggregated, endpoint, endpoints:[{slug,name,pinnable}], options, providerOptions, unavailable:[{key,reason}], fetchedAt, studio:{parameters:{aspectRatio,size,resolution,count,duration,generateAudio},references:{image,firstFrame,lastFrame,audio}}}`. Each option is `{key, label, description, warning, type: enum\|integer\|number\|boolean\|string, values, min, max, maxLength}` — for `integer`/`number`, `values` may carry decimal strings, which makes it a closed numeric allowlist, and `min`/`max` alone describe a continuous range only when `values` is empty; the same descriptor shape serves a supported studio parameter. Read live from OpenRouter and cached 15 minutes (`refresh=true` rereads); OpenAI and xAI answer from a catalog typed from their documentation (`aggregated: false`, no read); NanoGPT image models are read live from NanoGPT (`aggregated: false`, cached the same way); any other provider — self-hosted aggregators such as OmniRoute, 9router, or LiteLLM included — or an id the provider does not publish is `unsupported`. Without `endpoint` (Automatic) `options` holds only what every upstream takes and `providerOptions` is empty. Listed options without a verified value type are in `unavailable` and are never sent. Every `studio` entry is `{status: unknown|supported|unsupported}`; a supported parameter adds its `descriptor`, a supported reference its `maxCount`, and all six parameter and four reference keys are always present. Studio capabilities report verified support for exposing call-owned controls. An unknown capability is not evidence for exposing a new control, but it is not a denial either: an explicitly supplied value is passed to the provider, while an unsupported capability or a value outside a supported descriptor/maxCount is rejected before the paid call. maxCount 0 means the supported reference has no declared maximum. `400` without `model` or for a model that is not image, video, speech, speech-to-text, or music; `502` when the provider cannot be read. |
| `PUT /api/providers/{id}/media-options?model={modelId}` | Replace one model's `mediaOptions` and nothing else — the write behind Settings → Models, where a media role edits the options of the model it runs. The body is the `mediaOptions` object (`{endpoint, options, providerOptions}`); an absent or empty one clears them. Shape only is checked here (`400` for an option key, slug, or scalar the schema refuses); whether the provider takes a value is checked before each generation. `200 { mediaOptions }` with what was stored (`null` when cleared); `404` for an unknown provider or model; `409` when the provider record cannot be read. The model id rides the query because it may contain `/`. |
| `PUT /api/providers/{id}` | Full-replace upsert — the path id is authoritative (a body `id` is `400`); `apiKey` is tri-state write-only; `credential` writes a cloud identity (`{source: adc|service_account, serviceAccount?}` — the JSON is write-only, vaulted under `provider/<id>/cloud_identity`) and conflicts with a present `apiKey` (`400`); `aggregator` absent or `""` declares none, and a value outside `omniroute`/`9router` is `400`. After the replace, the provider catalog merges into the record: advertised ids the document lacked are appended, and entries already present backfill catalog-declared metadata (`contextWindow`, `outputLimit`, `modelType`, modalities, `supportedEfforts`, `name`, `canonical`, `aliasOf`) only on fields still unknown — an explicit value wins over the provider's declaration; clearing a field to its unset value re-derives it at the next import. `pricing` is the exception to fill-only-when-unknown: the catalog refresh replaces a stored card whenever its declared price differs, unless the owner wrote the card through this API — an owner card keeps its rates and only gains a per-request price it lacks. A save keeps the stored type source when the type is unchanged; changing the type makes it the owner's. A model's `style` pin fills the same way from the catalog's per-model API recommendation (models.dev `recommended_api`: chat-completions, responses, messages), and only when it differs from the provider's style; an explicit pin always wins, and clearing it re-derives at the next import. The response carries `added` and `removed` (always present, empty when nothing merged or was pruned) plus `catalogError` when the merge failed — a catalog failure never fails the write. The catalog is the source of truth for what the provider can serve: a successful, non-empty fetch prunes `api`-provenance entries the catalog stopped listing and reports them in `removed`; `owner` entries are never pruned, and a failed or empty fetch changes nothing. `addedBy` is read-only provenance the server derives — a value sent in the body is accepted only so a read→write round-trip survives the strict decoder, and is ignored: an id already stored keeps its flag, a new id in the document is `owner`, and an id the import appends is `api`. On write a `pricing` object requires all four per-million USD token rates and allows optional `otherCharges`; omitting `pricing` leaves the rate card undeclared, while an explicit all-zero card with no other charges declares free. A card equal to the stored one keeps the stored card — its per-request price and catalog ownership included — so a read→write round trip never turns a catalog price into the owner's; a different card is the owner's, and no card clears both. `free` is read-only, derived by the server — it is not part of the write model, as with `listed`, `variant`, and `away`. `away` says why a project with Local models only cannot use the model — `cloud_provider`, `forwards`, or `cloud_model` — and is absent when it can. Each model carries `promptCacheTtl`: `""` (automatic), `5m`, `30m`, `1h`, `12h`, or `24h` — how long the provider keeps the cache. On write, `""` or an absent field clears the declaration, and any of the five tokens declares that lifetime. Only `5m` and `1h` can also be requested on a wire, and only when `conversation.prompt_cache_ttl` names the same token. Any other value is `400` `invalid_argument` and `detail` names `promptCacheTtl` and the model id. No catalog importer fills the field yet — a declaration is manual until one does. A model may also carry `usableContextWindow` — the owner's usable window below the maximum; omitted or null clears it under the replace, and a present value must be positive and must not exceed a known `contextWindow` (`400` `invalid_argument` otherwise). An image or video model may carry `mediaOptions` `{endpoint, options, providerOptions}` — generation defaults sent with every request the model serves; absent on read means none, absent on write clears them. The write checks shape only (option keys, opaque slugs up to 128 chars, scalar string/number/boolean values, at most 32 values and 8 slugs); a violation is `400` naming the model. Whether the provider takes them is checked before each generation: an option that cannot be checked or is not taken by the selected upstream stops the request (`409`, or the read's status) before any paid call. Only the pinned `endpoint`'s `providerOptions` are sent; the other slugs stay saved. On an aggregator provider the import also fills `canonical` and an empty `supportedEfforts` from an id that parses as route, effort, and fast marker (`aliasOf` is never inferred). A model entry whose id parses carries `variant` on read — `{route?, effort?, fast?}`, each omitted when empty or false — and entries that share a `canonical` are one model; a turn still sends the concrete entry id. An id that does not parse with certainty carries no `variant` and keeps its own row. `balanceThresholds` is `{warn, bad}`, decimal strings in the balance's currency, both set or both empty. Omitted when unset. Sending both empty clears them. `bad` must be less than or equal to `warn`. A pair that breaks these rules returns 400 with one of: `set both warn and bad, or neither`; `amounts must be positive decimals such as 5 or 1.50`; `bad must be less than or equal to warn`. |
| `POST /api/providers/{id}/import-models` | Re-runs that same merge — including the stale-`api` prune — against the stored record: endpoint, style, and credential come from the record, not the request — and answers the same `added`/`removed`/`catalogError` shape. `404` when the provider is absent. |
| `DELETE /api/providers/{id}` | Remove provider + vaulted key; `404` when absent; `409 provider_managed` for the one NusaShell keeps for local models (`managed: true`), which goes with llama.cpp. A `PUT` on that one keeps its endpoint and key, and `409`s a change to which models it has. |
| `DELETE /api/providers/{id}/credential` | Signs out, or clears, the provider's credential: the vault entry and the apiKey reference are removed and the provider reports `credential.kind` `none`. Idempotent: a second call returns 200. Unknown id is 404. The body is ignored. Returns the provider as `GET` does. |
| `POST /api/providers/{id}/sign-in` | Starts a device-code sign-in. Returns `202` with `signInId`, `userCode`, `verificationUrl`, `intervalSeconds`, and `expiresAt`. The owner enters `userCode` at `verificationUrl`. A provider without a sign-in authorizer returns `409` `this provider does not support sign-in`. |
| `GET /api/providers/{id}/sign-in/{signInId}` | Reports `pending`, `signed_in`, `expired`, or `failed`. Poll no faster than `intervalSeconds`; a faster poll returns `pending` without a vendor call. `signed_in` includes the provider with its `credential`. Tokens never appear in the response. |
| `POST /api/providers/{id}/key-sign-in` · `POST /api/providers/{id}/key-sign-in/{signInId}/complete` | Browser key sign-in (PKCE). The first answers `200` `{authorizeUrl, expiresAt}` — the browser navigates to `authorizeUrl` (OpenRouter's consent page); a provider without a key authorizer returns `409` `this provider does not support key sign-in`. The second takes `{code}` and answers `200` `{result}` — `result` is `signed_in`, `cancelled`, `expired`, or `failed`; an outcome is never an HTTP error. A session is single-use and lasts 10 minutes. The callback is the web page `/key-sign-in/{id}/{signInId}`, outside `/api/`: the session cookie is SameSite=Strict, so a cross-site redirect from the vendor cannot carry it. The page posts `code` to the complete route with the session cookie and CSRF header. |
| `GET /api/model-presets` | The Models role cards' free-or-local connection presets — `{ "data": [{ id, title, why, endpoint, style, needsKey, local, custom, connection }] }`. Static app knowledge, not owner state: a preset names a provider connection (endpoint + wire style), never a model id; `custom` entries carry no endpoint and open the empty provider form. The list opens with OpenRouter — one API key reaches many models, and the free tier is rate-limited. Always mounted, no auth beyond the page's own — the browser shows them on each Models role card that nothing configured can serve: the role is unassigned, no provider catalog holds a model it fits, and no agent (or fusion, for New threads) can take it. A role that already names a model, or that an agent serves, is never offered them. |
| `GET /api/settings` | Effective settings document (projected — see below). |
| `PATCH /api/settings` | One write of one or more leaves — body `{values: {key: value}}`. A `server.*` candidate that would require the owner login while no owner password is stored is refused `409` `owner_password_required` and nothing is written. |
| `GET /api/memories?scope=&machine=&type=&status=&q=&id=&offset=&limit=` | One page of memories, newest first, or most relevant first with `q`; the page is cut in the database, so `page.total` counts every memory the filters match, `page.hasMore` is true while rows follow the page, and an `offset` past the end answers `data: []` — there is no read ceiling. `scope` is `global`, `project:<id>`, or `room:<id>` (empty is every scope). `machine` is where the memory holds: `shared` (every machine), `local` (the computer NusaShell runs on), or `ssh:<ssh target id>`; empty is all. `type` is `user`, `feedback`, `project`, or `reference`. `status` is `active`, `stale`, or `archived`; empty is the live ones (`active` and `stale`). `id` narrows the page to the one memory — a `resource.changed` notice's targeted re-read — and still answers under the other filters, so a memory that left them answers `data: []`. `offset` ≥ 0, `limit` 1–200 (50). `{ data: [memory…], page: { offset, limit, total, hasMore } }`. A memory is `id`, `scope`, `machine`, `type`, `name`, `description`, `body`, `source` (`owner`, `agent`, or `consolidation`), `origin`, `status`, `reason`, `freshness` (`fresh`, `aging`, or `stale`), `createdAt`, `updatedAt`, `verifiedAt`, `recalledAt`, `recalls`, `archivedAt`. An unknown scope, machine, type, or status is `400`; a malformed `id` is `400`. |
| `POST /api/memories` | Adds a memory the owner wrote: `{ scope?, machine?, type, name, description, body }`. An empty `scope` is `global`; an empty `machine` is `shared` for `user` and `feedback`, `local` for `project` and `reference`. `201` with the memory. A live memory of that name in the same scope on the same machine is `409`; an unknown scope, machine, or type, or text that looks like a credential, is `400`. |
| `PUT /api/memories/{id}` | Rewrites `type`, `description`, and `body`. Name, scope, and machine stay; a body `name`, `scope`, or `machine` is not applied. `200` with the memory. An unknown type, or text that looks like a credential, is `400`; a missing id is `404`. |
| `DELETE /api/memories?scope=all` · `DELETE /api/memories?scope=project&project=<id>` | Permanently clears memories and suggestions — `all` every scope's, `project` one project's, on every machine — live and archived rows, and suggestions waiting or decided, cleared by their own scope; the `target_id` foreign key's cascade still removes a stray suggestion pointing into it. `200 { scope: "all" \| "project:<id>", memoriesRemoved, suggestionsCleared }`. A missing or malformed `scope`, a missing or invalid `project` id, or `project` beside `all` is `400`; an unknown or deleted project is `404`. Memory being turned off does not block it. |
| `GET /api/memories/reset-summary` | What a reset would remove, for the confirm dialog: `{ memories, suggestions, projects: [{ id, name, memories, suggestions }] }` — exact counts over every status, whatever the list filters show. `projects` names each existing project that holds memories or suggestions (a suggestion-only project lists); a project scope whose project is gone still counts in the totals but cannot be named. |
| `GET /api/memory-suggestions?status=&offset=&limit=` | One page of memory suggestions, newest first. `status` is `pending` (the default — what waits for the owner) or `decided` (accepted and dismissed); the page is cut in the database, so `page.total` counts every suggestion with the status, `page.hasMore` is true while rows follow the page, and an `offset` past the end answers `data: []` — there is no read ceiling. `offset` ≥ 0, `limit` 1–200 (50). `{ data: [suggestion…], page: { offset, limit, total, hasMore }, pending }` — `pending` is how many wait, whatever the filter. A suggestion is `id`, `conversationId`, `messageId`, `op` (`add`, `update`, or `stale`), `scope`, `machine`, `type`, `name`, `description`, `body`, `reason`, `evidence`, `status`, `acceptedId`, `createdAt`, `decidedAt`, with `target`, `similar`, and `changed` when they apply. An unknown status is `400`. |
| `GET /api/memory/maintenance` | The nightly memory pass's schedule and last outcome: `{ at, lastRunAt, lastRunStatus, lastRunError, nextRunAt }` — `at` is the local `HH:MM` the pass runs at or `off`; `lastRunAt` is when a pass last finished ok (0 when none has); `lastRunStatus` is `never`, `ok`, `skipped`, or `failed`; `nextRunAt` is the next scheduled instant (0 when `at` is `off`). Times are Unix milliseconds; the time is read once per request. |
| `POST /api/memory/maintenance/run` | Starts the nightly memory pass now in the background on the server's lifecycle context: `202` with an empty body. A second start while one runs is `409`. Memory turned off or no utility model assigned is recorded as a skipped run, not an error. |
| `GET /api/memory/short` | The owner's short memory — the topics they have been working on lately: `{ topics: [{ id, label, summary, weight, daysSeen, lastSeen }] }`. The whole set (at most 50) in Top order — weight desc, then `lastSeen` desc, then label asc; `topics` is `[]` when empty, never null. `weight` is the raw number the pass keeps; `lastSeen` is the local `YYYY-MM-DD` or `""`. |
| `DELETE /api/memory/short/topics/{id}` | Forgets one short-memory topic — final; the nightly pass adds it back if the owner keeps talking about it. `204` when removed; a gone id is `404`; a malformed id is `400`. The delete waits out a running pass, so the pass cannot save the topic back. |
| `GET /api/memory/learned` | What the nightly pass learned about the owner from the owner's own messages, split by kind: `{ enabled, about: [line…], style: [line…] }`. `enabled` is `memory.enabled` and `memory.learn` both on — the stored lists answer either way. A line is `id`, `text` (at most 200 runes), `evidence` (the owner words it came from, or the line of the activity list), `updatedAt`; each kind holds at most 12 and nothing decays — the owner forgets or promotes. |
| `DELETE /api/memory/learned/{id}` | Forgets one learned line — final; a later pass may learn it again from new owner messages. `204` when removed; a gone id is `404`; a malformed id is `400`. |
| `POST /api/memory/learned/{id}/promote` | Moves one learned line into the owner profile through the profile write path — an `about` line appends to `user.md`, a `style` line to `soul.md` — then deletes the learned line, only after the write succeeds. `200` with the updated profile view. The file-full refusal is `413` with `user.md is full. Shorten it, then move the line again.` (the `soul.md` form for style); a profile that changed mid-move is `409` with `The profile changed while you moved this line. Try again.`; in both the learned line stays. A gone id is `404`; a malformed id is `400`. |
| `GET /api/lifecycle-hooks` · `PUT /api/lifecycle-hooks` | The owner's lifecycle hooks, ADR-0023: `PUT` writes the hook file's exact text (`{text, revision}`); text that runs no hook is `400 hooks_invalid` before anything is written, with `problem` beside `detail`. `plugins` (always an array) lists the plugins whose hooks run now — enabled, healthy, and allowed for the files they have — each `{id, name, hooks}` with its commands in the same rows the owner's hooks are (`last` beside each). Full shape in [`openapi.yaml`](./openapi.yaml). |
| `GET /api/websearch` | Web search settings, effective values included. Key values never leave. `{ enabled, backend, provider, model, providerProblem?, agent, agentOptions, agentProblem?, limit, timeout, maxResponseBytes, maxRawBytes, userAgent, searchIssues, sources, defaults, providers, agents }`. `agentOptions` is the ordered `[{id,value}]` pick list over the search agent's defaults; `agents` is `[{id,name}]`. Each `providers[]` entry is `{id, native, needsModel?, problem?}`: `native` is true only when the provider can search now, and `problem` says why one with web search of its own cannot (a ChatGPT plan that is signed out). A keyed source (`brave`, `serper`, `tavily`, `github`, `pixabay`, `pexels`, `youtube`, `google`) reports `keyState` (`unset`, `env`, `vaulted`, or `missing`), `keyEnv`, and `keyUrl` (the provider's page to create or manage its key); `startpage`, `wikipedia`, `openverse`, `commons`, and `internetarchive` are always on. Media sources — `pixabay`, `pexels`, `youtube`, `openverse`, `commons`, and `internetarchive` — set `media: true`. `google` is a shared credential, not a media source: its key also covers `youtube` while `youtube` has no key of its own (`youtube` then reports `needsKey: false`) and the opt-in Google text sources `developerknowledge`, `googlebooks`, and `factcheck`. An enabled `serper` source with a resolved key registers opt-in `serpernews`/`serperscholar` search sources, the `serper` media source, and the `web_search_products`/`web_search_places` tools — every one runs only when a call names it, so ordinary searches spend no extra Serper credits. Reading starts no agent. |
| `PATCH /api/websearch` | One change of behavior keys relative to `websearch.` — `enabled`, `backend`, `provider`, `model`, `agent`, `agent_options`, `limit`, `timeout`, `max_response_bytes`, `max_raw_bytes`, `user_agent`, `brave.enabled`, `serper.enabled`, `tavily.enabled`, `pixabay.enabled`, `pexels.enabled`, `youtube.enabled`, `google.enabled`, `github.enabled`, `github.search_issues` — values as JSON; `tavily.enabled` accepts `auto` (default: use Tavily when its key resolves), `on`, or `off`. All land or none do. Answers the same status. An empty body, or a key that cannot be set here, is `400`. A non-empty unknown `agent` is `400` before anything is written. |
| `PUT /api/websearch/keys/{source}` | Stores a keyed source's key (`brave`, `serper`, `tavily`, `github`, `pixabay`, `pexels`, `youtube`, `google`): body `{value}`. An `env:NAME` reference is kept as given; any other value goes in the vault and the config points at it. A source that does nothing without a key is turned on. Answers the status. An unknown source is `404`; an empty value, or a `secret:` reference, is `400`; no vault and a raw key is `409`. |
| `DELETE /api/websearch/keys/{source}` | Forgets a keyed source's key: the reference leaves the config and a vaulted value leaves the vault. Answers the status. An unknown source is `404`. |
| `POST /api/websearch/test` | Runs one real search, fetch, or media search: body `{tool, query, limit, url, maxBytes}` — `tool` is `search`, `fetch`, or `media`; `media` uses `query` and `limit` like `search`, except `limit` is the per-kind page size (1 to 20, default 5 when omitted) and the body has no `page` — the test always asks page 1. `200 { output?, text?, error?, durationMs }`; a failed call is an answer, not an error. With `backend=acp` and `tool=search` the test runs the configured agent path like a production search, including its Searchwire fallback. An empty query or URL, or an unknown tool, is `400`; a tool that is not available is `409`. |
| `GET /api/tools?conversationId=<id>` | Registered tool catalog for that room: `name`, `description`, `parameters`, `enabled`, `permission`, `server?`, `external?`. `server` is the MCP server that provides the tool, absent for a tool NusaShell runs itself; `external` is `true` when the owner added that server, absent otherwise. Without `conversationId`, uses the local starting catalog. Returns `404` when no tool catalog is wired. This is the registered set, not the room's wire surface: in a provider room the declared `tools[]` carries only the fixed tools plus the harness-owned `ask_owner`, `mcp_search`, `mcp_call`, and `tool_load` (and `summary` while folding). The rarely used built-in families — browser, media, chat, and parts of board, conversation, and memory — join `tools[]` only after the room activates them with `tool_load` or a direct call, and the owner's external MCP tools — listed here under their server-prefixed names — are reached through `mcp_search` (keyword, or `select:<ref>` for the full schema) and `mcp_call` (`{ref, arguments}`) instead of being declared or callable by name. |
| `GET /api/fs/browse?path=&workspaceFiles=` | Directory listing for workspace pickers — `{ "path", "parent", "roots": [{"name","path"}], "entries": [{"name","path","hidden","workspaceFile"?}], "truncated"?: true }`. Empty `path` defaults to the owner's home; `parent` ascends toward the filesystem root and `roots` lists `/` (or the present drive letters on Windows), the level above a drive root. `path` must be absolute (`400`); missing directories are `404`, unreadable `403`. Without the optional flag the listing is directories only. `workspaceFiles=true` — the only accepted true value; another nonempty value is `400` — adds regular files and links to regular files whose names end in `.code-workspace`, case-insensitive, marked `workspaceFile: true`; directories still list first. Listings cap at 1000 entries (`truncated: true` when more remain). |
| `GET /api/fs/list?path=&q=&hidden=&offset=&limit=` | This route and those below it down to `text` take `container=<id>` and then work in that container, which has no trash and where a deleted container is `404`. One page of a directory for the Files pane — `{ path, parent?, roots: [{name, path}], entries: [FileEntry], total, offset, limit, hasMore }`. `FileEntry` is `{ name, path, kind: "folder"\|"file", size?, modifiedAt?, hidden? }`; `size` is a file's only. Folders come first, then files, each by name without case. Symlinks are followed; an entry that is neither a folder nor a regular file, or a link that leads nowhere, is left out. `q` keeps the names that hold every word of it, `hidden=1` includes dotfiles, and both are applied before paging: `total` counts what matched. `limit` defaults to 500, at most 1000. `roots` is the list `/api/fs/browse` answers. Same path rules as `/api/fs/browse`. |
| `POST /api/fs/entries` | Body `{dir, name, kind: "folder"\|"file"}` creates an empty folder or file → `201` `FileEntry`. `409 name_exists` when the name is taken. |
| `POST /api/fs/rename` | Body `{path, name}` → `200` `FileEntry` under its new name. `409 name_exists`. Changing only the letter case works on a file system that ignores it. |
| `POST /api/fs/transfer` | Body `{action: "copy"\|"move", paths: [...], dir, onConflict?: "fail"\|"replace"\|"keep_both"}` copies or moves up to 1000 entries into `dir` → `200` `FileResult`. `onConflict` defaults to `fail`: when any name is taken nothing is done and the answer is `409 name_exists`, with the names in `detail`. `replace` overwrites files only; a folder on either side is `409 folder_conflict`, because folders never merge; two entries of one request that share a name are both kept. `keep_both` adds ` (2)`, ` (3)` … before the extension. Copying an entry into the folder it is in always keeps both; moving it there does nothing. A folder cannot go into itself (`400`). Links are copied as links. A move to another disk copies first and then removes the original; `source_kept` in `failed` means the copy was made but the original is still there. |
| `POST /api/fs/delete` | Body `{paths: [...], permanent?: boolean}` → `200` `FileResult`. Without `permanent` the entries go to the system trash; `trash_unavailable` in `failed` means this place has none, and the client asks before it sends `permanent: true`. A link is deleted, never what it points at. |
| `PUT /api/fs/upload?dir=&name=&onConflict=` | The raw `application/octet-stream` body becomes a file → `201` `FileEntry`. `onConflict` as above. The body streams to a temporary file beside the target and appears under its name only when it is complete. At most 4 GiB (`413 input_too_large`). |
| `GET /api/fs/text?path=` | A text file for editing — `{ path, text, digest }`. UTF-8 up to 1 MiB: larger is `413 input_too_large`, anything else is `400 not_text`. |
| `PUT /api/fs/text` | Body `{path, text, digest}` replaces the file → `200` `{ path, text, digest }` as stored. `digest` is the one the client read; `409 file_changed` when the file differs from it now. The write is atomic, keeps the file's mode, and follows a link to its target. `400 not_text` for text with a NUL character, `403 access_denied` for a read-only file. |
| `GET /api/fs/code-workspace?path=` | Reads a `.code-workspace` JSONC file and resolves its local roots → `{ folders: [...], nusashell?, skipped? }`. A folder entry uses either `folders[].path` — relative to the workspace file or absolute — or `folders[].uri` for a local `file:` URI (empty host or `localhost`; a Windows drive URI resolves only on Windows). Remote schemes and entries that are missing, unreadable, or not directories appear in `skipped` in file order using their original spelling. Canonical duplicate roots collapse. `nusashell` may carry `name`, `instructions`, `pinned`, `memoryGlobalEnabled`, `memoryProjectEnabled`, and `localModelsOnly`; each scalar is optional, so absent is distinct from false or empty. A malformed file, one without a valid `folders` array, or one with no usable root is `400`. |
| `PUT /api/fs/code-workspace` | Body `{dir, name, folders, nusashell, digest?}` writes a workspace file without changing any project → `200` `{path}`. `name` is one file name ending in `.code-workspace`; folder paths are written relative to `dir` when possible. `nusashell` carries the optional project scalars above. Without `digest` the target is created atomically with no clobber; if it exists the answer is `409 name_exists` with the existing file's `digest` as a structured problem field. A confirmed write sends that digest: the existing file must still match (`409 file_changed` otherwise), must be valid JSONC, and its unrelated top-level fields such as `settings` are preserved while only `folders` and `nusashell` are replaced. A stale or missing target never becomes a create. Writes are capped with other text files at 1 MiB. |
| `GET`/`PUT /api/fs/meaning-consent` | Per-folder consent for meaning search over workspace files — `{ "path", "enabled" }`. GET takes `?path=<abs path>`; PUT takes body `{ "path", "enabled" }` and answers the same shape. `path` must be a readable directory (`400` otherwise); the stored key is its normalised absolute path and a missing row reads `enabled: false`. |
| `GET /api/context?conversationId&providerId&modelId` | Composer-footer stats — `{ "estimate", "total" }`: estimated live input tokens and the bound model's input allowance. `conversationId` is optional — a fresh room still resolves `total` when `providerId`+`modelId` name a known model. |
| `GET /api/update` | Cached newest-release picture: `{ current, enabled, installable, latest, available, publishedAt, releaseUrl, notes, installCommand, checkedAt, error }`. The newest release is the highest published tag of the form `X.Y.Z`; `desktop-vX.Y.Z` releases belong to NusaShell Desktop. The release lookup re-runs only when the server's one-hour cache is stale; a failed lookup is reported in `error`, not as an HTTP failure. `enabled` is `false` for dev builds, which never check. |
| `POST /api/update/check` | Forces a fresh release lookup and answers the same picture. |
| `POST /api/update/install` | Starts the in-app install of the latest release as one background job: download, verify against `SHA256SUMS`, stage beside the binary, replace it, restart. Answers `202` with the first progress state. Only one install runs at a time; refusals are `409` (see the error model). |
| `GET /api/update/install` | Progress of the current or most recent install: `{ state, phase, version, bytesDone, bytesTotal, restart, error }`. `state` is `idle`, `running`, `succeeded`, or `failed`; `succeeded` means the restart is queued, and the new version answers once it is up. |
| `GET /api/update/desktop` · `POST /api/update/desktop/check` | The same picture as `GET /api/update` and `POST /api/update/check`, for NusaShell Desktop: releases tagged `desktop-vX.Y.Z`, compared with the version of the installed Desktop executable, read on every request. `enabled` is `false` when Desktop is not installed or this platform does not update it here (on Linux, apt or the installer updates it); `installable` is `true` on Windows x64 and macOS when this server is the installed binary. `installCommand` is the Windows installer with `-Desktop`, `install.sh` with `--desktop` on macOS and on Linux without `apt-get`, or `sudo apt update && sudo apt upgrade` on other Linux systems. |
| `POST /api/update/desktop/install` · `GET /api/update/desktop/install` | Starts and reports the Desktop install like `/api/update/install`, with the same `409` refusals: download the release file for this machine, verify it against `SHA256SUMS`, and put it in place: on Windows `NusaShell-Desktop-<version>-win-x64.exe` runs silently; on macOS `NusaShell-Desktop-<version>-mac-<arm64|x64>.zip` is unpacked and swapped in for `~/Applications/NusaShell.app`. Either way a running Desktop is closed and reopened. Core does not restart, so `restart` is `installer` and `succeeded` means the installer finished. |
| `GET /api/backup/preflight?categories=a,b,c` | Sizes a selection before it runs: `{ categories: [{category, size, units}], whole, includesCredentials, busyThreads: [{conversationId, title, running, queued}] }`. `categories` is required — empty is `400 backup_no_categories`, an unknown name `400 invalid_argument`. Every category combination is exportable: a partial `settings` or `memory` selection carries the DB-backed domains as JSON documents under `domains/` in the archive. |
| `POST /api/backup` | Body `{categories: [...], password?}` starts one background job and answers `202` with the first progress state. Only one job runs at a time — a ready archive still waiting for download counts as busy (`409 backup_busy`) until downloaded, discarded, or expired. `400 backup_no_categories`, `400 invalid_argument` (unknown category). The password is used to seal the archive and is never stored or echoed. |
| `GET /api/backup` | Progress of the current or most recent backup: `{ id, state, phase, unitsDone, unitsTotal, bytesDone, bytesTotal, current, sealed, fileName, fileSize, expiresAt, skipped, error }`. `state` is `idle`, `running`, `succeeded`, `failed`, or `canceled`; `expiresAt` is null until `succeeded`. |
| `GET /api/backup/download` | Streams the ready archive — `application/zip` unsealed, `application/octet-stream` for a sealed `.nsbak` — with `Content-Disposition: attachment`, `Content-Length`, `Cache-Control: no-store`. The file is deleted once fully delivered; an interrupted download keeps it until expiry so the browser can retry. `409 backup_not_ready` when nothing waits. |
| `DELETE /api/backup` | Cancels a running job and/or deletes a ready archive; `204`, state back to `idle`. |
| `POST /api/restore/upload?name=` | Stages a backup archive for restore: the raw `application/octet-stream` body streams into `<storage.dir>.restore-staging/` — never buffered whole, capped at 16 GiB (`413 restore_too_large`) — reporting `uploading` with a live `bytesReceived` count while it runs. A plain `.zip` is verified against its manifest in the same call; a sealed `.nsbak` answers `locked` and waits for unlock. Answers `200` with the intake `{state, name, size, bytesReceived, sealed, reason}` — `state` is `idle`, `uploading`, `locked`, `invalid` (with `reason: {code, detail}`), or `ready`. A new upload replaces any staged intake; one during an upload or confirm answers `409 restore_busy`. `409 restore_unavailable` when the staging area cannot be created. |
| `POST /api/restore/unlock` | Body `{password}` decrypts a `locked` intake and validates the result — `200` intake (`ready` or `invalid`). `400 restore_wrong_password` ("wrong password or damaged file") keeps the sealed upload staged for a retry; `409 restore_not_locked` when nothing sealed waits, `409 restore_busy` during an upload. The password is used for this call only — never stored, logged, or echoed. |
| `GET /api/restore` | `{intake, preview, lastResult, confirm}` — the staged intake plus, once `ready`, the preview of what a restore would do: `archive` (manifest facts: categories with file/byte counts, `whole`, `includesCredentials`, `hasOwnerPassword`, `migrationNumber`), `modes` (`replace` only for a whole archive, `extend` whenever the archive declares a category; replace first only when whole with the database, first is default), `threads` (`inArchive`/`current` counts, `overwritten`/`removed` room refs, `added` count), `collisions` (the room label/title renames an extend would apply — `conversationId`, `kind`, `old`, `new`), `missingPaths` (absolute paths the archive's config.json and project folders name that do not exist here), `interrupted` (busy threads a restart would cut), `login` (`kept`/`ask`/`none` per D9 — `ask` defaults to No), and `stagingPath`. `preview` is null until `ready`; `lastResult` is the last apply's outcome record or null — for an extend it also carries `overwritten` room refs, per-room `renames` (`id`/`oldLabel`/`newLabel`/`oldTitle`/`newTitle`), `counts` of placed items per category plus merged domain-document totals, `skipped` (relative names of browser profiles left unrestored because their effective directory resolves outside the storage lease), and `login`; `confirm` is the confirm job's progress. |
| `DELETE /api/restore` | Drops the staged intake and its staging directory — canceling an in-flight upload; `204`, state back to `idle`. |
| `POST /api/restore/confirm` | Body `{mode, categories?, restoreOwnerPassword?}` consumes a `ready` intake: for `replace` the archive's `storage/**` extracts into staging `root/`; for `extend` the selected categories extract into `extend/` (`categories` is required — a non-empty subset of the archive's declared categories: `chats`, `uploads`, `logs`, `settings`, `memory`, `credentials`). File payloads land under `extend/storage/`; merge inputs — `config.json`, the scoped `domains/*.json` documents, the private `storage/nusashell.db`, and the credential pair `storage/secrets.db`/`secrets.key` — land under `extend/input/` and never publish directly. Either way `pending.json` is written — for extend it also carries the room-rename decisions taken against the live rooms now — `archive.zip` is deleted, and the restart that applies at next boot is requested: `202` with the job's `Progress` (`state`/`phase`/`filesDone`/`filesTotal`/`bytesDone`/`bytesTotal`/`restart`/`error`). `409 restore_busy` during an upload or confirm, `409 restore_not_ready` without a validated intake, `400 restore_mode_unavailable` for a mode the preview does not offer, `400 restore_invalid_choice` for missing/undeclared extend categories or `restoreOwnerPassword` without an `ask` login outcome. |
| `GET /api/restore/confirm` | The running or last confirm job's `Progress`; `state` `idle` before any confirm. |
| `DELETE /api/restore/result` | Removes `restore-result.json` from the storage root; `204`, `lastResult` reads null after. |
| `GET /api/skills?workspace=&q=&group=&offset=&limit=` | The Skills page — `{ data: [row…], total, catalog, counts, offset, limit, diagnostics, learned }`. `q` is a case-insensitive substring over `name`, `description`, and `path` — the whole trimmed query as one substring; `group` is a comma-separated list of the display groups `learned`, `owner`, `builtin`, `plugin`, empty meaning all, and any other value is `400`; `offset` defaults to 0 and `limit` to 100, at most 200 (`400` outside the range or on a non-integer). `data` is one page in group order — `learned`, then `owner`, then `builtin`, then `plugin`, name ascending inside each group; `total` counts the rows matching `q` and `group`; `catalog` counts the rows with no filter; `counts` is the per-`group` breakdown over the rows matching `q`, ignoring `group` — the filter chips' numbers. Each row carries `name`, `description`, `source` (the root the skill was found under), `group` (the display group `source` maps to: `nusashell` is `learned`; `global` and `workspace` are `owner`; `builtin` and `plugin` keep their names), `path`, `command` when it is a plugin command, and `digest` — the whole file on disk, the value a delete sends back. `learned` is `{dir, count}`: the learned root's absolute path and how many learned skill folders it holds. A file that cannot be read as a skill is named in `diagnostics`. Reading writes nothing. |
| `GET /api/skills/{name}?workspace=` | One skill's preview — `{ "data": { name, command?, description, source, digest, body, frontmatter, tree, truncated } }`. `body` is the expanded source, frontmatter included (plugin variables expanded; sensitive user-config values expand to empty). `frontmatter` lists every declared key other than `name` and `description`, sorted by key, as `{key, value}` — a scalar as plain text, null as `""`, a nested map or list as compact JSON. `digest` is the whole file on disk — the value a delete sends back. `tree` lists the resolved skill directory's entries sorted by path — `{path, kind, size, preview}` with `kind` `file` or `dir`, `preview` `text`, `markdown`, `binary`, or `oversize` (empty on a directory), paths relative to the skill directory and `SKILL.md` at the root; the tree is the resolved skill's, so a shadowed skill's directory is never walked, and a symlink escaping it is not listed. A plugin command row answers `command: true` and a tree of exactly one file — the command file itself. `truncated` is true when the directory held more than 500 entries; `tree` is then the first 500 the walk reaches, in walk order — a prefix, not a sample. Preview bounds: `binary` is a NUL byte or non-UTF-8 in the first 8 KiB and wins over the size rule; a text file over 262144 bytes (256 KiB) is `oversize`; `*.md` is `markdown`; other UTF-8 text is `text`. Plugin entries are read-only; reading writes nothing. |
| `GET /api/skills/{name}/files/{path}?workspace=` | One supporting file's text — `{ "data": { path, content, truncated } }`. `path` is the slash-separated tree path, matched whole — nested paths keep their slashes. Only a tree node whose `preview` is `text` or `markdown` reads: `404` `not_found` for a path the tree does not list (a symlink escape is never listed, and traversal cannot name one) or for an unknown skill, `400` for a directory or a `binary`/`oversize` file. `content` is the file's UTF-8 text, confined inside the resolved skill directory; `truncated` is always `false` — the read refuses files past the preview bound rather than cutting them. A plugin command row's one file answers the same expanded source `body` carries. |
| `DELETE /api/skills/{name}?workspace=` | Body `{digest}`: removes one **learned** skill — its folder under the learned root, `SKILL.md` included. `digest` is the live file bytes the page showed — it must match the file on disk now. `204`; `400` when the name is empty or the digest missing, when the name is a builtin or an owner-authored file (detail names which), or when the skill does not live in the learned root; `404` when the name is unknown or no longer live; `409` when the file bytes changed since the page read them. |
| `DELETE /api/skills` | Resets the whole **learned** library — no body, no `workspace`: `{ removedSkills }`, how many learned skill folders went. The live root is renamed to a reserved hidden quarantine, an empty root is recreated, and the quarantine is removed — a retried reset finishes what an interrupted one started. Owner, builtin, plugin, and workspace roots are never touched, so a name another root holds simply becomes visible again. `200`; `500` when the wipe failed partway — safe to retry. A reset on an already-empty library removes nothing and answers zero. |
| `GET /api/ws` | WebSocket upgrade — `101`; frames defined in [`websocket.md`](./websocket.md). |
| `PUT /api/desktop/browser-bridge` · `DELETE /api/desktop/browser-bridge` | The desktop shell's native-browser lease — see [Desktop native browser](#desktop-native-browser). Auth is `Authorization: Bearer <desktop-bridge.key>`: no session and no CSRF, exempt from the session middleware like `/api/hooks/*`, and from the `Origin` requirement only when no `Origin` is sent — a presented `Origin` is still checked and `Host` always applies. `PUT` body `{"endpoint":"http://127.0.0.1:<port>/mcp","token":"<64 lowercase hex>"}` installs or refreshes the lease (`204`, a same-credential refresh included); `DELETE` body `{"token":"<64 lowercase hex>"}` releases a matching lease and always answers `204`. `400 invalid_argument` (`desktop browser bridge request is invalid`, or `desktop browser bridge endpoint is invalid` for a refused endpoint), `401 unauthenticated` (`desktop browser bridge credential is not accepted`), `413 input_too_large` (`desktop browser bridge request is too large`), `503 unavailable` (`desktop browser bridge did not answer the MCP handshake`). |

**File actions.** The `/api/fs` actions work with the rights of the user NusaShell runs as, on any absolute path, like the listing does. `FileResult` is `{ done: [FileEntry], failed?: { path, code, detail } }`: entries are handled one by one, the deepest path first, so a folder and something inside it can be in one request. The first one that fails stops the rest, and `done` says what already happened. A path given twice counts once. A delete's `done` entries are what was removed. A name is one path segment: not empty, `.`, or `..`, at most 255 bytes, with no slash, backslash, or control character, and on Windows none of the names and characters Windows reserves (`400 invalid_argument`). File system and drive roots, the home folder, NusaShell's data folder, and every folder that holds one of them cannot be renamed, moved, or deleted (`400 protected_path`).

There is intentionally **no `POST /api/conversations`** and **no
`PATCH /api/providers/{id}`**: sending a message *is* conversation
creation (`turn.send` upserts the room — a null or absent
`conversationId` gets a server-minted `c_<base32>` id), and provider
mutation *is* full replacement via `PUT`. Inventing soft-partial
endpoints would only fork the semantics.

### Desktop native browser

The desktop shell runs one native browser — Electron `WebContentsView`
tabs behind a private loopback MCP bridge — and registers it with
whichever Core is running as a **lease**. Desktop attaches to a Core
already answering (the default `http://127.0.0.1:10994/`, or the port
`NUSASHELL_ELECTRON_CORE_PORT` names) or starts one only when none
answers; both paths register the same bridge.

- **Shown in the Browser panel.** The desktop window draws the room's
  active tab inside the thread's Browser panel, where the live view
  would sit. The web client renders the panel from `native` and `tabs`;
  the shell reads the panel's slot (see the web chapter), not a bridge
  call.
- **The lease.** Desktop `PUT /api/desktop/browser-bridge` every 5 s
  with the bridge's `/mcp` endpoint and a per-run token; the lease lives
  15 s after the last successful PUT. `DELETE` on quit releases it at
  once. A Core restart drops it — Desktop re-registers on its next tick,
  and rooms answer chromedp until then.
- **Core-wide override.** While a lease is live, *every* room's browser
  calls use Desktop's Chromium tabs — the Web UI, the desktop window,
  channels, and automations — with no per-room or per-socket binding.
  Tabs are keyed by room in the bridge, so each room keeps one browser
  state and the Electron window and the web UI see the same tabs.
- **Supported while live:** open and navigate
  (`POST /api/conversations/{id}/browser`, `POST …/browser/tabs`),
  status, the tab list and switches (`GET …/tabs`,
  `PUT …/tabs/{tab}/active`, `DELETE …/tabs/{tab}`), history
  (`POST …/browser/history`), reload and stop (`POST …/browser/reload`,
  `POST …/browser/stop`), find in page (`POST …/browser/find`), zoom (`PUT …/browser/zoom`), device presets (`PUT …/browser/device`,
  `emulate`-equivalent), snapshot — the same ref-stamped text the
  chromedp path returns — screenshot (PNG `image/png` from the Desktop
  bridge; `browser_take_screenshot` stays JPEG), click and hover by ref
  or xy, mouse move by xy, `press_key`, scroll, select option, fill —
  plain fields batched, secret-referencing fields through the secret
  type sequence (`[[env:NAME]]` resolves and masks exactly as on
  chromedp; the value travels only through `Input.insertText`, never a
  page expression) — type, wait for (text,
  time), evaluate (`browser_evaluate`, `POST …/browser/eval` — promises
  awaited, a page exception is `422`), the page console
  (`browser_console_messages`, `GET …/browser/console` — the same
  document-start tap the chromedp path installs fills the buffer), init
  scripts (`browser_add_init_script`, `browser_remove_init_script` — the
  room keeps the list and every native tab, present and future, gets it
  at document start), the network log (`browser_network_log` — the same
  `NetFilter` and `{entries, next}` answer; the bridge records each tab's
  Network domain events into a bounded ring the Core drains lazily, so a
  burst between reads still lands, capped like the chromedp log), wait
  for response (`browser_wait_for_response` — the same poll, timeout,
  and `408` text), WebSocket routes (`browser_route_ws`,
  `browser_route_ws_clear` — the same `wsShimJS` document-start shim the
  chromedp path installs, re-applied per tab; `reload` reloads every tab
  of the room), request routes (`browser_route`, `browser_route_list`,
  `browser_route_clear` — agent tools served by the lease, with no REST
  route: the room keeps the same rule list the chromedp session does,
  every live tab arms the bridge's Fetch domain, and Core answers each
  pause through the same domain decisions, so fulfill, abort, delay,
  continue, header ops, and `times` behave as on chromedp), annotation
  (`POST …/browser/annotate`,
  `…/annotate/preview`, `…/annotate/clear` — the same descriptor,
  badge, PNG capture, and pick store; the pick comes from the
  in-page listener `PUT …/browser/annotate/mode` arms — annotate marks
  the page in place: while annotate mode is on, hovering outlines the
  element under the pointer, a click picks it, and a drag picks a
  region; the page does not receive those pointer events — and the
  status read reports them as `annotation.pick`), the agent lock, and the login vault — the same document-start tap the
  chromedp session bundles captures submits into a per-room drain that
  feeds `CaptureLogin` (a login captured on a native tab belongs to
  that tab's profile), the status read's `loginOffer` reports the
  pending offer, and the owner answers it and picks autofills through
  `POST …/browser/login-offer` and `POST …/browser/logins/{loginId}/autofill`;
  the agent's `browser_vault_fill` fills the page's saved login — or
  answers the tab's open `authPrompt` with a login saved for its
  origin — without ever seeing the password — and browser profiles: the list
  (`GET /api/browser/profiles`), the per-thread switch
  (`PUT …/browser/profile`), restart and delete
  (`POST …/profiles/{name}/restart`, `DELETE …/profiles/{name}`),
  saved logins per profile, and address history recorded when a native
  page finishes loading — and close
  (`DELETE /api/conversations/{id}/browser` sweeps every tab,
  best-effort).
- **A page's popup becomes a tab.** A link with `target="_blank"`,
  `window.open`, a form that targets a new window, and a Ctrl or middle
  click open a tab in the same profile, and it becomes active. The page
  keeps its `window.opener`, so a sign-in popup can report back and close
  itself; the tab that opened it is then active again. It takes over the
  opener's device, identity, init scripts, and routes. Only `http` and
  `https` addresses and an empty window open.
- **Tab create and select answer no image.** While a lease is live,
  creating and selecting a tab answer no image. `take_screenshot`
  answers `502 upstream_error` until Desktop's pane shows that tab.
- **Input needs a shown tab.** While a lease is live, click, hover,
  type, key, and scroll on a tab that Desktop's Browser panel does not
  show answer `409 conflict` (the desktop browser tab is not shown in
  the Browser panel).
- **Still `501 not_implemented` while live, each lifted by a later
  phase:** paste files, profile import (`GET …/import-sources`,
  `POST …/imports`), and the live view `GET …/browser/ws`. Read-only
  stored data (a saved annotation pick, the logins and profiles lists,
  the address history) is unchanged.
- **Profile settings apply when a tab of the profile opens**, not to
  tabs already open — a switch, restart, or delete takes effect on the
  next open. `exec`, `window`, and `args` are process-level in
  chromedp and have no Desktop equivalent: they are recorded and
  reported in the profile's `notApplied`. Extensions load only as
  unpacked directories holding a `manifest.json`; anything else is
  reported in `notApplied`, never silently dropped. A deleted profile's
  partition folder stays on disk — Electron cannot delete a live
  partition — so the next open of that name starts from empty storage,
  not a removed directory.
- **The lease's page, device, and tabs are read from Desktop** — the
  status answers the bridge's live `state` for the current tab (bounded
  2 s; a failure is the fixed `502` problem), never a page state Core
  remembered.
- **Addresses follow the chromedp rule, minus two shapes:** a bare host
  gets the same scheme (`https://`, or `http://` on the local network);
  `about:blank` and a URL with credentials are `400`, like any scheme
  other than `http` and `https`.
- **A live lease never falls back.** When the bridge calls fail, the
  room answers the fixed problems — `503 unavailable` (`the desktop
  browser preview is unavailable`), `502 upstream_error` (`the desktop
  browser preview could not complete the operation`), `404 not_found`
  (`the desktop browser tab is not open`, or `the desktop browser
  preview has no open tab`) — never a silent chromedp switch. Lease
  expiry or release returns rooms to chromedp and drops the remembered
  native tabs.
- **The credential** is `desktop-bridge.key` in the Core's data
  directory — `$XDG_DATA_HOME/nusashell/` when set, else
  `~/.local/share/nusashell/` (Windows uses `LOCALAPPDATA` with the same
  rule as `serve install`) — mode `0600` in a `0700` directory, created
  by `nusashell serve` at startup when absent or malformed. It is never
  logged or returned.

### Built-in browser MCP image results

In ACP and provider rooms, an image returned by a built-in browser tool
(e.g. a viewport screenshot or page-mark image)
is kept once under `<storage>/conversations/<id>/tool-output/` for the calling
thread. The text contains `Saved image: <absolute path>` for reuse. The MCP
result also contains an inline image when it is at most 1 MiB. Provider rooms
carry the same kept file as a content-pinned tool output attachment, not a
second copy, including when the image exceeds the MCP inline limit. Text-only
results do not write a file; if the image cannot be saved, the tool reports a
failure. This does not change live-view frames or the owner's annotation uploads.

### Computer use

Optimus — the desktop controller NusaShell installs on the owner's
machine — reaches models as the built-in MCP server `computer`, a name
reserved like the other built-ins: an owner- or plugin-managed server may
not claim it. The server is contributed to the runtime only while Optimus
is installed and `computer.enabled` is on; it offers six tools —
`look`, `act`, `act_consequential`, `open`, `windows`, and `permissions`
(`listen` is never offered; it needs Mercury's voice protocol). The owner's
`computer.pace` and `computer.overlay` choices ride to Optimus as plugin
settings on every server start. The status read's `readiness` probes the
screen for real: a `look` call with capture disabled must still enumerate
a display before `permissions` answers, so a server with no desktop
session reports `ready: false` with the probe's error rather than a
permissions text it cannot honour.

In an owner room with a person present, computer tools run without
asking once computer use is installed and switched on; moving the mouse
stops Optimus and hands control back.

A turn that is not an owner room with someone present — a
contact-scoped turn, an automation run, or one with no answer surface —
is refused every computer tool, `look` included, with "computer use is
only available in the owner's own rooms with someone present". ACP agent
sessions follow the same boundary: contact-scoped and automation turns
are never given the server, while an owner room's session receives it and
answers its own permission prompts.

Screenshots the tools return are kept once under the conversation's
`tool-output/` like every tool image. Every tool image in a thread's history
goes to the model with each request, browser screenshots included; NusaShell
sets no count of its own. The only limits are the model's `maxImages`, when
declared, and the provider's: at either one the thread is compacted, which
seals the older images, and the turn goes on. A provider refusal counts when
it is a `400` or `422` about too many images in one request.

### Source control

A thread's side pane has a Git tab over the folders its place holds. Repository
routes take the place as the `conversationId`, `projectId`, or `workspace`
query parameters, and `root` names one of the place's folders as
`GET /api/git` lists it. The tab appears when a folder has a repository or
the server reports that Git is missing. A folder git does not serve carries a `reason` — `git_missing`
(no usable Git executable on the host), `missing` (the folder does not
exist), `not_a_repository`, or `error` — and `detail` carries the reason's own words: git's for a refusal, the OS's or the executor's otherwise.

`GET /api/git/install` has no place parameters. It answers `{installed, canInstall}`
and, when Git is missing, the applicable `method`, `guide`, `commands`, and
`guideUrl`. The Git tab and Settings → Plugins use the same offer. `POST /api/git/install`
takes no arguments and resolves the offer again before running it. It answers
the installed offer once Git is usable. A manual-only offer is `409 git_install_manual`,
an install in progress is `409 git_install_running`, and a failed installer is `502`.
Linux only runs package managers as root or with non-interactive sudo access.
Container guidance shows commands to run as root inside the container. Windows uses WinGet when available.
macOS uses Homebrew or guides the owner through Apple's Command Line Tools prompt.

Git-backed plugin install, update, and marketplace add or refresh can return
`409 git_missing` before cloning. Installing an entry from an already-added
marketplace can also report the missing dependency as `409 plugin_needs_program`.

Git runs as the host's own `git` binary, so the owner's configuration,
credential helpers, and SSH agent apply. NusaShell stores no git credential.
git's terminal credential prompts are off (`GIT_TERMINAL_PROMPT=0`), so a
missing HTTPS credential fails rather than waiting; an SSH passphrase prompt is
not covered by that switch. `pull` is `--ff-only`: a branch that would need a
merge commit or a rebase is refused, never merged.

A mutation acts only on a path whose record the live status still holds: stage
on a work-tree change, an untracked path, or a conflict; unstage on an index
change; discard on a tracked work-tree change (`untracked: false`) or an
untracked path (`untracked: true`). Otherwise the answer is `409 conflict`
naming the file, and the whole batch is refused before git runs. `{ all: true }`
is the whole-index alternative to `paths` on stage and unstage — never both —
and is not bound by the 200-path batch limit. Stage-all is `409 conflict`
while the live status holds an unresolved conflict, because staging it would
mark the conflict resolved without anyone resolving it; unstage-all has no
such veto. Every mutation
answers a fresh reading taken after the operation, never the one before it. The reading a mutation checks is the live one, not a snapshot: a path is acted on as it is when the operation runs.

A diff's two sides come from the path's record:

| record | `staged` | before | after |
|---|---|---|---|
| index change | `1` | HEAD | index |
| conflicted | `0` | HEAD | work tree |
| work-tree change or untracked | `0` | index | work tree |

`discard` with `untracked: true` deletes the file from disk, and nothing is
kept. A tracked path, a folder, a path outside the repository, and a path
whose parent folder is a symbolic link are refused. A diff of a path that is a
folder on disk, such as a submodule, is `409 conflict` and says so.

Generate (`POST /api/git/message`) only fills the commit message: it sends
the utility model the branch, the recent commits (the root commit
excluded), every staged file's line counts, and per-file diff excerpts —
lockfiles, vendored trees, and binaries listed but not excerpted. The input
is sized to the model's context window — 64k tokens when the catalog does
not know it, minus a 4k-token answer reserve and a 5% margin, with the diff
excerpts taking what the other sections leave, small files whole and large
ones shared evenly. It never commits or stages. Without a utility model it
answers `409 utility_unassigned`.

The model has five minutes to answer, then the request is a `504`. The call
does not end with the connection that asked for it: a request from the same
place for the same repository, with the same input, joins the call still
running and gets its answer, so a client whose connection dropped asks again
without paying twice. Changing what is staged makes a new call. An answer is
not kept once the call ends.

### Native slash commands

A native command is an **action, not a turn**: it writes no message and emits
no `turn.*` frame. The catalog (`GET /api/commands`) is the one definition —
the native commands the room kind owns plus exactly the commands its agent
session reports. A native row recognized on a draft's first line dispatches as
a command, never as text for the model or the agent; an agent row rides the
agent turn as its command prompt. A name outside the catalog is ordinary prose.

`POST /api/conversations/{id}/commands` runs one, and the application — not
the transport — enforces every precondition:

- **Idle room.** A live `turn.send`/`turn.edit` refuses every command with
  `409 busy`; compaction, clearing, and copying history under a running turn
  are all unsound. The turn hub is the authority on "live", read through a
  late-bound hook (`UseLiveTurns`) wired at composition.
- **Room kind.** Native `compact` keeps its old meaning: harness/provider
  rooms only, a foldable tail required. It is not a native action in an agent
  room; calling the native endpoint with it there answers `409 unavailable`.
  When the agent itself reports `compact`, that row belongs to the agent and
  runs as the agent's command prompt instead.
- **Nothing to act on.** An empty room answers `400 nothing_to_compact`,
  `400 nothing_to_clear`, or `400 nothing_to_fork`; a non-empty room with no
  new foldable history answers `400 nothing_to_compact`.
- **Confirmation.** `clear` is destructive: without `confirm: true` (or the
  word `confirm` as its only argument, the shape a chat ingress sends) it
  answers `409 confirmation_required`.
- **Arguments.** `compact` and `fork` take none and `clear` accepts only
  `confirm`; anything else is `400 invalid_argument`, as is an unknown name. A
  refused command keeps the client's draft; only a `200` spends it.

`clear` keeps the room's identity — id, title, provider/model/effort/upstream
or agent binding and its options, workspace, environment, project, `@label`,
reply routing, pin, memory setting, and accumulated usage — and removes every
message, sealed segment, and conversation-owned tool-output file. The agent's
session handle and context report go with the history, so the next turn starts
a fresh one; the same release runs against the agent's own session.

`fork` creates a new room that is a full copy of the source's logical history
(sealed segments plus live tail, with message attachments and the tool-output
files they reference) and of its bindings, workspace, environment, project,
memory setting, and agent session options. It copies no `@label`, reply
routing, pin, approval rules, agent session handle, saved view, or usage
(starts at zero). The title is `<source title> (fork)`, except a source still
on its default title keeps it and auto-titles on its first send. The source is
never modified, and the copy becomes visible — to `Info`, `List`, and this
contract — only once its history is complete.

### Pagination, honestly

`GET /api/conversations` is backed by the repository's `List` — it reads
**all** conversation infos and the API slices the page afterward. The
order is `updatedAt` descending, but the list is **not a snapshot**: a
write between two page requests shifts offsets, so a client paging
through a live list can see duplicates or gaps. That is accepted for a
single-seat UI; cursor pagination is a contract change if it ever
matters.

`GET .../messages` is backed by `LoadAt(start, end)` over the global
logical history (sealed segments first, then the live tail). The
response carries `effectiveStart`, `nextStart`, `total`, and `hasMore`
so the client can page in either direction without caching semantics —
but the same caveat applies: indexes move when a turn appends or an edit
rewrites history. After any `turn.completed`/`turn.failed` frame a
client should re-fetch rather than merge.

`GET /api/providers` uses the same offset/limit envelope — the transport
slices the application's `InspectList` result (sorted by id). Provider
writes are rare, so offset drift is mostly theoretical, but the same
best-effort rule applies. `GET /api/tools` resolves the selected room's
registered catalog when `conversationId` is present and stays unpaginated.

### Settings semantics

`GET /api/settings` returns the **effective persisted** configuration —
the JSON file as stored on disk, merged over `default` struct tags;
what a restart would load, not a snapshot of the running process. It is
projected to leaves that are safe to show a browser: `server.*`
(`server.{port,bind,hosts,public_url}` — listen port, listen address, accepted host
aliases, and the public URL a reverse proxy answers at; the URL opens no
listener, and its host is folded into the accepted aliases), `conversation.*`, `service.*`, `log.*`,
`notifications.desktop`, `notifications.sidekick`, and one `notifications.events.<category>` leaf per notifiable event (`reply_ready`, `approval`, `turn_failed`, `automation`, `update`, `boss_report`, `boss_urgent`, `contact_request`, `test`),
`skills.runtime_prefetch`, `memory.{enabled,learn,consolidation,rerank,maintain.at}`, `search.backfill`, `boss.enabled`, `boss.workspace`, `boss.heartbeat`,
`boss.heartbeat_interval`, `boss.watch_exit`, `boss.watch_turns`, `boss.watch_disk`, `boss.watch_crashes`, `chats.workspace` (the root each linked chat's room keeps its own folder under, `~/nusashell/chats` by default), `media.{reading_consent,stt_offline_model,stt_offline_language}` (the read_media consent switch and the offline speech model and language hints), `computer.{enabled,pace,overlay}` (the computer-use switch — default off — the `natural`/`fast` action pace, and the pointer-ring overlay — default on),
`browser.showAgentPages` (default on — whether NusaShell opens the local pages and single documents a thread's agent turn produces; read when a turn starts, so a PATCH applies to the next turn), and
`models.*` (`models.{threads,chat}.{agent,provider,model,effort}` plus `models.threads.fusion` — `threads` is what a new WebUI thread starts on;
`models.utility.{agent,provider,model}` and `models.{embedding,rerank,transcription,image,video,speech,music,vision,guard}.{provider,model}`). `memory.enabled` is `on` or `off`, `memory.learn` is `on` or `off` (default `on`) — the nightly pass's learned-about-the-owner step, which keeps the stored learned lines but delivers none while off, `memory.consolidation` is `suggest` or `off`, `memory.rerank` is a JSON boolean that defaults to `false`, and `memory.maintain.at` is `off` or a local `HH:MM` (default `03:00`) scheduling the nightly memory pass; each is read on use, so a PATCH applies at once. `search.backfill` (default off): also index thread messages written before the Embedding model was set. While enabled, assigning or changing the Embedding model schedules a history sweep on the next poll (about 30 seconds if idle), without restarting. This re-embeds old messages on the new model and can incur embedding costs. Off: only newer messages are indexed for meaning search. `conversation.idle_compact` is `on` or `off`, default `on`, with `conversation.idle_compact_lead` a duration (default `60s`) and `conversation.idle_compact_min_tokens` an integer (default `32000`) — see [Idle compaction](#idle-compaction). `conversation.auto_continue` is a JSON boolean, default `false` — the server default a room's `autoContinue: "inherit"` follows for resuming interrupted turns; a room overrides it with `on` or `off` through `PATCH /api/conversations/{id}`. The leaf is read on use, so a PATCH applies to the next check. `server.hosts` is a JSON
array of host aliases without ports. It excludes server internals (`App`
metadata is never marshaled) and local paths (`storage.dir` — a
filesystem location, not a UI concern). `chats.telegram.api_base`, `chats.whatsapp.endpoint` and
`chats.whatsapp.root_key` are process settings for development against a
fake server (FakeChannels), read at startup, never exposed in Settings.

`PATCH /api/settings` takes `{"values": {key: value, …}}` where each
`key` is a dotted path to a **leaf inside the projected document** (e.g.
`conversation.max_turn_steps`, `server.hosts`,
`models.utility.model`, or `skills.runtime_prefetch`) and each `value` is a JSON literal — `null` is
rejected, and an empty `values` is `400`. Writes go through
`application/setting.SetMany`, which applies every key, validates the
whole resulting document once, and writes it atomically — all or
nothing, so a role's provider and model change together. Keys outside
the projected surface (`storage.dir`, section paths, unknown keys) are
`400`. An illegal value for a projected leaf is `400` `invalid_argument`
and `detail` names that leaf.

A write touching `server.*` is also vetted against the owner password:
when the candidate's listen settings would require the login
(`server.auth` resolving through the candidate's bind/hosts) and the
database holds no owner password, the write is refused `409`
`owner_password_required` — accepting it would strand a UI-only owner
with no way to log in. Nothing is written; the page answers the code
with the password dialog and sends the same leaf again once a password
exists. `nusashell config set`/`unset` applies the same refusal.

`models.threads` takes a third binding beside `agent` and
`provider`+`model`: `fusion` names a fusion the new WebUI thread's room
leads — the room's first send resolves the fusion's lead runtime, and the
fusion's own side efforts apply, so `fusion` is exclusive with `agent`,
`provider`, `model`, and any real `effort` (`default`/empty effort is
unset and may ride along). The leaf is threads-only — no other role
takes a fusion — and a PATCH combining
`fusion` with a conflicting leaf fails the whole write as `400` naming
the conflicting leaf (`models.threads.fusion cannot be combined with
models.threads.agent`, and the same for `provider`, `model`, `effort`).

`models.threads`, `models.chat`, and `models.utility` also take a
[model combo](#model-combos): `provider` `combo` and `model` the combo's id,
with no real `effort`. Every other role is `400`.

`models.utility` is the one app role an agent may serve: it names either
an `agent` — with `model` as the agent's optional model pick — or a
`provider`+`model` pair, never both, and no `effort` or `fusion`. Its
jobs are plain-text one-shots (thread titles, the Git tab's commit
message, memory consolidation), so an agent runs them in a throwaway
session with no thread history, MCP servers, or owner profile; every
other app role stays provider-only because its work needs a
dialect-specific API — the guard's decision model, the media adapters,
embeddings and reranking, and the vision text adapter — that an agent
runtime does not speak. An unassigned or broken utility role answers
`409` and never falls back to the room's model.

Timing nuance, documented because it is real behavior and not a promise
to fix: config writes take effect **on next process start** for most
sections, but `application/conversation` re-reads the conversation
section on every job post (`reloadConfig`), so `conversation.*` changes
apply to the *next submitted job*, `notifications.desktop` applies to
the next notification, `models.*` to the next chat thread or title it
picks a model for, `boss.enabled` applies at once when NusaBoss state is next read or an entry point runs; `boss.watch_exit`, `boss.watch_turns`, `boss.watch_disk`, and `boss.watch_crashes` apply to the next start, finished turn or run, and NusaBoss tick; `boss.workspace`, `boss.heartbeat`, and
`boss.heartbeat_interval` on the next NusaBoss tick (not only the status
display; a new interval recalculates `nextAt` from "now" on that step),
`chats.workspace` on the next chat turn, which resolves the room folder it
binds from it, while
`server.*`, `service.*`, `log.*`, and `storage.dir` wait for restart. The response to `PATCH` does
not imply every running setting consumer has already applied the value.

### Web search ACP agent backend

`websearch.backend` admits `auto`, `searchwire`, `provider`, and `acp`.
`acp` is explicit only: `auto` never resolves to it, and no model, agent,
slash command, or tool name can select it implicitly.

| Backend | `web_search` | `web_fetch` |
|---|---|---|
| `auto` | Existing provider-native resolution, otherwise Searchwire. Never ACP. | Existing provider-native resolution, otherwise Searchwire. Never ACP. |
| `searchwire` | Searchwire. | Searchwire. |
| `provider` | The configured provider when native search is available; otherwise Searchwire fallback with `backendFallback`. | The configured provider only when it has a native fetch surface; otherwise Searchwire. |
| `acp` | The configured ACP agent; failure or zero citations uses Searchwire with `backendFallback` beginning `acp failed: `. | Always Searchwire. This is the designed split, not a fallback, so no `backendFallback` is added merely because `backend` is `acp`. |

`web_search_media`, `web_search_products`, and `web_search_places` are never routed to a provider or an ACP agent: under every backend they are the Searchwire metasearch over their sources. The product and place tools exist only while the `serper` source is enabled and its key resolves, and each call spends Serper credits.

#### ChatGPT plan search

A provider on the ChatGPT-plan Codex backend (host `chatgpt.com`) has web search of its own through `POST /alpha/search`, an alpha endpoint, so it serves `web_search` under `provider` (with `websearch.model`) and under `auto` (with the thread's model). The document is `{query, answer, answerTruncated?, results}` with `backend: "chatgpt"`; `answer` is the endpoint's summary cut to 2048 bytes, and each result is `{title, url, snippet, sources: ["chatgpt"]}`. Any failure — the endpoint changed or gone, the plan exhausted, zero results — returns the Searchwire document with `backendFallback` beginning `chatgpt search failed: `. A provider backend whose provider cannot be used at all (it does not load, or it is signed out) answers the Searchwire document with `backendFallback` beginning `provider unavailable: `. `web_fetch` stays on Searchwire.

#### Agent selection and session constraint

`websearch.agent` names the configured agent. `websearch.agent_options` is an
ordered `[{id,value}]` list over that agent's defaults; the model is the pick
with id `model`, and effort, mode, and other agent-specific options are
ordinary picks. `backend=acp` requires a non-empty `agent`. Setting `agent` to
an unknown configured id is `400` before any part of the settings write lands.

Each search opens a fresh session in the empty dedicated
`<storage>/websearch` directory, with zero MCP servers, no extra folders, the
websearch-agent instructions instead of normal session guidance, and no owner
profile. Without an owner `mode` pick, the runtime offered mode is changed to
the first case-insensitive match of `read-only`, `readonly`, `ask`, then
`plan`; the owner's mode pick wins. Approvals allow only read/search/fetch/
think regardless of the agent's stored policy, elicitations are declined, and
the session is always discarded afterwards.

#### Grounded output and fallback

An ACP success is explicitly not raw metasearch output:

```json
{
  "query": "owner query",
  "resultType": "grounded_answer",
  "answer": "Markdown answer from the agent",
  "results": [
    {
      "title": "citation title",
      "url": "https://example.test/",
      "sources": ["acp:<agent-id>"]
    }
  ],
  "backend": "acp",
  "backendAgent": { "id": "<agent-id>", "model": "<model when reported>" }
}
```

Citations are Markdown links extracted from the answer in order, deduplicated
by URL, restricted to parseable absolute `http`/`https` URLs with a host, and
capped at the requested limit. `backendAgent.model` is omitted when the agent
reports none. The harness invents no snippet, score, usage, or probe state.

Agent startup/turn failure or zero usable citations returns the Searchwire
document with `backend: "searchwire"` and bounded `backendFallback` beginning
`acp failed: `. Cancellation returns the cancellation instead of falling
back. `web_fetch` keeps the Searchwire page fields and never reports
`backend: "acp"`.

### Media search (`web_search_media`)

`web_search_media` is offered alongside `web_search` and `web_fetch` whenever
`websearch.enabled` is on, and a contact's `network_egress` grant gates it the
same way. It has no provider-native or ACP path: every call runs the
Searchwire metasearch and reports `backend: "searchwire"`.

Input is `{query, kinds?, limit?, page?, sources?}` — `query` is required;
`kinds` restricts to `image`, `audio`, or `video` (case-insensitive);
`limit` is the maximum results per kind on one page, 1 to 20 with a
default of 5 — values outside the range are clamped, not rejected, and
the configured `websearch.limit` does not apply to this tool; `page` is
the 1-based page number, 1 to 10 with a default of 1, clamped the same
way; `sources` names the registered media sources to query instead of
all of them. A kind the selected sources do not serve, or a source name
that is not registered, is ignored with a warning in `warnings`, not an
error.

Output is one JSON document:

```json
{
  "query": "owner query",
  "page": 1,
  "results": [
    {
      "kind": "video",
      "title": "result title",
      "pageUrl": "https://example.test/page",
      "mediaUrl": "https://cdn.example.test/media.jpg",
      "thumbnailUrl": "https://cdn.example.test/thumb.jpg",
      "creator": "author name",
      "attribution": "ready-to-show credit line",
      "licenseKind": "cc-by",
      "licenseRaw": "CC BY 4.0",
      "licenseUrl": "https://creativecommons.org/licenses/by/4.0/",
      "width": 1920,
      "height": 1080,
      "durationSeconds": 12.5,
      "sources": ["openverse"],
      "score": 0.97
    }
  ],
  "errors": [{ "source": "commons", "error": "HTTP 503" }],
  "warnings": ["media kind \"gif\" is not supported by the selected sources, ignored"],
  "backend": "searchwire"
}
```

`page` is always present — the page the call answered, right after
`query`. `mediaUrl`, `thumbnailUrl`, `creator`, `licenseRaw`, `licenseUrl`,
`width`, `height`, and `durationSeconds` are omitted when a source does
not report them; `attribution`, `licenseKind`, and `sources` are always
present, and `errors` and `warnings` appear only when non-empty. A source
that fails lands in `errors` while the others' results still return;
request-level warnings land in `warnings`. `mediaUrl` is a direct file
link: Internet Archive results resolve it through the item's metadata
endpoint (one request per result) and leave it out when the item has no
usable file, every Internet Archive result carries `thumbnailUrl`,
YouTube results never carry `mediaUrl` — they reference the video page —
and other sources carry it when the provider reports one. Results come
in pages: an empty `results` on page 2 or later means there are no more,
and paging is stateless — every call re-queries the sources, so a result
can repeat across pages when a source reorders its answers. The tool
returns links, thumbnails, and metadata only — it never downloads media.

The keyless sources `openverse`, `commons`, and `internetarchive` always
serve; `pixabay`, `pexels`, and `youtube` join when the owner stores their
keys (`websearch.<source>.enabled` plus `key_ref`, see Settings → Web
search; `youtube` may run on the shared Google Cloud key). An enabled,
keyed Serper adds the `serper` media source — opt-in, licensed terms
unknown — which joins only when a `web_search_media` call names it in
`sources`.

### Product and place search

`web_search_products` and `web_search_places` are offered alongside the
other web tools only while the `serper` source is enabled and its key
resolves (`websearch.serper.enabled` plus `websearch.serper.key_ref` or
`SERPER_API_KEY`); each call spends Serper credits. Input is
`{query, limit?, page?, country?, language?}` — `query` is required;
`limit` is 1 to 20, default 10 (more than 10 may cost extra credits);
`page` is 1 to 10, default 1; `country`/`language` are two-letter codes.

`web_search_products` answers `{query, results: [{title, url, merchant?,
price?, delivery?, rating?, ratingCount?, imageUrl?}], backend}` — a
snapshot of shopping offers, so the shop's own page decides before
relying on a price. `web_search_places` answers `{query, results:
[{name, address?, category?, phone?, website?, mapsUrl, latitude?,
longitude?, rating?, ratingCount?}], backend}` — name the area in the
query ("coffee in Bandung") and set `country` to its code. `backend` is
always `"searchwire"`.

### Prompt cache

`prompt_cache_key` is the conversation id. It rides chat-completions and
responses, and it is not the TTL.

`prompt_cache_options` is chat-completions only: the object
`{ "ttl": "<token>" }`. It is sent only when the model's catalog
declares `capabilities.prompt_cache.ttl` and
`conversation.prompt_cache_ttl` is a token on that list. Otherwise
the object is absent. Support is that declaration. The provider name, the
endpoint host, and the model id do not declare it. No catalog importer
fills that list yet. Until one does, the declaration is manual: each
provider model carries `promptCacheTtl`: `""` (automatic), `5m`, `30m`,
`1h`, `12h`, or `24h` — how long the provider keeps the cache.

A provider model may also set `reasoningSummary` (`auto`, `concise`,
`detailed`; `responses`, and `completion` on OpenRouter) and `verbosity`
(`low`, `medium`, `high`; `responses` and `completion`). The first shapes
the published thinking summary, the second the length of the answer. A
summary is never sent with effort `none`. Absent keeps the default; other
surfaces and hosts ignore them.

The declaration vocabulary is `5m`, `30m`, `1h`, `12h`, and `24h`; `""`
declares nothing. Only `5m` and `1h` can also be requested on a wire. On
chat-completions they are the pair a provider required when it rejected `30m` with
`422` `Input should be '5m' or '1h'`, and one is sent only when
`conversation.prompt_cache_ttl` names the same token the model declares; a
declared token never becomes `prompt_cache_options` by itself.
`prompt_cache_retention` is a different field and is not this object.

Messages (Anthropic) caches only when asked, so NusaShell always asks: every
turn, compaction, and keep-alive request carries
`cache_control: {"type":"ephemeral"}` at the top level. Its `ttl` is
`conversation.prompt_cache_ttl` when the model declares that token, else the
shortest token the model declares when it is `5m` or `1h`, else absent (`5m`).
One-shot calls (a title, a guard check) leave the field out. The model option
`messages.cache_control` replaces it. A `400` or `422` that names
`cache_control` sends the request once more without it and keeps it off for
the rest of the turn.

`conversation.prompt_cache_ttl` turns the option on. The default is `""`,
which is off. The only other legal values are `5m` and `1h`. Any other
value fails config validation and nothing is sent. The key sits in
`conversation.*`, so a change applies to the next submitted job.

A `422` that names the TTL never ends the turn. It names the TTL when
that request included `prompt_cache_options` and the upstream detail
contains `prompt_cache_options`, or `ttl`, or both `5m` and `1h`. The
same request is sent once more without the object, and only when that
call committed no output. The rejection is logged; when the retry
succeeds it is not the turn's outcome. The option stays off for the rest
of that turn, and the config key is not rewritten. The next turn may send
it again. A `422` that does not name the TTL, a `422` after committed
output, or a failed retry ends the turn. There is no second retry.

### Idle compaction

A provider (harness) room whose last turn left a warm prompt cache is
compacted shortly before that cache expires, so the owner's next message
caches a short checkpoint instead of the whole history again.
`conversation.idle_compact` is `on` (the default) or `off`; any other
value fails config validation.

A turn arms the fold when it ends, whatever its outcome, when all of these
hold: at least one model call ran; the room's cache read plus cache write
tokens grew during the turn; its estimated
context is at least `conversation.idle_compact_min_tokens` (default
`32000`); and the room can be compacted (`canCompact`). Agent and studio
rooms never arm it.

The fold starts `conversation.idle_compact_lead` (default `60s`; a value
under `30s` is raised to `30s`) before the cache expires. Expiry is the
start of the turn's last model call plus the lifetime of its cache. The
first of these that applies sets it: the ttl the call requested
(`prompt_cache_options` on chat-completions, `cache_control` on messages; a
`messages.cache_control` option without a `ttl` is `5m`); the model's `promptCacheTtl`, on every API style, also when
`conversation.prompt_cache_ttl` is empty or names another token, unless
the provider refused the option in this turn; the lifetime the provider
publishes (`30m` for GPT-5.5 and later on OpenAI, ChatGPT, and
OpenRouter; `1h` on DeepSeek's own API); `5m`. A start time already past
arms nothing.

Any new job in the room except a fork disarms the fold, and the next turn
that ends arms it again for its own cache. When it fires, the server posts
the same job the `compact` command runs. It never preempts: a busy room, a
room with nothing to compact, or a failed fold skips it, with a log line
and no error shown. It is also skipped while the room waits for background
work that will wake it: a running `exec_session` opened with `wake`, a
working sidekick or critic, or a finished one whose result the room has not read. The
room then keeps its full history, [cache keep-alive](#cache-keep-alive)
takes over, and the turn that follows the wake arms the fold again. A
background session without `wake` does not hold it. The fold records as a
`compact` model call. An idle
fold never arms another. Timers are not persisted, so after a restart
nothing is armed until a turn ends. A cache that already expired by the
wall clock — the computer slept through it — is not folded either.

### Cache keep-alive

While a provider (harness) room waits for background work that will wake it,
the server keeps its prompt cache warm instead of compacting it, so the
result does not pay for the whole history again.
`conversation.cache_keep_alive` is `on` (the default) or `off`; any other
value fails config validation. It does not depend on
`conversation.idle_compact`, but it uses the same
`conversation.idle_compact_lead` and `conversation.idle_compact_min_tokens`,
and the same cache lifetime. Saving `off` also stops a room that is already
waiting.

The server sends the room's last request again, unchanged except for an
output cap of 16 tokens, and discards the reply. The request is not a turn:
it adds nothing to the history or to the room's usage, sends no event, and
never wakes the room. Each one is a `keepalive` model call in Telemetry.

It stops when the room gets any new job except a fork (a request in flight
is canceled), when the background work ends, when a request fails or reads
less than half of the prompt from the cache, when the provider's endpoint
changed or its model is gone, and at shutdown. A request costs a cache
read, so the count is limited to what caching the history once more would
cost, from the model's prices: `(rewrite - read) / read`, at most 12.
Without a known cache-read price the read counts as a tenth of the input
price, which allows 9. A free model gets none. After the last one the cache
expires, and the room keeps its full history.

No request is sent where the output cannot be capped without changing the
cached prompt: ChatGPT sign-in, a Claude model with a fixed thinking
budget, and a model whose own options set the output cap. Gemini's native
API is left out because it documents no refresh on read.

### Error model

All 4xx/5xx error responses are `application/problem+json` (RFC 9457
shape) with a stable machine `code`, the HTTP `status`, a
human-readable `detail` safe for display, and nothing else — no
`Cause`, no stack, no internal identifiers. (The `101` WS upgrade is a
successful non-2xx and has no body.)

| `status` | `code` | Meaning |
|---|---|---|
| 400 | `invalid_argument` | Malformed id, unknown enum, negative token count, non-user edit target, unknown command name or stray command arguments, unknown setting key, `null` value, … |
| 400 | `agent_unavailable` | A turn in an agent room cannot start because the room's agent binding does not resolve to a live agent — the agent may once have existed and been removed, or the id may never have named one. Not a credential, quota, process, or provider failure. |
| 400 | `protected_path` | A file action on a file system or drive root, the home folder, NusaShell's data folder, or a folder that holds one of them. |
| 400 | `not_text` | The file is not UTF-8 text, so it cannot be edited here. |
| 400 | `nothing_to_compact` | The room has no new foldable history (or none at all). |
| 400 | `nothing_to_clear` | The room is already empty. |
| 400 | `nothing_to_fork` | The room has nothing to copy. |
| 402 | `quota_exhausted` | The agent reports its quota or billing is exhausted. Not a `429`. Agent honesty. |
| 403 | `forbidden_origin` | `Host`/`Origin` check failed. |
| 403 | `access_denied` | The operating system refused the file action: no permission, or a read-only place. |
| 403 | `agent_credential` | The agent's own sign-in was refused. Not the owner's login and not `forbidden_origin`. Agent honesty. A `401` with the same code is the same class. |
| 403 | `agent_always_ask_unavailable` | A contact turn was refused before anything reached the agent: its session offers no always-ask mode, or did not confirm one. NusaShell's own contract outcome, not the agent's answer — no `agentClass`, never `agent_credential`. |
| 404 | `not_found` | A resource on a mounted route does not exist: conversation, provider, model-in-catalog, message id, running turn, skill, or skill change. |
| 404 | `route_not_mounted` | The `/api` path matched no mounted route. Skills admin routes stay mounted in every improvement mode (D-37); mode never produces this code. `detail` is display text and is not the code; matching the words `no such route` is wrong. |
| 408 | `interrupted` | The request or turn was canceled (client cancel, shutdown race). |
| 409 | `conflict` | The action conflicts with the current state. |
| 409 | `name_exists` | A file or folder with that name is already there. |
| 409 | `folder_conflict` | `replace` met a folder; folders are never replaced or merged. |
| 409 | `file_changed` | The text file changed on disk since the client read it. |
| 409 | `trash_unavailable` | There is no system trash for this place. It travels in `FileResult.failed`. |
| 409 | `source_kept` | A move to another disk made the copy, but the original could not be removed: both exist. It travels in `FileResult.failed`. |
| 400 | `unsupported_file` | The entry is not a file, folder, or link, so it cannot be copied. It travels in `FileResult.failed`. |
| 507 | `no_space` | The disk is full. |
| 409 | `busy` | A transport turn is live in the room; a native command waits for it to finish. |
| 409 | `confirmation_required` | A destructive command (`clear`) was called without `confirm`. |
| 409 | `utility_unassigned` | No utility model is assigned. The owner assigns one in Settings → Models. |
| 409 | `resident_permanent` | `DELETE` of the NusaBoss resident room. Clear or compact it instead. |
| 409 | `unavailable` | The command does not apply to this room kind (compaction in an agent room). |
| 409 | `update_busy` | An update install is already running. |
| 409 | `update_disabled` | This build cannot install a release: a dev build, or a platform without a release binary. |
| 409 | `update_not_available` | The latest known release is not newer than this build. |
| 409 | `update_unknown` | No release has been looked up yet; call `POST /api/update/check` first. |
| 410 | `gone` | The job was queued on a room that was deleted underneath it. |
| 413 | `input_too_large` | Request payload beyond the server's input bound. |
| 429 | `queue_full` | The room's mailbox is full — retry later. |
| 500 | `internal` | Engine or deployment fault (adapter missing, tool loop limit, persistence failure). |
| 500 | `update_failed` | An update install could not start for an unexpected reason. |
| 501 | `not_implemented` | The desktop native browser preview does not support this operation — while a lease is live the browser surface answers only the operations listed under [Desktop native browser](#desktop-native-browser); paste files, profile import, and the live view stay `501`. |
| 502 | `upstream_error` | The provider call failed at the wire. |
| 502 | `agent_contact_session` | A contact turn was refused because the agent answered it with the owner's own session id. NusaShell's own contract outcome — no `agentClass`. |
| 503 | `unavailable` | The application is shutting down. |
| 503 | `offline` | A provider-unreachable turn waited for the host network until its ten-minute cap. |
| 504 | `upstream_timeout` | The provider did not answer inside its deadline. |

`agent_unavailable` is only for an agent binding that cannot resolve to a
live agent at turn execution: the stored agent may once have existed and been
removed, or the id may never have named an agent. Clients do not need to
distinguish those cases because the owner's action is the same — choose
another agent. It must not be used when the agent process or provider call
fails (`upstream_error` / `upstream_timeout`), when the agent's sign-in is
refused (`agent_credential`), or when quota or billing is exhausted
(`quota_exhausted`). A client that receives it in `turn.failed` renders the
room's agent-unavailable recovery card — choose a live agent — from the code
alone: it does not parse `message`, does not retry the same binding, and
does not fall back to a provider. The room stays `runtime: "agent"` until
the owner rebinds it.

Upstream provider statuses pass through `apperror` and surface mapped to
this table — a provider `413` stays `413`, a provider `429` keeps status
`429` but reports `code: "upstream_error"` (a rate-limited provider, not
a full room queue), provider `401/403` collapses to `502 upstream_error`
with a dead-credential detail (the credential itself is never echoed),
and everything else upstream becomes `502`/`504`. The mapping exists so
a UI can route on a closed set, never on provider error text.

Success codes: `200` for reads and updates (`PATCH` rename, `PATCH`
settings, `PUT` provider — upsert is idempotent so there is no `201`),
`202` for work that was accepted but has not happened yet (an update
install that started, an agent-option pick parked for the next turn),
`204` for deletes, `101` for the WS upgrade. Conversation detail includes
`canCompact`; it is true when the live tail is longer than the configured
keep-tail, including after a checkpoint when that tail still exceeds it.
The same response — and each item of the list projection — includes
`activeTurnId` and `activeTurnKind` (`send` or `edit`) when this
process's turn hub has a non-terminal turn for the room, so a client
can attach with `turn.watch`. Both fields are omitted when there is
no live turn. They are not persisted conversation state. Both also carry
`waiting`: how many jobs queue behind that turn, read from the same
worker queue the `conversation.queued` notice counts. The notice is a
nudge a tab can miss — a fresh load, a reconnect, a socket dropped for
being slow — so the read carries the number itself, and a client seeds
its queue line from it. `waiting` is omitted when nothing waits and is
not persisted either. They also carry `pending` when the room holds a
pick it has taken but not applied — a turn fixes its runtime and
session options when it starts, so an agent pick and its options wait
for the next one. The object names what waits (`agentId`/`modelId` or
`providerId`/`modelId`, `effort`, `upstream`, and `options` sorted by
id), plus `acceptedAt`; the `202` from the agent-options `PUT` answers
with the same shape. It is never a claim that the pick is applied, and
it is omitted when nothing waits.

Backup archives are live snapshots, not backups taken at one instant:
each room is copied under the store's own lock and each database through
`VACUUM INTO`, so the archive is consistent per unit — but a message or
file written while the job runs may be missing from it. Missing recent
data is allowed; a corrupt room or database never is — a unit that
cannot be read consistently fails the job rather than shipping damage.
Units that vanish mid-backup (a deleted room, a removed file) are
skipped and counted in `skipped`. A partial selection never copies
`nusashell.db`: the DB-backed parts of `settings` export as
`domains/projects.json`, `domains/automations.json`,
`domains/mcp_servers.json`, and `domains/channel_settings.json`, and
`memory` as `domains/memories.json` — each a `{"<domain>": [...]}`
document of the records the owning repositories list, read live like
every other unit. `mcp_servers.json` carries env/header values only
when `credentials` is in the selection; otherwise it carries the key
names alone. Automation documents hold the definition, never run
history; memories hold no embeddings and no proposals; the manifest's
`hasOwnerPassword` stays false for a partial selection because no
`nusashell.db` rides along. The outcome is one file: a plain
`.zip` when no password was given, or a sealed `.nsbak`
(AES-256-GCM envelope, scrypt key derivation) when one was — the
password itself is never stored, logged, or echoed. A succeeded job's
archive waits `expiresAt` — 15 minutes by default — for
`GET /api/backup/download`; an interrupted download keeps the file for
a retry until then, and `DELETE /api/backup` or expiry removes it.

Restore intake stages an archive beside the storage root — never inside
it — at `<storage.dir>.restore-staging/` (0700, created on first upload;
a leftover without a `pending.json` marker is swept at startup). The
raw upload lands as `incoming.bin` and streams without blocking reads —
the intake reports `uploading` with a live `bytesReceived` count, and a
second upload, unlock, or confirm during it answers `409 restore_busy`;
`DELETE /api/restore` cancels the stream. A sealed `.nsbak` is decrypted
in place to `archive.zip` on unlock and the sealed copy deleted, so no
password and no second plaintext copy ever touch disk. Intake and
preview state live in memory only. **Until confirm, nothing changes on
disk outside the staging folder**: no room, database, config, or upload
is read for writing, moved, or deleted — the preview only reads. A
`.zip` or `.nsbak` whose manifest fails validation (missing or invalid
manifest, unlisted/missing entries, size or checksum mismatch, unsafe
entry names, or a `migrationNumber` newer than the binary) answers
`invalid` with a `reason` code; `revision_too_new` names both numbers in
its detail.

`POST /api/restore/confirm` `{mode, categories?, restoreOwnerPassword?}`
consumes a `ready` intake. For REPLACE the archive's `storage/**` tree is
extracted into the staging area's `root/` (files 0600, dirs 0700, each
re-hashed against the manifest while it streams), the archive's
`config.json` lands beside it, and `pending.json` — a marker carrying
mode, categories, manifest facts, and the D9 choice, never a password or
secret — is written atomically before `archive.zip` is deleted. For
EXTEND the selected categories extract into `extend/`:
`categories` is required — a non-empty subset of the categories the
manifest declares (`chats`, `uploads`, `logs`, `settings`, `memory`,
`credentials`). Payload files — conversations, uploads,
logs, `providers/`, `agents/`, `browser/` profiles, `whatsapp.db` —
land under `extend/storage/` at their storage-relative paths; merge
inputs — `config.json`, the scoped `domains/*.json` documents, the
whole-archive `storage/nusashell.db`, and the credential pair
`storage/secrets.db`/`secrets.key` — land under `extend/input/` and are
never published as files. Each category owns fixed storage roots, and
an entry whose manifest category does not own its path is refused
rather than placed, so the private database and config can never ride
the payload side. The marker additionally carries the room
naming decision taken at confirm against the rooms live then: incoming
rooms whose id matches a live room overwrite it and keep their archived
names; other rooms whose label or title collides take a fresh handle or
a ` (n)` title suffix, and the preview's `collisions` lists those
changes deterministically.

The server then restarts; the restart interrupts any turns still
running (the preview's `interrupted` lists them). At next boot, before
the shared storage lease is taken, the process takes the EXCLUSIVE lease
(retrying while another holder is mid-shutdown) and applies the marker.

REPLACE swaps the whole storage root: the live root is renamed to a
`<storage.dir>.pre-restore-<UTC timestamp>` sibling — only after the
name is proven free and recorded in the marker, so a foreign directory
is never read, written, or deleted — the staged tree takes its place,
the database is forward-migrated, and the config is rewritten with the
archive's document except `storage.dir` and the whole `server` object,
which always stay the target's own. The pre-restore config copy is kept
inside staging until the marker commits, so every rollback retry can
restore it and no config is ever read from an unproven pre-restore
directory. D9 decides login: a target that has a password keeps it (the
archive's is replaced and `restoreOwnerPassword` ignored); a target
with none keeps the archive's owner row only when
`restoreOwnerPassword` was confirmed — the preview's `ask` outcome,
default No; sessions are never restored — the target's `sessions` rows
are written back over whatever the archive carried.

EXTEND never moves the storage root, but it does merge into the live
install: before any item moves, the staged merge inputs are prepared
offline under `extend/work/` — the live `nusashell.db` (plus its `-wal`)
is copied, never opened in place, and only the clone is migrated and
merged; the same holds for the vault pair `secrets.db`/`secrets.key`,
which is cloned only when credentials were selected and an archive pair
or scoped MCP values actually need it. `settings` merges the scoped
domain documents (projects, automations, MCP servers, channel
settings), `memory` merges `memories.json`, and the D9 opt-in — offered
only when the archive carries a whole `nusashell.db` whose manifest
says a password exists — copies the archive's owner hash into the
result clone only when the target has none; sessions are never copied
and the target's own always win. The result record's `login` reports
`kept`, `restored`, or `none`, and `counts` carries the merged domain
totals beside the per-category item counts. What publishes is the
prepared artifact, not the staged input: `work/nusashell.db` →
`nusashell.db`, `work/vault/secrets.db` → `secrets.db`, and
`work/vault/secrets.key` → `secrets.key` only when the target had no
key — each finalized single-file (checkpointed, `journal_mode=DELETE`)
— while `whatsapp.db` restores verbatim as payload. A replaced
database's live `-journal`/`-shm`/`-wal` sidecars are displaced before
its main file, in deterministic order. When `settings` is selected and
the archive carries `config.json`, the merged document — archive
values with the target's `storage.dir` and whole `server.*` preserved —
is validated against the strict config contract before a single live
item moves; the previous bytes are kept in staging as
`restore-previous-config.json` (and copied into the pre-restore dir),
and the marker's `configWritePending`/`configExisted` flags record the
pending overwrite so recovery restores or removes the file
idempotently. Browser profiles follow D5's `browser.dir`: when the
effective directory resolves outside `<storage>/browser` the profile
items are skipped — reported by relative name in the result's
`skipped`, never written outside the storage lease.

Each remaining staged item lands at its storage-relative path: a room is renamed and
fully loaded through the conversation repository on its staged copy
first — the marker's names applied, the transcript proven readable —
before it may take the live path; a same-named live path of any kind is
displaced into the run's pre-restore sibling first, so overwritten
originals survive for the owner. The archive's logs tree lands whole
under `logs/restored-<UTC timestamp>` — a same-timestamp live tree gets
a `-1`, `-2`, … suffix instead of being displaced — and every
displace/place is journaled (fsync'd) before it runs, so a crash or a
failed step replays the journal in reverse by filesystem facts: a
placed item returns to staging only when its staged source is absent
and the live path is ours, and a displaced original returns only when
it is parked and live is absent — ambiguous facts are left for the
owner, never overwritten. Symlinked live parents refuse the item
before anything moves. `extend/input/` is never enumerated as payload,
and the journal allow-list admits only the staged payload roots plus
the prepared work products — no `input/` source can ever be placed.

The outcome lands in `<storage>/restore-result.json`
(`GET /api/restore` reports it as `lastResult`; `DELETE
/api/restore/result` clears it). Any failure at or after the marker —
including a crash, which the next boot finds as `applying` and ALWAYS
rolls back, never resumes — restores the pre-restore tree or the
displaced originals, the config, and a `failed` result; a failed
restore never bricks the install. Two constraints: `storage.dir` must
not be a mount point (the rename would fail and roll back cleanly), and
browser profiles whose effective `browser.dir` resolves outside
`<storage>/browser` are skipped rather than written — an extend never
touches a path outside the storage lease.

## WebSocket surface

`GET /api/ws` upgrades to a single multiplexed socket carrying all turn
traffic. [`websocket.md`](./websocket.md) is the normative spec; the
shape in brief:

- Client commands: `turn.send`, `turn.edit`, `turn.resume`,
  `turn.cancel`, `turn.watch` — each carrying a client-chosen
  `requestId` that correlates the command with its replies. A malformed
  command (bad JSON, unknown `type`, invalid fields) is rejected with an
  `error` frame before any turn exists — it never produces `turn.opened`
  or `turn.failed`.
- Server stream: `turn.opened` means the command was accepted and an
  asynchronous submission scheduled — journaled and written before any
  other turn frame; it is **not** a worker-acceptance, persistence, or
  provider-start signal. Then `turn.delta` / `turn.phase` /
  `turn.reasoning` / `turn.tool_call` / `turn.tool_input` /
  `turn.tool_started` / `turn.tool_output` (ordered live argument/output chunks — progress,
  not completion; raw and summarized reasoning chunks in arrival order)
  / `turn.step_finished`, and exactly one terminal
  `turn.completed` or `turn.failed` per turn. Every turn frame carries
  `conversationId`, `turnId`, and a per-turn strictly increasing `seq`.
- Every terminal frame carries `resyncRequired: true` — stream frames
  never contain persisted message ids or tool results, so clients
  re-read via HTTP after every terminal frame.
- `turn.cancel` targets one exact `turnId` — including while it sits in
  the room's queue — and never interrupts an unrelated job. The reply is
  `turn.cancel_ack` (accepted), and the terminal `turn.failed` with
  `status: 408` still follows.
- `turn.watch` reattaches to a live turn from `afterSeq` against a
  bounded server journal; gaps, unknown turns, and expired journals
  answer `turn.resync_required`, after which the client re-reads via
  HTTP. Missing deltas are never fabricated.
- A transient provider failure (`429`, `5xx`, transport) is retried after
  a `turn.phase` with `phase: "retry_wait"` and `retryAfterMs` only when
  the attempt produced no transcript output. Such a failed attempt persisted
  nothing, so history keeps only the attempt that succeeds and a client
  drops the failed attempt's transcript-free live segment when the status
  arrives; a `turn.watch` snapshot taken during or after the pause carries
  only the surviving attempt's output. Tokens the provider reported for the
  failed attempt still count in the room's usage. Once transcript output has streamed, the
  harness does not discard it for an automatic retry: the failure ends the
  turn and the durable partial remains recoverable. Withdrawn output is not
  counted as partial recovery (`dropped`). When a `502`/`503`/`504` attempt
  produced no output and neither the public network anchors nor the provider
  endpoint accept TCP, the turn instead enters `phase: "offline"` and polls for
  connectivity without spending retry attempts, for at most ten minutes;
  exhaustion ends in `turn.failed` status `503`, code `offline`, message
  `no internet connection`.
- `conversation.slow_down` (default `0s`, off; at most `1m`) paces a
  provider thread: the turn waits that long before every model call,
  announced as `turn.phase` with `phase: "slow_down"` and `retryAfterMs`,
  and a retry waits at least that long. A stop ends the wait. A saved change
  reaches running turns at once, including a pause already under way, which
  announces its new time left (`retryAfterMs` omitted when none is left).
  Each thread is paced on its own; agent threads, compaction, and utility calls are not.
- Disconnecting the socket never aborts a turn — sends run under a
  server-scoped context, and `userMessagePersisted` tells the truth
  about whether the user line committed.

## Channel contacts

Who may talk to the assistant on a chat channel is decided by contacts
(ADR-0015), not by the channel's settings. A channel adapter reports the
identities it can assert for a sender — on WhatsApp the JID without its
device part and its phone-number/LID counterpart, phone number first; on
Telegram the user id — and asks the application to admit the sender before
it downloads any media. The application resolves the identities to a
contact and decides again when the message arrives:

| Sender | Outcome |
|---|---|
| Identities name two different contacts | Refused (`ambiguous_identity`); nothing is merged or recorded. |
| A contact with policy `blocked` | Refused. |
| A contact, direct chat | Admitted; `chat.owner` is set when the policy is `owner`. |
| Not a contact, direct chat | The channel's rule (`GET /api/contact-rules/{channel}`): `guest` admits; `refuse` (default) and `ask` refuse and record a request; `ask` also notifies the owner, at most once a day per sender. |
| Any sender in a group with no group record | Refused, the owner too; a request names the group. |
| A contact in a group with a record | Admitted; the sender's effective policy is intersected with the group's ceiling, including when the owner speaks. |
| Not a contact, in a group with a record | The group's `memberDefault`, as for a direct chat. |

**Access policies.** `GET /api/access-policies` returns `{items: [{id, builtIn, rules}]}`. `PUT /api/access-policies/{id}` creates or replaces a custom policy; its body is the `rules` object and the response is the saved policy. IDs are 1–80 lowercase letters, digits, or hyphens and start with a letter; the four built-ins cannot be replaced (`400`). Contact `policy` and group `ceiling` reference an existing ID. `blocked` cannot be a group ceiling. Contacts return `accessOverride`; POST accepts it and PATCH replaces the whole object when supplied. Missing override fields inherit; an explicit empty list removes every grant for that field. PATCH with `{ "accessOverride": {} }` clears all overrides; omitting it leaves it alone. `accessOverride: null` on PATCH is treated as omitted.

- `tools` names `read_workspace`, `write_workspace`, `exec`, `network_egress`, `send_files`, `browser`, and `memory`. `mcpServers`, `folders`, and `projects` are allowlists; `*` grants the whole list's kind. Folders are clean absolute workspace roots, or the one name `@room` — the folder of the chat room the turn runs in (`<chats.workspace>/<channel>/<encoded chat id>[~<encoded thread>]`), resolved on every turn and dropped when the room has no such folder. `runtimes` lists `harness`, `agent`, and/or `studio`. Omitted or empty lists grant nothing. `browser` works only with `network_egress` beside it and needs no `mcpServers` entry.
- `memoryScope` is `none` by default; only the `owner` policy can have `owner` scope, which also needs the `memory` category. This disables owner memory tools, index, and recorded memory tool results in model replay and compaction, not text that already quotes those results. It does not add a separate memory store for contacts. The existing memory-off settings still apply.
- `turnsPerDay` is a nonnegative integer; 0 means unlimited. One dispatch attempt spends one turn, with the limit shared across a contact's channels/rooms and reset at local midnight (server local time; the claim lands before dispatch and persistence). The smaller positive limit applies in a group. There is no spend quota. Queued and retried channel inputs are reauthorized before dispatch; a queue acceptance refused by policy or quota is held with its text intact. Retry uses the original input rather than a later steer, even when the input was sealed by compaction. Old channel history without verified sender identity cannot be retried as a channel turn.
- `owner` starts with all grants, `trusted` grants the harness and ACP runtimes, `guest` grants the harness, and `blocked` is refused. The narrow built-ins do not grant workspace roots or tools. ACP needs an authorized workspace and an advertised always-ask mode; simply choosing ACP for Chat channels does not grant it to contacts.

**Each chat's room works in its own folder.** A room opened from a chat
binds `<chats.workspace>/<channel>/<encoded chat id>[~<encoded thread>]` — the
chat's **identity** is that two-level path, so the channel is part of it and
two chats with the same id on different channels never share a folder (the
default is `~/nusashell/chats/<channel>/<id>/`, e.g.
`~/nusashell/chats/whatsapp/6281234567890@s.whatsapp.net/`). The folder is
created when the room is opened. Every id is encoded byte by
byte (`[a-z0-9@.-]` stay, a leading or trailing `.` and every other byte
become `_<hex>`), so no id can reach another chat's folder or step outside
the root. A folder that cannot be made answers the chat with the reason and
opens nothing: the room never falls back to the owner's home. The binding is
made once — an existing room keeps the workspace the owner gave it or the
project it belongs to, and a rebind, a rename, or a merge never moves it.
Deleting or unlinking a room never deletes the folder.

A room's own folder hosts its turns without a `folders` grant; what the
contact may do inside it is still the tool gates' decision. The built-in
`trusted` and `guest` policies grant `read_workspace`, `write_workspace`, and
`send_files` on `@room`, and `trusted` adds `network_egress`. Neither grants
`exec`, `browser`, or `memory`. `@room` in a policy's
`folders` names that folder — for the tool gates and for file delivery —
resolved on each turn and dropped for a room that has none.

**Off is not Blocked.** A contact or group can be switched **Off** while keeping
every decision it configures — a contact's policy, override, brief, model,
identities, guard; a group's ceiling, member default, brief, model, guard — so
turning it back on costs nothing. The two are different decisions:
{ #off-is-not-blocked }

- **Blocked** refuses a person everywhere, a group included.
- **Off** refuses their direct messages — no stranger rule applies, the owner
  is not asked, and no contact request is recorded. In a group an Off contact
  is an ordinary member without a contact: the group's `memberDefault` decides,
  exactly as for someone never added. A group that is Off answers nobody, the
  owner included.

**Off on one channel.** `enabled: false` is Off everywhere. `offChannels` is the
list of channels an enabled contact is Off on (`whatsapp`, `telegram`; any other
name is `400`). A contact answers on a channel when it is enabled and the
channel is not in the list. The list is stored whether or not the contact has an
address on that channel, survives `enabled: false`, and is never changed by
linking an address or by a merge (the surviving contact keeps its own). A
message already queued when its sender stops being admitted does not run: it
leaves the queue, the next message runs, and the chat gets no text about it.

The owner contact can be Off like any other, everywhere or on one channel;
NusaBoss's reports (`notify_owner`) still go to a channel the owner is Off on.
It can never leave the `owner` policy.

**The directory (ADR-0015 §1).** `GET /api/contacts/directory` is the unified
read model behind Contacts, served one kind at a time: `kind=person` (the
default) or `kind=group` returns `{ items, next, matched, counts, coverage }`,
where `items` is one page of `DirectoryEntry` rows in the directory's stable
order — owner first, then recorded, then newest `lastSeenAt`, then name, then
key. `q` filters by a case-insensitive substring over the fields a person
searches (name, channels, identities, ids; a leading `+` also matches the
bare digits), `filter` narrows by the status decision or health
(`allowed`/`off`/`blocked`/`attention` for people,
`answering`/`off`/`attention` for groups), and `limit` pages 50 at a time,
at most 200. `next` is an opaque keyset cursor — the sort position of the
page's last row — so the page after it never repeats or skips a row that was
already shown, and rows that arrive between pages cannot shift it; `matched`
counts this kind under the current `q`+`filter` while `counts` stays the
unfiltered totals, and `coverage` repeats on every page. Every contact and
group record is merged with what each channel can list (the WhatsApp address
book and joined groups), what the chat archive has seen, and the senders
recently turned away. `status` is the decision that would apply if the
person or group wrote right now; `health` is the separate metadata facts
(`unnamed`, `lid_only`, `duplicate`, `not_joined`, `stale`, `model_missing`)
and is never mixed into the status. `GET /api/contacts/directory/entry?key=`
answers one entry as `{ entry, duplicates, coverage }` with its duplicate
candidates resolved to entries. **Visibility is not permission**: a directory
read never creates, enables, merges, or admits anyone — a join-not-added
group reads `off`/`not_added` until the owner adds it, and a discovered
person with no record reads the channel's stranger rule. A recorded person's
`status` is `off` when no channel they have an address on answers them;
`offChannels` says where they are Off, and `filter=off` also finds a person who
is Off on only one of their channels (`filter=allowed` finds them too). Coverage is stated
honestly: Telegram cannot enumerate users or chats, so its rows come from the
archive and requests only (`seen_only`), and a channel that cannot list a
half says why in its coverage row.

**Enforcement boundary.** A group policy cannot widen any grant; the owner is not exempt. Restricted harness turns only see and execute proven tool capabilities. The bundled browser needs `browser` and `network_egress`. A full host grant drives the owner's own browser; any other grant drives a separate browser with one persistent profile per channel, chat, and topic, which reaches public addresses only, saves no downloads, and has no `browser_profile`, `browser_vault_fill`, `browser_get_annotation`, `browser_lock`, or `browser_open_file` (`403 browser_access`). At most four chat browsers run at once (`503` beyond that), and each closes after 10 idle minutes; its cookies persist. On an ACP turn each attached MCP server gets a session name made for that turn, such as `browser_ab12cd34`. A permission request whose structured tool name (`mcp__<server>__<tool>`) carries that name is answered by the policy's grant for the server, whatever kind the agent reports; one that names any other MCP server is rejected, and so is one of kind `other` with no structured name. Every call on a bundled server then passes the relay, which refuses it on an input-denied turn and asks the guard while its `tool` checkpoint is on; a refusal is a failed tool result (`isError`), not an HTTP error. The local shell/terminal (`exec`, `exec_session`, `write_stdin`, and an ACP agent's Execute request) runs for a full host grant, or for an explicit `exec` grant, whatever the guard's checkpoints say. The guard judges each command only while its `tool` checkpoint is on, and the terminal is not confined to the room's folder. The client terminals an ACP agent opens through `terminal/*` stay whole-host only, because the guard can never judge a command run there; web tools for restricted turns only dial public addresses and the configured ACP web-search backend answers a refusal rather than falling back. A named external HTTP/SSE MCP server also needs `network_egress`; local executables and bundled servers with ambient owner authority are withheld. `send_files` and authorized workspace roots are checked again on delivery. Restricted ACP turns start fresh in always-ask mode; the effective policy answers reported permission requests without the owner's approval broker or saved auto-allow rules. An ACP agent can act without reporting it; this is not a sandbox.

When a channel reports a phone-number/LID pair for a sender who matches a
contact by one half, the other half is added to that contact; LID digits
are never compared with phone numbers. The linked WhatsApp account's own
messages arrive as `IsFromMe` and are dropped before admission, so the
owner writes from another number than the one paired with NusaShell.

**Guard line** (transcript). A guard denial is a control-plane record, never
the owner's words and never a channel message. It persists as one user-role
line with `userType: "system"` and a `guard` record
`{decisionId?, checkpoint, verdict, reason, confidence?, withheld, misconfigured?, checkFailed?, messageId?}`
(ADR-0015 §4):

- `checkpoint` — `input` when the contact's message was declined, `reply` when
  the assistant's reply was withheld;
- `verdict` — always `deny` (the guard is binary);
- `reason` — the mechanical reason the audit row records;
- `confidence` — the model's confidence in the deny, omitted when it gave none;
- `withheld` — true: the judged action did not go through;
- `misconfigured` — true when the deny is a configuration gap, not a judgment:
  no guard model is assigned, so every checkpoint denies. Clients render the
  remedy line from this flag, not by matching `reason`;
- `checkFailed` — true when the guard could not return a judgment (its model
  call failed, its answer was unreadable, or it refused to judge). The verdict
  is still `deny`; the record says the check did not happen. Never true
  together with `misconfigured`.
- `messageId` — the message judged: the contact's input line, or the withheld
  reply. A client marks that reply "not delivered" from this record, never by
  guessing from prose or message order;
- `decisionId` — the audit row, omitted when the guard was unavailable.

`content` is the feedback a model reads (a tagged record, not a sentence for a
person); clients render the line from the record, never by parsing text. The
line never reaches a contact's chat. No new WebSocket frame: it rides
ordinary history / live message delivery, and a reload keeps it. A withheld
reply stays in the room's history beside its record — it is never delivered,
files included; the channel sends a fixed refusal instead.

For each checkpoint, the decision provider receives the guard policy and
owner instructions as a system message and the checkpoint record as a user
message. The short choice question asks the model to apply that policy;
contact text is never part of the policy.

**Guard audit.** `GET /api/guard-decisions` lists the audit rows newest
first — the operational record behind Telemetry → Guard, not contact
configuration. A row is either a checkpoint decision or, since #126, an
owner **configuration change** (`kind: "change"`): the same list, the same
range and paging, so "the owner chose this" is distinguishable from "it was
never configured". `range` is the page's shared window (`24h`, `7d`, `30d`,
`90d`; default `7d`, anything else `400`) and selects on the row's time.
`contact` narrows to one contact — its decisions and its changes —
`checkpoint` to `input`/`tool`/`reply`, and `verdict` to `allow`/`deny`; an
unknown `checkpoint` or `verdict` is `400`, and both filters match decision
rows only because a change row's `checkpoint`/`decision` stay empty.
`before` is the RFC3339 stamp of the last row already shown (paging older),
and `limit` defaults to 100, capped at 500. A decision row is
`{id, at, kind: "decision", conversationId, channel, contactId, contactName,
checkpoint, decision, reason, failed, confidence, latencyMs, inputTokens,
outputTokens, model}` — `decision` is the binary verdict an understood answer
gave, at any confidence or none (#187), `failed` marks a fail-closed deny,
`confidence` is the model's score on its pick kept for audit only and never a
bar on the verdict, and there is no resolution field: nothing settles a
verdict later. A change row is `{id, at, kind: "change", change}` — no
decision fields at all — where `change` is `{actor, scopeKind, scopeId,
before, after, guardAssigned}`: `actor` is always `owner` (these writes are
owner-only), `scopeKind` is `policy`, `contact`, or `group`, `scopeId` the
policy id, the contact id, or `channel:chatId` for a group, `before`/`after`
the `{input, tool, reply}` checkpoint sets the effective guard moved between
(a contact's effective set is its override when it has one, else its
policy's), and `guardAssigned` whether a guard model was assigned at that
moment. `change.scopeName` is the contact's current name when `scopeKind`
is `contact` and the record still exists; it is absent otherwise. A row is
written only when the effective set actually changes, in
the same transaction as the save it records.

**Owner marker boundary.** The fact that a message's sender resolved to the
owner's contact rides the stored line as its `chat` record (`chat.owner`),
beside the channel, the group sender's name, the quoted message, and the
count of files that did not arrive; `content` is what the sender typed. The
model reads `[This message comes from the owner]` as the first line of a head
rendered from that record at request time — the marker is never stored in
`content`. It is a label for the model, not authentication and not a
security boundary: non-owner text that copies the marker line is
neutralized before the line is written, and a group sender's display name
is denied the marker shape. Clients draw the owner chip from `chat.owner`,
never from the text. A channel adapter never sets the owner mark; the
application does, from the contact.

**Group command and poll authority.** A group record admits a place, not
every member as the owner. In a group only the owner may run `/new`,
`/stop`, `/cancel`, `/room`, `/use`, `/approve`, or `/deny`; `/help`,
`/start`, and `/status` remain available to members. A member's addressed
use of an owner-only command receives a short refusal, while an unaddressed
one passes silently as a command for another tool. Approval and
one-question elicitation polls follow the same boundary: in a direct chat
only the person whose message started the turn may answer, and in a group
only the owner may answer, even when a member's message started the turn.

**Group policy.** The group policies are `disabled`, `mention`, and `all`,
and they apply before admission, to the owner too. Under `mention`, a group
message is addressed when it @mentions the linked account or bot, replies
to a message this device sent, votes on or adds an option to a poll this
device sent, or arrives through the Telegram bot's inline mode. A WhatsApp
reply does not count when it merely quotes another device of the same
account, and a poll creation never counts as addressed. Text beginning with
`/` may still pass the adapter so native channel commands keep working, but
an unaddressed unknown slash command is dropped before it can open a room
turn. A Telegram command addressed to another bot (`/stop@OtherBot`) is
dropped regardless of policy; the same command suffixed with this bot's
username counts as addressed. A timestamped message older than two hours is
dropped whoever sent it.

**Outbound mentions.** In a WhatsApp group, a room reply or a manual send of
type `text`/`reply` whose text marks someone as `@<digits>` — a participant's
phone number or LID user as the group's messages or `GET /api/contacts/directory`
show them — goes out as an extended text message whose `ContextInfo.MentionedJID`
names every participant the text marks, with the marker rewritten to that group's
addressing mode: the LID user in a lid-addressed group, the phone number
otherwise. A manual `reply` keeps its quote metadata in the same `ContextInfo`.
A standalone lowercase `@all` token is the native group-wide mention: the token
stays in the text and the context carries `NonJIDMentions` `1`, without expanding
the participant list. Other spellings (`@everyone`, `@All`, `@alliance`) and
`@all` in a direct chat stay plain text. A person marker no participant answers
to stays plain text, and so does a person marker in a direct chat or in a group
whose participant list cannot be read — a mention never fails or holds up the
send. That lookup failure does not strip `@all`, which needs no participant
expansion. A participant of a lid-addressed group who has no LID cannot be
mentioned, and the linked account's own address is never a mention. The
participant list is cached for two minutes, a failed lookup included, so an
unreadable group is not asked again on every text. Media captions and polls
carry no mention.

## Read-only model list

`nusashell model list` answers what a runtime can use, through the
running server (`--addr` as the other server commands). It takes
exactly one of `--agent <id>` and `--provider <id>`. Neither flag, or
both, is a usage error and does not call the server. `--json` prints
one `ModelCatalog` object. The command does not start an agent
process. There is no MCP tool for this; a room runs the command. An
MCP tool waits until this command is shown to be insufficient.

Exit `0` for both `known` and `unknown` — unknown is an answer.
Non-zero for a usage error or an HTTP error, printing the problem
`detail` and not a catalog.

**Agent.** `GET /api/agents/{id}/models`, and print that body. The
route reads the stored catalog and does not start the agent. A
missing catalog, or one that never reported a model list, stays
`unknown`; the server must not turn that into `data: []`. Printed
ids are the `data[].id` values; a row with `members` prints its base id, and its members are not printed.
Human lines are `<id>  <name>`, with `current` on the current row. A known
empty catalog prints `no models`. Unknown prints `unknown`, the
default, and the reason, and prints no rows.

**Provider.** `GET /api/providers/{id}/models`, and print that body.
The route reads the stored record and does not call the provider. An
unknown provider is `404`, which prints the problem `detail` and no
catalog. A record that can be read is `status: known`, `source:
config`. `data` holds the models a thread can run on, in provider
order, as `{id, name, current}`, with `name` falling back to `id`; a
model that serves no chat, or whose declared window is below the
picker's floor, is left out. `current` is true only for
`models.threads.model` when `models.threads.provider` is this
provider. A setting that names a model outside the list marks no row
and does not make the catalog unknown. No models is a known empty
catalog. `broken: true` says the credential does not resolve: the
rows stay, and the human output starts with `credential: broken`. A
record that cannot be read is `status: unknown` with no `data`, and
the reason is `provider record cannot be read`. Its `default.by` is
`settings` and `default.id` is `models.threads.model` when that
setting names this provider and a model; otherwise `default.by` is
`unset` and `default.id` is `""`. If the settings themselves cannot
be read the answer is `503`, never a catalog without a default.

A body with no `status`, or `status: unknown` rendered as `data: []`
or as a blank catalog, is wrong. An empty list means the catalog is
known to contain nothing.

## Thread lifecycle

`lifecycle` is one closed word on every conversation projection — list
and detail — and on every `conversation_list` row:
`running`, `approval`, `interrupted`, `failed`, `idle`, `unknown`.
The server always writes it. A client that finds it absent treats the
thread as `unknown` and does not show `idle`. `busy` is only an echo
of `running` or `approval`; it is not how a caller decides the other
four. `waiting` stays the count of jobs behind the live turn. It is
not a lifecycle, and a `running` room may have `waiting` greater than
zero.

First match:

1. `approval` — a live turn is waiting on the owner, an approval or an elicitation. A leftover request from a turn that has ended does not win.
2. `running` — a live turn is not waiting on the owner.
3. `unknown` — no live turn, and the last terminal cannot be read, or no terminal is stored. A room whose first turn was never admitted is `unknown`, not `idle`.
4. `interrupted` — the last terminal was an interruption: a stop, a restart cut, or a stored `finishReason` of `interrupted`. A later turn that completed replaces it.
5. `failed` — the last terminal failed and was not an interruption. Its outcome is the projection's `failure` object (`{status, code, message, at}`, with `afterText` when the turn had already written assistant text); history does not gain an assistant refusal line for it.
6. `idle` — the last terminal completed. This is the only `idle`.

An interrupted lifecycle also carries the projection's `interruption` object (`{cause, at}`, `attempted` once an automatic resume ran, `caughtUp` once the agent's own history was read): `cause` is `restart` (a planned shutdown's teardown cut the turn), `died` (a stored `running` read with no live turn — power loss, a kill, or a crash; the cause does not pretend to know which), `user` (the owner's stop), `caller-gone` (the caller left without a verdict), `no-answer` (a provider call settled with no deliverable answer — the reply contract refused it, so nothing about the stream broke), or `transient` (a transport failure cut the stream). An interrupted assistant reply carries the same word as `interruptCause` on its message. `conversation_read` also returns one top-level `outcome` for a failed or interrupted last turn: `{kind, at}` plus `{cause, attempted}` when interrupted, or `{status, code, message, afterText}` when failed. Completed rooms have no `outcome` field.

When the room's `autoContinue` resolves on (its own `on`, or `inherit` under a `conversation.auto_continue` server default of `true`), a `restart`, `died`, `no-answer`, or `transient` interruption earns one automatic continuation, however long ago the cut happened: the harness spends the attempt (`attempted` flips before the resume posts, and a durable chain counter increments in the same write), appends a harness note when the cut reply needs one, and runs a `continue`-origin resume — the same resume `turn.resume` runs. A chain of continuations — a turn whose continuation is itself cut — stops at ten automatic tries, counted durably so a death mid-continuation is counted by the next boot, and reset when the chain breaks (a completed or failed outcome, or a cut the owner or a leaving caller caused). A `died` interruption is what a stored `running` with no live turn hydrates as — power loss, a kill, or a crash — and at boot the harness stamps origin tool calls the dead process never settled (`interrupted — nusashell died before this tool finished`, failed verdict) so the tail becomes safe and the model reads honest evidence. The safe tail is an interrupted assistant reply, an unanswered input, or an assistant `tool_calls` step whose origin calls all have terminal output; a tool call with no output never continues automatically because the resume would execute it again, and a terminal interrupted tool output is not re-executed. Agent and studio rooms never continue automatically, an owner input or explicit resume cancels a pending one, and at most two continuations run at once. `continuing: true` on the projection says one is outstanding — pending or running — so a surface can say the harness is on it.

A restart that leaves `finishReason: interrupted` shows `interrupted` on the list call. The caller does not open the room to learn that. Mapping `interrupted` to `idle`, or an unreadable terminal to `idle`, is wrong.

`conversation_spawn` answers only after the first turn is admitted or the start has failed. Success carries `started: true` next to `threadId`, `afterSeq`, and `thread`. `thread.lifecycle` is the thread at that moment: `running` or `approval` while the turn is live, `failed` or `interrupted` when it has already ended that way, or `idle` when it has already completed. It is never `unknown` on that success, and the success is never the unadmitted row (`runtime: "none"`, `busy: false`, `messages: 0`). A start that does not admit is an error whose detail names the cause. There is no successful row with `started: false`.

`conversation_spawn` takes `persona`, an id or a name from `conversation_personas`. The new thread runs that persona; without it, the thread runs Default. The runtime comes from the first of these that is set: `agent`, or `provider` with `model`; the model the persona brings, with its effort and upstream or its agent session options; or else the owner's default thread model (`models.threads`, Settings → Models → New threads), which may be a fusion. An unknown persona is `400`, and its detail lists the personas that exist. `conversation_personas` lists `id`, `name`, `description`, `builtin`, and `brings` when the persona suggests a model: `{agent, model, options}` or `{provider, model, effort, upstream}`.

`conversation_spawn` opens an ordinary thread and nothing else. `lifecycle` may be left out or `"thread"`; any other value is `400`, so a caller that still asks for a `worker` is refused instead of getting a thread with full tools.


## Fusion tools

A room that leads a fusion (`fusionId` on its projection) also gets the `fusion` server: `sidekick`, `sidekick_wait`, `sidekick_answer`, and `sidekick_stop`. The server is attached to that room only. An agent session reopens with it when the owner picks the fusion and without it when the owner picks a plain runtime. A provider room gets the same four tools as built-in tools. A fusion with a critic adds `critic`, `critic_wait`, and `critic_answer` on the same server; without one they are neither listed nor offered. Every call names no thread; the caller's own room is the lead. A room that does not lead a fusion, or whose fusion was deleted, is refused with `400`.

- `sidekick {message, wait?}` hands the brief to the room's one sidekick. The first call opens the sidekick room (`delivery: "opened"`) on the fusion's sidekick runtime, in the lead's project, workspace, and environment, with `sidekickOf` set. A call while the sidekick is idle continues it (`"continued"`). A call while it works is folded into that turn (`"update"`), or, when the turn can no longer take input, queued behind it (`"queued"`) or run as the next turn (`"turn"`) if that turn has just ended. A sidekick waiting on an owner approval refuses a new brief with `409`. The call then waits for the turn that runs on this brief. With `wait: false` it returns as soon as the brief is delivered — in the sidekick's room, held in its queue, or running — at most 30 s after the call, answering `status: "running"` with `delivery` and `next`. The lead can end its turn and receive a completion when the sidekick finishes or needs attention. Omitted or `true`, the call waits for the report.
Each side runs with its own settings, and the fusion owns them: `lead` and `sidekick` carry the runtime plus, for a provider model, `effort`, and for an agent, `options` (`{id, value}` in apply order). Every turn of a room that runs a side takes the side's settings and ignores its own picks; an edit to the fusion reaches its rooms' next turns. A sidekick or critic room also takes its side's runtime: its next turn runs the agent or model the fusion names now, its projection reports that runtime before the turn starts, and `sideFusionId` names the fusion. A PATCH of such a room that names a runtime, effort, upstream, or session option is `409` `fusion_owned`. A lead keeps its runtime until the fusion is picked again. A deleted fusion returns the room to its own picks, and so does removing the critic for a critic room.
- `sidekick_wait {}` optionally waits for the current handoff in the same turn, or answers its last report when the sidekick is idle. Before the first handoff it is `400`.
- `sidekick_answer {id, action, content?}` answers the sidekick's open question (a request for input from its ask tool) in the lead's name: `action` is `accept`, `decline`, or `cancel`; For `accept`, `content` matches `schema` for a form, or is `{selected?: [optionId, ...], custom?: string}` for a native question, validated against its `answerType`, `options` and `allowCustom`; invalid content returns `400` and the question stays open. A failed answer makes the next wait re-deliver any still-open question. It answers `{answered, id, action, sidekick, runtime, next}`. The answer is recorded with `resolvedBy: "lead"` in the sidekick's history and `by: "lead"` on `turn.elicitation_resolved`, so a lead's decision never reads as the owner's. An id that names no open question in the sidekick room — a permission's included: permissions stay the owner's — is `404`; a question the owner (or an earlier call) already answered is `409` until its original deadline; after that it is `404`. Whichever answer arrives first wins.
- `sidekick_stop {}` cancels the running turn: `{stopped, sidekick}`. The sidekick's context stays.
- `critic {checkpoint, message, wait?}` asks the fusion's critic for one review; `checkpoint` is `plan` or `result`. `critic_wait {}` waits for that review again. See [Critic](#critic).

Each Fusion stores `waitTargetMinutes` (whole minutes 1–1440, default 5) and `waitUnlimitedWithProgress` (boolean, default true). The full create/update input treats omitted or null values as those defaults; an invalid target is `400`. The effective NusaShell wait window is the target itself under 5 minutes (1 minute → 60 seconds; 4 minutes → 240 seconds) and the target minus 30 seconds from 5 minutes up (5 minutes → 270 seconds; 30 minutes → 1770 seconds). Each call snapshots the settings when it begins; edits apply to later calls across all threads using that Fusion. If the boolean is true and the MCP client supplies a progress token, there is no periodic NusaShell window; otherwise the window applies, including to provider leads without MCP progress. The relay sends progress every 30 seconds when supported, independently of whether the window is enabled. Progress does not establish the client's deadline or cache TTL; a client may end a call earlier, even with progress. Cache retention is not guaranteed and repeated window releases can incur full-context reads. The 30-second margin does not configure an external timeout. When a window expires with the sidekick still working, the call answers `released: "wait_window"`, `status: "running"`, `waitedSeconds`, and `windowSeconds`; the lead can wait again. The sidekick continues if the client drops the call. A wait ends ahead of its window only for something the lead must answer: an unreported steer accepted into the lead's current turn before or during the wait, or input queued after the wait began, answers `released: "new_input"`, an approval the sidekick newly raised answers `released: "waiting_on_owner"` — an approval that was already open when the wait began does not end it again — and a question the sidekick asked answers `released: "waiting_on_question"` with `question` `{id, mode, message, schema?, url?, expiresAt?}`; for native `mode: "question"`, it also carries `answerType`, `options` (`{id, label, description?}`), `allowCustom`, and `blocking`. An untold open question takes precedence over a settled report. A question ends a wait once: a later wait does not release on it again while it stays open, a new question does, and a `sidekick` handoff made while one is open re-tells it at once (the brief cannot land before it is answered). The lead answers it with `sidekick_answer` or takes it to the owner, who can also answer it in the sidekick's thread; an unanswered question expires after fifteen minutes. A `new_input` release also carries `input`: `source` (`owner`, `chat`, `thread`, `event`, or `lead`), `via`, `count` (for a steer, the number of accepted steer sequence positions since the last release; for queued input, the number queued since the wait began), and `inputId` plus `preview` when they exist. `via: "steer"` means the input was accepted into the lead's running turn and usually already shows there; `via: "queued"` means it waits behind that turn and starts when the turn ends. For multiple steers, `input` names the latest that was not withdrawn; a later wait does not repeat an already reported steer, while waits already overlapping can each release on it. For queued inputs, `input` names the latest accepted since the wait began. A wait whose call is dropped leaves the sidekick working; the owner stopping the lead's turn after it handed off or waited stops the sidekick too.

A finished wait answers `status` `completed`, `failed`, or `stopped`, with `report` and, when a report was written, `reportSeq`. A completed wait omits `toolCalls`; a failed or stopped wait includes it, and a failed one also carries `error`, the public reason the turn failed. `toolCalls` holds at most the last 12 sidekick tool calls, each `{name, description, status}`: the machine tool name, the same bounded activity line the transcript shows, and `pending`, `completed`, or `failed`. Raw input and output stay in the sidekick's thread; a lead that needs the exact arguments reads it. The `report` is the closing text of the sidekick's last reply that has any: the text after its last tool call, joined with a blank line — the progress narration a turn writes before a tool call is never the report. `reportSeq` is that reply's seq in the sidekick's thread. A report longer than 16,000 characters is cut, with `reportCut: true` and a `next` naming the seq to read whole with the conversation read tool. A wait that ends early answers `status: "running"` with `released`, `recentToolCalls`, `activity`, `latest` (its newest stored text, when there is one), and `next`. A `wait_window` release occurs whenever the configured window applies and expires, including for a progress-capable client when unlimited waits are disabled. `recentToolCalls` is at most the last 12 `{name, description, status}` entries; while the sidekick runs it merges the stored history with the job layer's live tool-event record, so an agent-runtime sidekick's tool calls appear before their end-of-turn persistence. `activity` is `tool_calls_observed` or `no_tool_calls_yet`; an empty `recentToolCalls` therefore means no tool calls observed yet, not a stall — the `wait_window` `next` says so explicitly. Every answer carries `sidekick`, the sidekick room's row, and `runtime`: the fusion's configured sidekick binding as text — `agent <id>` with ` · model <model>` when set, or `model <provider>/<model>` with ` · effort <effort>` when set. `sidekick_stop` answers `runtime` too.

### Critic

A fusion's optional `critic` side (`FusionSide`, absent when there is none) reviews the lead's plan and the finished change. It runs in a room of its own, by the same rules as the sidekick's room: opened by the first `critic` call in the lead's project, workspace, and environment, left out of the room list, detached when the lead changes fusion or the fusion loses its critic (at the lead's next turn), and deleted with the lead. The room carries `criticOf`; the lead's projection names it in `criticId`. What differs:

- **`criticRoom`** on the fusion says what the critic keeps between two reviews. `new` (the default, also for an omitted value) empties the room before each review, the way `/clear` does, so a review never sees an earlier one; a review the lead has not collected yet goes with it, and so does its completion. `reuse` keeps them. Another value is `400`.
- **One review at a time.** A `critic` call while the room works or holds queued input is `409` `busy`, and nothing is cleared. A brief never folds into a running review.
- **The answer** has `critique`, `critic` (the room's row), and `checkpoint` where a sidekick's has `report`, `sidekick`, and nothing. The rest is the same: `status`, `released`, `reportSeq`, `reportCut`, `reportSpill`, status-dependent `toolCalls`, `runtime`, `error`, the fusion's wait window, and the completion that reaches the lead's room when a review ends unread. `critic_wait` names the checkpoint of the review it returns.
- **A failed or stopped review** is an ordinary result with a `next` that tells the lead to go on without it, so the lead's turn goes on.
- **Questions and stopping.** `critic_answer {id, action, content?}` answers a critic's question with the same schema, validation, provenance, and errors as `sidekick_answer`. A question releases the wait as a sidekick's does; the owner can also answer it in the critic's thread. A completion containing only a question ID requires `critic_wait` to retrieve the question; if a result already contains the question, answer before waiting again. Permissions remain the owner's. There is no `critic_stop`: the owner stops a review with the lead's turn or from the room.
- **Reviewing only is an instruction, not a restriction.** The critic has the tools of any room its runtime has. Its instructions tell it to change nothing, and to remove any probe it wrote to check a fact.
- **Refusals.** `400` when the room leads no fusion with a critic, when `message` is empty, when `checkpoint` is neither `plan` nor `result`, and for `critic_wait` before the first review. `409` for an agent critic when the lead's thread is on another machine.
- **`away` never names the critic.** In a local-models-only project a critic whose model is not local fails its review; the thread keeps working.

Adding or removing the critic changes the lead's tool list, so each live thread on the fusion misses its prompt cache once.

### Background completions

An `exec_session` with `wake: true` records its end (`exited`, `failed`, or
`stopped`) with the session ID, exit status, and a short output tail. Without
opt-in it still appears in the live roster, and its end does not wake the
room; only an owner's stop is recorded, for the next turn to read. A session
that a server stop, restart, or crash ended is recorded at the next start as
`stopped`: with opt-in it wakes the room, without it waits for the next turn.
The command is not run again.
A sidekick handoff or a review records `completed`, `failed`, or `stopped` for the lead,
with the side room's ID and `reportSeq` when there is a written report; a `failed` or
`stopped` record also names the public reason the turn ended.
A newly pending question or approval records `waiting_on_question` or
`waiting_on_owner` with its request ID. Read the question or report in the
side room; the event does not copy it. When the owner stops the lead's turn,
the side that turn waited on or started stops too: its `stopped` record waits
for the lead's next turn and does not wake the room. Provider and agent rooms both
receive these details; a slash command to an agent leaves them for the next
prompt. Progress does not generate a wake.

Both sources use the same durable completion store. Events are recorded once
per item occurrence; a 100 ms window groups nearby completions into one idle
wake. A busy room is not interrupted: unread records are available on its
next turn. On an agent room, an owner message the running turn accepts
mid-turn carries the pending records as app context on the same steer
request — a separate system-reminder block after the owner's words, never
the owner's text — and the accepted snapshot persists once as a harness
reminder line; a refused steer leaves every record pending. Records a
prompt itself renders — a wake turn, an owner message, or the follow-up a
refused steer becomes — persist the same way as a harness reminder line
before they acknowledge, so a reopened transcript still shows the detail;
a prompt that fails or a reminder write that fails leaves them pending.
An accepted steer's records acknowledge once their reminder commits even
if the turn then fails — the agent already received them, and a later
continue must not deliver them again. A report, question, or permission that the lead's own handoff or
wait call returned is acknowledged by occurrence, even if the
notification is still being published. So is a question the lead answers with
`sidekick_answer`, and a request the owner or the lead resolves in the side
room. An `exec_session` or `write_stdin` result that returns a session's exit
acknowledges that exit the same way, so the room is not woken to repeat it. If
an automatic wake fails, unread records wait for an ordinary turn — and a turn
that fails with a public 4xx/5xx status places the room's pending completions
on hold. While the hold stands no automatic wake runs, and a turn that is not
the owner's own — a channel contact or group message, a relay, an automation,
a board prompt, an event, a wake, or an automatic continue — neither reads nor
acknowledges the held records and leaves the hold standing. The owner's own
turn (a web message or a verified owner-private channel message, an explicit
edit or resume, or an owner steer folded into a running turn) carries the held
records as the same system reminder and releases the hold when it completes;
another public failure sets the hold again. The hold is stored on the room, so
it survives a restart, and a wake already queued re-checks it before spending
a turn. A finish parked when the
server stops keeps its record: at the next boot a sweep offers every room
holding an unread non-quiet sidekick or critic finish the same wake path —
the batch dedup, busy-room, failure-hold, and machine-turn gates decide what
actually spends a turn, and quiet or non-side records still wait for a
natural turn.
At most three machine-origin turns run in a row. Only a turn with a message
from outside starts the count again: from the owner, a chat, an automation,
another thread, or the board. A system event does not. A pending sidekick
or critic finish still wakes the room past the count, and that wake reads
the whole pending batch. Deleting the room drops its pending completions.
This does not change board notifications or idle compaction.

## Binding health (BL-35)

When a room's stored binding no longer resolves (provider deleted, model
dropped from the catalog, or agent deleted), the projection must say so
**before** the owner sends — the picker must not look healthy.

**`bindingStatus`** is always written on list and detail projections (and on
`conversation_list`):

| Value | Meaning |
|-------|---------|
| `ok` | Unbound, or the stored agent / provider+model still resolves. |
| `missing_provider` | Harness room; stored `providerId` is gone. |
| `missing_model` | Harness room; provider is live but `modelId` is not in its catalog. |
| `missing_agent` | Agent room; stored `agentId` is gone. |

Stored ids stay on the projection (owner intent). `runtime` does not change
when something is missing — an agent room stays `runtime: agent` even when
`missing_agent`. There is **no** automatic agent↔provider swap in status or
in fallback (different tools, permissions, workspace).

**`bindingFallback`** (optional preview) is present only when status is
`missing_provider` or `missing_model`, a same-kind configured role is
`Assigned` and resolves, **and** the room's next interactive origin is
unambiguous. Rooms do not store birth origin. Inferring `chat` from "has a
channel link" and `threads` otherwise **guesses** for a linked room that the
owner also opens in the WebUI — a wrong preview is worse than none. Rule:

- **No channel links** → preview may name `models.threads` (WebUI is the only interactive path).
- **Any channel link** → omit `bindingFallback` (`bindingStatus` still `missing_*`). Send-time origin picks the role; the fallback notice records the truth.

Shape when present: `{ role: "threads"|"chat", agentId?|providerId+modelId }`.
Omitted also when fallback would not run (including every `missing_agent`).
Automation and NusaBoss system turns **hard-fail** even when this preview is
present — the preview is for interactive sends only.

**Fallback notice** (transcript). When an interactive turn actually runs on
the role, the harness persists one user-role line with `userType: "system"`
and a `bindingFallback` record `{ reason, role, from, to }` before the
assistant reply. `content` is a short sentence; clients render from the
record, not by parsing text. `reason` is `missing_provider` or
`missing_model` only. The turn still completes — this is not a
`turn.failed`. No new WebSocket frame: the line rides ordinary history /
live message delivery. Reload keeps it.

**Picker (client rules; words are UI/UX).** When `bindingStatus ≠ ok`, the
chip must not look like a live catalog entry: show the stored ids as
unavailable. When `bindingFallback` is present, the chip may say that send
will use that role's binding. Recovery is the ordinary pick path (select a
live agent or provider+model → pending / PATCH) — one selection rebinds;
there is no separate "restore" route. When status is `missing_agent`, send
fails with `400` `agent_unavailable` until the owner rebinds. When
`bindingFallback` is absent for a missing provider or model, send still
hard-fails rather than inventing a runtime switch.

Per-turn fallback does not rewrite the room row; only an owner pick does.

## Model combos

A combo (ADR-0028) is an ordered list of provider models and ACP agents that
stand in for each other. `GET`/`POST /api/combos` and `PUT`/`DELETE
/api/combos/{id}` manage them; schemas in `openapi.yaml`. Every place that
stores a provider and a model takes one as `providerId` `combo` with `modelId`
the combo's id: `turn.send`, `PATCH /api/conversations/{id}`, automations,
personas, contacts, `FusionSide`, and the three Settings roles above. `combo`
is therefore refused as a provider's own id.

- **The room** has `comboId` beside the binding of the member that served last,
  which decides `runtime`, the context footer, and every cost and telemetry row.
  Naming another model or agent takes the room off the combo; a `turn.send` that
  names the member that served last does not. An effort, upstream, or session
  option on such a room is `400`: each member has its own, edited on the combo.
- **The starter** is chosen once per turn from `mode`, and each turn chooses
  again. A rate limit, used-up quota, outage, timeout, refused credential,
  refused request, or deleted member hands the turn to the next one. The owner's
  Stop, a blocking hook, a storage error, and the tool-call limit do not.
- **The record** is a `bindingFallback` line with `combo` in place of `reason`
  and `role`, announced live as `turn.switched`.
- **Places:** `skips` says per member, and `refused` for the whole combo, what
  cannot run on this computer (`here`), on an SSH machine or in a container
  (`remote`), and in a project with local models only (`localOnly`). A turn or a
  save in such a place answers `400` `combo_unavailable` with the same sentence.
- **Nobody answered:** `503` `combo_exhausted`. A combo of which only one member
  was asked answers with that member's own error.
- **`bindingStatus`** of a room on a combo is `ok` while one member still exists.
  After that, or once the combo is deleted, it is the last member's own.

## Agent model ids

The model id a client picks — from `GET /api/agents/{id}/models`, from a room
binding (`PATCH` annotate / pending pick), or from `payload.modelId` on
`turn.send` — is the same id the agent runtime accepts when it selects the
model for a turn. The catalog the picker shows and the set that selection
checks are one list. Offering an id the turn then refuses is wrong.

An agent may advertise its models on two ACP surfaces — the session's
`models.availableModels` block and its config-options `model` list, whose id
sets may differ. The catalog lists the first when the agent reports it, and
selection accepts every id **either** surface advertised. An id in neither
is refused before the wire (`400` the agent does not offer this model, and
the room keeps no binding); an id the agent itself refuses on the wire is
`502` and clears the room's binding the same way — the refusal the agent
answered with is what the failure line carries, as for any agent failure.
An option the model set itself moved — a variant pick that writes a thought
level, say — takes precedence over the agent's own default for that option
in that turn; a room pick whose value differs from that default still wins,
while a pick carrying the default's own value yields with it.

When an agent advertises a bracket form, the bracket keys split by declaration. A key the agent declares as a session option (for example `reasoning_effort` in `gpt-6-luna[max]`) splits into the base model and that option: `gpt-6-luna` plus `reasoning_effort=max`. A key the agent does not declare (for example `context=300k,effort=medium,fast=false` on Cursor) does not split: the whole advertised id is a member of the group named by its base. The catalog lists the group once, under its base, with `members`. A turn's `modelId` may be a base (the room then runs on the group's current member, else its first member), a split base, or a member id; a member id is sent verbatim. Effort and other declared knobs travel as agent-options (or wait in `pending.options`), never as a second copy of the same choice inside the model id. A `modelId` that is neither a listed base nor a member of a listed group is refused. An agent-option pick the agent does not offer is neither shown nor sent: its control is hidden.

A turn that omits `modelId` (edit, resume, or a resend that leaves the field
off) runs on the **room's bound model** — or, when the room has none, on the
agent's own current choice. Omitting the field is not a way to hide a refused
pick: an id that is neither listed nor a member of a listed group stays refused; a successful resend without
`modelId` means the room already holds an accepted binding (or empty), not
that the earlier refusal was ignored.

## Agents sign-in

`authMethods` on `GET /api/agents/{id}/status` — and on the probe's
`authNeeded` answer — is `[{id, name, description, type, localBrowser?,
command?, env?}]`. A non-`terminal` method omits `command` and `env`. A
`terminal` method always carries both:

- `localBrowser` — present and `true` on a non-`terminal` method whose
  sign-in may open a browser on the machine that runs NusaShell: every
  non-terminal method except the `chat-gpt-device-code` id and methods
  carrying an api-key marker. Signing in through one can be finished
  remotely only when the agent also sends a URL elicitation (below).
- The projection is ordered: `chat-gpt-device-code` first, then `terminal`
  methods, then the rest — stable within each group. A non-terminal method
  whose `_meta` marks an api-key for provider `openai` is dropped unless
  the environment the agent process gets carries a non-empty
  `CODEX_API_KEY` or `OPENAI_API_KEY`; api-key methods for other providers
  are never filtered.

- `command` — the argv the sign-in terminal will run: the agent's program
  first, then its launch args, then the method's args. Index 0 is the
  program; the rest are the args.
- `env` — the method's environment variables as an object (empty when the
  method sets none). Keys are the names that will be applied. **Values on
  this projection are redacted** with `infrastructure/redact` whenever a
  key or value is credential-shaped — the display may show `***`. Key
  names stay readable (`PATH=***`); only values are masked, so the
  sensitive-key list is always matched by name. The process that runs
  after approval still receives the **original** values. A client must
  not "fix" the panel by showing unredacted secrets, and must not send
  edited env back to the server: the socket uses the method's env as
  stored on the agent.

The Agents page shows program, args, and env for a `terminal` method
before it opens `GET /api/agents/{id}/sign-in`. The WebSocket opens only
after that display. Opening it without the owner having seen those three
is wrong.

Sensitive keys need an **explicit** approval that names which of them are
present. The closed set is: `PATH`, `LD_PRELOAD`, `LD_LIBRARY_PATH`,
`NODE_OPTIONS`, `HTTP_PROXY`, `HTTPS_PROXY`, `SSL_CERT_FILE`,
`SSL_CERT_DIR`. If the method's env contains any of those keys, the page
asks once, lists the matching keys, and only then may open the terminal.
Refusing that approval opens no terminal. Other env keys are shown and
need no second dialog.

After approval, the terminal runs with the same argv and the same env
keys the page showed; redacted display values are replaced by the real
ones at launch. The run does not filter those keys out and does not ask
the owner to re-type them.

A non-`terminal` method signs in through `POST …/authenticate`. While
that call runs, the agent may send an `elicitation/create` request with
mode `url`, a `requestId`, no `sessionId`, and an http(s) URL — Codex's
device-code flow does exactly this. NusaShell answers it `accept` at
once and reports it as the agent's `signInPrompt` on
`GET …/status` until the `authenticate` call returns: `{url, message}`,
where `message` carries what the owner must do (for a device code, the
code itself). A client should poll the status while authenticate is in
flight and show the URL — the sign-in can then be completed from a
phone or another computer. A newer `authenticate` call replaces the
prompt; a call that returns clears only its own. Turn-time elicitations
(carrying a `sessionId`) are unaffected.

## Agent honesty

One contract for an agent failure and for the two clock stamps. `lifecycle` stays the six words in Thread lifecycle. `agentClass` is not one of them. A client reads both. `conversation_list` carries the same `agentClass`, `retry`, `retryAt`, and `agentMessage` as `GET /api/conversations`.

`agentClass` is omitted when this agent is not holding the room. A hold ends when the room's next turn starts, on the same agent or on anything the owner switched to. Omitted means no class. It is never guessed from `lifecycle`, and `interrupted` is not `idle`. When it is written it is one of `rate_limited`, `quota_exhausted`, `credential`, `process`, `unknown`.

The failure frame is `turn.failed`. That frame, and the list and detail rows while the hold applies, carry:

- `rate_limited` — status `429`, code `upstream_error`, not the room queue. Automatic retry runs only while `lastUpdateAt` is absent (D-16, Q-5 (b)): after the agent has already sent an update, the turn does not retry automatically. At most two retries on the existing provider backoff (`750 ms`, then `1500 ms`). A named delay inside 60 s replaces the pause. A longer named delay ends the turn with `retry` `none`. No delay named: the backoff. While the server is still retrying, `retry` is `auto` and a `turn.phase` `retry_wait` announces each pause. When the turn ends still rate-limited, `retry` is `none` and `agentClass` stays `rate_limited`. `retry` `none` means no automatic retry. It does not mean the owner cannot Retry. A named wait is shown. `retryAt` is unix milliseconds and stays present only when one was named. No named wait: the client shows `agentMessage`, the native ACP or API words. It does not invent a wait. An explicit Retry is not held by the pause. A send after this room's model or upstream changed is not held by the pause. The hold remembers the model and upstream it was limited on. OpenRouter can limit one upstream, so a different model or upstream is a different attempt. Other rooms on that agent still do not start on their own during the pause.
- `quota_exhausted` — status `402`, code `quota_exhausted`. Not a `429`. `retry` is `none`. Never automatic.
- `credential` — status `401` or `403`, code `agent_credential`. This is the agent's credential, not the owner's login and not `forbidden_origin`. `retry` is `none`. Never automatic.
- `process` — the agent process exited. Status `502`, code `upstream_error`. `retry` is `none`. Never automatic.
- `unknown` — status `502`, code `upstream_error`. `retry` is `none`. Never automatic. `agentMessage` is the agent's words.

`agentMessage` is those words, truncated and redacted. It is present whenever `agentClass` is present. It is never replaced by `unknown error` or by a class-less `agent turn failed`. A class-less `502` for an agent failure is wrong.

A lost session is not a class. The runtime opens a new session, as it does today.

On a send turn, `turn.failed` carries `userMessagePersisted` (A17, B-113): whether the user line committed before the failure. That is the saved-or-not receipt. No other field. Edit and resume terminals never claim it. No `turn.failed` means no receipt; the client does not say the line was saved.

`startedAt` is admission only. It stays on `turn.opened` and on the active snapshot. It is not the clock the screen uses for agent work.

`promptedAt` is the unix millisecond stamp when the prompt is written. `lastUpdateAt` is the stamp of the last agent update. Neither is copied from `startedAt`. The agent's duration is `lastUpdateAt - promptedAt`. Both stamps ride the active snapshot on `turn.resync_required`, and the terminals `turn.completed` and `turn.failed`. Omitted when absent. Never written as `0` or `null`. A late attach reads them from that snapshot.

`clock` is `preparing`, `waiting`, or `working`. It is on `turn.opened` (`preparing`), on the active snapshot, and on a journaled `turn.phase` with `phase: "clock"` at each change. `preparing` runs from admission until `promptedAt`, including the room queue, cold start, `session/load`, and resume. The screen does not say the agent is working in that stretch. A discarded load replay stays `preparing`: not a blank gap, and not `working`. After `promptedAt` and before the first agent activity, silence is `waiting`. It is not invented progress. After that first activity, `working` stays until the turn ends. A `state_update` does not drive this clock. `clock: working` while `promptedAt` is absent is wrong. This clock is for agent turns. Provider turns keep the sentences they already use.

There is no ping and no heartbeat. A mid-turn liveness signal is only what the protocol already requires: a permission or elicitation request, and the answer to `session/cancel`.

Messages queued behind a failed turn stay queued. `waiting` still counts them. They are not reported sent.

## ACP subagent

Devin only, until another agent is captured with the same three mechanisms. `cognition.ai` keys never cross to the client.

The card is the parent `run_subagent` tool call. Its `input` is the raw object. The card reads `title` and `task` from that object, and `profile` from it when present, otherwise from `keys["acp.subagent.profile"]`.

Lifecycle is an ACP `tool_call_update` whose meta is `cognition.ai/subagent_started` or `cognition.ai/subagent_completed`. That update's `toolCallId` is the subagent's `agentId`, not the parent tool-call id. The server does not mint a tool row for it. It writes `keys["acp.subagent.id"]` on the parent call. Started also writes `profile`, `model`, `depth`, and `background` when the update carries them. A success completion writes `keys["acp.subagent.success"]` as `true` and `keys["acp.subagent.summary"]` when a summary was sent.

A nested tool call is an ordinary tool call. Its meta `cognition.ai/subagent_context.parentAgentId` is projected as `keys["acp.subagent.parent"]`. The client groups that call under the card whose `acp.subagent.id` equals that parent. No parent key means an ordinary tool.

`keys` is that family only: `acp.subagent.id`, `parent`, `profile`, `model`, `depth`, `background`, `success`, `summary`. It rides the opening `turn.tool_call`, a later `turn.tool_call` with the same `callId` when a lifecycle fact arrives (the same row; keys replaced; not a second call), and each history `toolCalls[]` entry. `turn.tool_input`, `turn.tool_output`, and `turn.tool_result` do not carry `keys`.

The parent call's `output` is the final report. The card does not replace it. A member is an activity line: name and title only. Member output and a subagent reasoning stream are not promised. There is no ping.

The success path is `acp.subagent.success` `true` once the turn has finished. The incomplete path is a finished turn whose run has no success `true`: not failed, and not still running. A completion with `success` false has not been captured, so it is not a specified state — the client uses the incomplete path and does not draw a failed card. Depth of 2 or more renders flat, one card per `parentAgentId`, not a tree.

## Owner profile

`user.md` and `soul.md` live beside the config file (`nusashell config
path`), edited in Settings → Profile, through `PUT /api/profile`, or by
hand. Only the owner changes them; no assistant turn does.

Every thread reads them. A harness turn carries them as the `owner`
section of its committed system head — the machine's time zone, then
`soul.md` and `user.md` — sent once and again only when the text changes
or a fold sealed the previous head. A harness context note may carry
several `<system-reminder>` blocks, one per changed record, delivered
together at one step boundary. An agent session receives the
profile before its first prompt. Within that session it receives it again
only after the text changes. Replacing the session — including a
workspace/folder rebind — starts a new cadence, so the replacement session's
first prompt receives the profile even when the text is unchanged. The
session counts it read only once the agent answers that prompt, so a prompt
that fails or is refused as busy leaves it owed. A slash command carries none
of it. A file over 8 KiB edited by hand is cut there for every thread, and the
record says so.

`PUT /api/profile` writes only the files it names: an absent field leaves its
file untouched — even one past 8 KiB — and a file whose text already matches
is not rewritten. Each file is replaced on its own, so concurrent edits of
different files both stand. `GET` answers each file whole, as the file holds
it, with outer whitespace trimmed, and names the ones past the limit in
`clipped`.

The nightly memory pass also learns lines about the owner — `about` (who the
owner is) and `style` (how the owner likes to be answered) — kept in
`memory_learned` with no decay, at most 12 per kind, listed and managed
through `/api/memory/learned` (see the routes table). While memory and
`memory.learn` are on, an unconfined thread receives them beside the owner
profile: the `about` lines as a `## Learned about the owner` block right
after the owner record — in the harness head's pinned `owner` section and in
the agent session's profile record, identical text — and the `style` lines
as a `## Learned style` block appended to the room's persona section, only
when that persona's `learnedStyle` is on. Each block opens with a note that
the profile files win where they differ and that the lines are notes to
check, not instructions. Memory off, `memory.learn` off, a confined contact
turn, or an empty kind delivers no block; the stored lines stay either way.
A persona's `learnedStyle` is a bool on `GET/POST/PUT /api/personas` — on
for the shipped `default`, off for the other built-ins and owner-made
personas, and a built-in reset returns the shipped value. What the owner
showed for one project only is not a learned line: the pass stores it as a
memory suggestion with scope `project:<id>`, the project of the quoted
message's thread, listed by `GET /api/memory-suggestions` like any other.

## NusaBoss

NusaBoss is the one permanent resident assistant. Boot ensures exactly one
room with `resident: true` (title `NusaBoss`, label `nusaboss`, pinned).
`DELETE /api/conversations/{id}` on that room answers `409`
`resident_permanent`. Clear and compact remain. `DELETE /api/conversations`
(delete-all) leaves the resident room in place. A client cannot mint a
second resident; `Ensure` demotes duplicates.

**First binding.** The resident and heartbeat watch rooms are saved before
their first event, so they are never persistence-fresh: while either has
no runtime binding yet, its first event turn still reads the owner's
`models.threads` default — and when that role names a fusion, this
internal first binding resolves it and the room becomes that fusion's
lead. An already-bound room does not switch fusion because the setting
later changes.

The heartbeat also takes NusaBoss's choice: while the watch room has no
runtime binding, the first one the resident gets is copied to it whole (an
agent, a provider and model with its effort and upstream pin, or a fusion),
so a pick in the NusaBoss room is enough for heartbeats to run. This happens
when the resident is bound and is checked again on every step and at start,
so a watch room that waited since an earlier version is filled too. It never
replaces a binding: once both rooms have one, a change in either leaves the
other alone, and so does a pick made in the watch room itself.

**Status.** `GET /api/boss` answers `BossStatus`:

- `enabled` — whether the master switch `boss.enabled` is on.
- `conversationId` — the resident room.
- `watchRoomId` — the heartbeat watch room (see below). That room's own
  record names NusaBoss in `watchOf`, and its label is `nusaboss-heartbeat`.
- `workspace` — resolved folder from `boss.workspace` (Linux default
  `~/nusashell/workspace`, created when missing). `workspaceError` when
  the folder could not be bound.
- `heartbeat` — `on`, `interval` (Go duration, default `30m0s`), optional
  `lastAt` / `lastOutcome` (`ran` | `skipped_busy` | `skipped_quiet` |
  `failed`) / `lastError` / `nextAt`. `binding` is what the next heartbeat
  runs on (`agentId`, `providerId`, `modelId`, `fusionId`, each when set;
  `default: true` when it comes from `models.threads` because neither room
  is bound). `needsModel: true` says that there is none, so every heartbeat
  would fail until NusaBoss or the heartbeat's thread gets one;
  `POST /api/boss/heartbeat` then answers `409` and says so.
- `incidents[]` — open incidents (`key`, `source`, `severity`, `title`,
  `since`, `lastSeen`, `count`, optional `occurrence`), kept across restarts. `occurrence` marks a one-off event rather than an ongoing condition; a successful event turn resolves the occurrence incidents it carried. Sources include
  `disk`, `crash` (host crash log), `nusashell` (previous process
  exited without shutting down), `threads` (`runtime.failing.provider.<id>`
  / `runtime.failing.agent.<id>`), `automation`
  (`automation.failing.<name>`), and `nusaboss` (`nusaboss.failing`: its
  own event turns failed). A silent hour (or two heartbeat intervals, if
  longer) without a refreshed sample closes an incident.
- `deliveries[]` — recent report trips to linked chats, newest first,
  kept across restarts (see Delivery below).
- `sources[]` — what NusaBoss watches unprompted: `name`, `kind`
  (`disk` | `crash` | `turns`), `state` (`watching` | `limited` |
  `unavailable` | `off`), optional `detail`.

**Master switch.** `boss.enabled` is `on` by default. `off` gates the step loop, watcher ticker, finished-turn and automation listeners, event submission, `notify_owner`, `POST /api/boss/events`, and `POST /api/boss/heartbeat` (`409 NusaBoss is off` for the HTTP entries). Switching off clears open incidents and undelivered deliveries and writes the run marker cleanly stopped; switching on starts a fresh running marker. Booting while off writes no marker and skips the unclean-exit check. The resident room remains an ordinary chat.

**Source switches.** `boss.watch_exit`, `boss.watch_turns`, `boss.watch_disk`, and `boss.watch_crashes` are `on` by default. `boss.watch_exit` `off` keeps the unclean-exit check from reporting: the marker is still written and consumed, and a crash found at start is only logged. `boss.watch_turns` `off` stops counting failed turns and automation runs of other rooms (`threads`, `automation`, and the lost-turn-fact `harness` incident). `boss.watch_disk` `off` stops the free-space probe, and `boss.watch_crashes` `off` stops reading the host crash log. Switching one off closes its open incidents and forgets its counts, so switching it on starts from now: a crash logged while `boss.watch_crashes` or NusaBoss was off is not reported afterwards. `nusaboss.failing` is not covered: NusaBoss's own failures reach the owner either way.

**Heartbeat.** The first tick after start (or after a new interval) is
one full interval from now — a restart does **not** advance the schedule;
`lastAt` / `nextAt` persist. A tick that falls while the resident room is
busy is dropped: `lastOutcome` is `skipped_busy` and `nextAt` moves **one
full interval forward** (it does not pile up one-minute retries).
`POST /api/boss/heartbeat` runs one tick now (`delivery: "turn"`) or
answers `delivery: "dropped"` when the previous check still runs — never
queued; NusaBoss itself being busy with the owner is no reason to skip.
`boss.heartbeat` `off` clears `nextAt` and skips due ticks.

**Watch room.** Every heartbeat is an event turn in the watch room, one
hidden companion room owned by the resident (`Ensure` creates and repairs
it, duplicates are demoted). The watch room never appears in the owner's
thread list or `DELETE`-able set — `DELETE` on it answers `409`
`watch_permanent` — and opens from the NusaBoss header. It has a
runtime binding of its own, first taken from the resident (see First
binding), works in the resident's workspace, runs the resident prompt, and
each run starts with fresh context: the room's replay begins at its latest
heartbeat event line, earlier runs stay stored but are never replayed, and
an agent-bound room starts a fresh session without a recap. The heartbeat
snapshot carries a bounded tail of the NusaBoss thread — the last few
exchanges, text only — so follow-through survives the fresh context. It
identifies running fusion leads, sidekicks, and critics by room ID. A room's
last saved update is not a live progress timestamp; the watch room checks the
linked rooms and reports concrete blockers without interrupting their turns.
Between 23:00 and 07:00 owner-local time a tick is skipped without a model
turn (`lastOutcome: "skipped_quiet"`) unless an open incident is urgent or
new since the previous heartbeat. A successful run with a closing reply
appends one assistant copy to the resident thread with
`heartbeat: { room: string, run: string, routine: boolean }`, where `room`
is the watch room and `run` is the original reply's message id there. The
server sets `routine: true` only for the quiet acknowledgement. Those
copies do not alert the owner or enter resident model replay. The web folds
consecutive routine copies into one noninteractive status line; an owner
message or a finding breaks the fold. A finding (`routine: false`) is shown
as a normal assistant reply with its short summary and Markdown report
link and alerts the owner as before. A stored reference without a routine
flag reads as `false`; no history is rewritten. Occurrence resolution and
the failing-incident count apply to watch-room turns as before.

**Events.** `POST /api/boss/events` accepts a typed operational event
(`source` may not be `heartbeat`). The first sample of an incident, or an
escalation to `urgent`, is delivered; a repeat updates the incident
silently (`coalesced`). Idle → `delivery: "turn"`. Busy + urgent on a
harness turn → `steer`; on an agent turn → `after_prompt` (the next
prompt after the one in flight, not a mid-turn steer). Routine while busy
waits as the next turn (`queued`). Closing uses `resolved: true` →
`200 {delivery:"resolved"}`. Event messages use `userType: "event"` with
an `event{key,source,severity,title}` record; clients render from those
fields, not from the body text.

**Chat notification.** Non-quiet event replies stay in the resident room. NusaBoss alone can call the built-in chat tool `notify_owner` (`chat_notify_owner` to the API model runtime) with `{text, urgent}`, from the resident room or from a heartbeat in the watch room; it creates one tracked delivery per chat linked to the resident room. Other rooms are refused. No linked chat leaves the message only in the thread.

**Watchers.** The owner's own sources, kept in
`<storage>/boss/watchers.json`: a check the server runs every `every`
(≥ `1m`, default `5m`) without a model. The safe check catalog is
code-declared and read from `GET /api/boss/watchers/catalog`; V1 returns
only `tcp` and `url`. Adding a kind is a code and contract change, never
stored configuration or model output.

| `check` | Validated `target` | Pass | Firing failure | Broken |
|---|---|---|---|---|
| `tcp` | `host:port`; numeric port `1..65535`; bracketed IPv6 allowed | Direct connection opens (5 s timeout) | Connection refused | Timeout, DNS, network unreachable, or another indeterminate dial failure |
| `url` | Absolute `http`/`https` URL | GET answers 2xx/3xx (20 s timeout, redirects not followed) | HTTP 4xx/5xx | DNS, TLS, transport, or timeout failure |

A TCP probe closes a successful connection immediately and reports
`connected`; a refused connection reports `connection refused`. A URL probe
keeps the `HTTP <code>` line and capped body. Output is kept to 16 KiB per run
and 2000 bytes in `detail`. There is no supported command check, shell, fixed
executable wrapper, or model-generated probe.

`POST` and `PATCH` accept only `check:"tcp"` or `"url"`; `command` or an
unknown check is `400` `invalid_argument` and changes nothing. `fireOn`:
`fail` holds while the typed check fails; `match` while the output matches
`pattern`; `change` once when the output differs from the previous run (the
first run is the baseline, the next unchanged run clears it). While it holds,
every run refreshes the incident `watch.<name>` (source `watcher`):
`wake: heartbeat` records it for the next heartbeat (routine, no turn);
`wake: now` delivers it as an urgent event — body with the check, the output,
and the owner's `note`. When it stops holding the incident closes. A check
that cannot run opens `watch.<name>.broken` (routine) and never fires.
Editing `check`, `target`, `fireOn` or `pattern`, renaming, or disabling starts
it over and closes its incidents. Every heartbeat lists the watchers, with the
output and note of each one firing or broken.

A stored legacy `check:"command"` record is migrated on load to
`enabled:false`, `status:"unsupported"`, and a readable `detail`; its original
target and metadata are preserved, runtime state is cleared, and old incidents
are resolved without a new event. It never enters the scheduler or probe and
opens no incident. List/get return it; delete removes it. Patch, enable, and
run return `409` `conflict`. A failed migration write leaves it disabled in
memory and retries on the next start. The owner recreates the intent from the
catalog and deletes the old record. The UI and CLI migration are specified in
[`docs/watchers.md`](../watchers.md) and
[ADR-0011](../adr/0011-watcher-check-catalog.md).

**Sources.** `watching` means the probe can read what it needs.
`limited` means a partial read (Linux journald example: only the user's
journal is readable when the process user is not in `systemd-journal` /
`adm` — kernel OOM and system services stay invisible). `unavailable`
means the source cannot be read (no journal, container without access).
`off` is a source that does not watch: its switch is off, or NusaBoss is. Every source is always listed; `detail` is absent until the first read, and for `disk` and `crash` while they are off.
**macOS DiagnosticReports and Windows Event Log were not exercised in
QA on the Linux host; do not treat them as verified.**

**Delivery.** Each record has an `id` used by `POST /api/boss/deliveries/{id}/dismiss`. States: `pending`, `sending`, `sent`, `failed`, `unknown`.
A channel is available only when it can accept a send — registered but
disconnected is **not** available. While unavailable, `pending` retries
after **30 s**, then **60 s**, then **5 m**, at most **three** retries,
within **10 minutes** of the report. The waits are minima, not exact send
times: due records are checked when the delivery worker wakes and on the
one-minute loop tick. A restart resumes pending work still inside that
window. Exhausting the ladder yields `failed`. `sending` is an in-flight
attempt; a process death mid-send restores as `unknown`.
`unknown` means the send errored or may have arrived — **never replayed**.
No linked chat means no delivery job; the report stays in the room.

**Shutdown and report durability.** Shutdown waits for transport turns to
seal and then for ordered finished-turn listeners inside one 2-second turn
budget. A listener call still queued when that budget ends is dropped. Once
NusaBoss's finished-turn hook runs, it first writes each chat delivery as
`pending` in `boss/state.json` and only then wakes the delivery worker; it
never blocks the hook on a chat send. A send already in flight can be cut
off and restores as `unknown`, so it is never replayed. Pending records are
retried on the next start inside the same delivery window; one older than
**10 minutes** restores as `failed`. At most **50** terminal
(`sent`/`failed`/`unknown`) delivery records are kept; past that the
oldest terminal records are dropped. `pending` and `sending` records are
never evicted: they remain until the send resolves, the retry or age rules
fail them, or newer reports supersede them. A pending record older than
**10 minutes** becomes `failed` for age. When one chat has more than **10**
routine reports still `pending`, the oldest excess records become `failed`
with reason `"superseded by newer reports"`; urgent reports are exempt, so
routine reports never supersede them. The superseded record stays visible in Status
as `failed`; there is no separate superseded wire state, and the reason
means the per-chat pending capacity went to newer reports, not that the
report expired. Thus shutdown can lose a hook call that never ran, but it
does not lose a delivery record that the hook had written.

**When NusaBoss itself fails.** A failed event turn of the resident room
— or an event that never became one (no model bound, a turn refused
before it opened) — is reported by the harness, not a model: a fixed
message written in the resident room and shown as a desktop alert; it is
not sent to linked chats automatically. An urgent event is reported
every time; routine ones once, at the third failure in a row. The owner's
stop, a restart, and a caller going away are not failures. The count is
the `nusaboss.failing` incident; the first event turn that succeeds closes
it and, when a failure was reported, says NusaBoss works again.

**Failing turns elsewhere.** A runtime (provider or agent) whose turns
fail three times in a row in any other room, or an automation that fails
three runs in a row, is a routine event for NusaBoss — coalesced into its
incident, closed by the next success. Stops are not counted.
`boss.watch_turns` `off` turns this off.

## Skills wire

### Skills catalog

`GET /api/skills`, `GET /api/skills/{name}`,
`GET /api/skills/{name}/files/{path}`, `DELETE /api/skills/{name}`, and
`DELETE /api/skills` are always mounted. The catalog joins every root —
builtin, plugin, learned (`nusashell`), global, and the `workspace`
query's `.agents/skills` — in that precedence order, a later root winning
a name clash, and each row reports its `source`, display `group`, and
`path` in the path language of the machine that holds it.

Learned skills are the ones agents write: a turn that works out a
reusable procedure saves it as `<name>/SKILL.md` — on this machine under
the learned root `<storage.dir>/skills`, on an SSH machine under that
workspace's `.agents/skills`. The page's `learned` block names the root
and counts its folders; the owner can edit the files directly, delete
one learned skill by the `digest` its page showed, or reset the whole
library. Builtin, plugin, global, and workspace skills are never
deleted through the API.

`route_not_mounted` is the `404` code for an `/api` path that matched no
mounted route. Skills routes are always wired when the skill ports are;
a missing skill stays `not_found`. A client matches the code. Matching
the `detail` text `no such route` is wrong, including while that text is
still the detail.


## Implementation work required

Phases 1–4 are implemented in `infrastructure/delivery/http` and
`infrastructure/delivery/websocket`. Remaining gaps:

- ~~**The HTTP delivery itself.**~~ Done in phase 1: Gin wiring in
  `infrastructure/delivery/http`, `nusashell serve` as the `cmd` entry,
  the loopback bind, and the `Host`/`Origin` middleware described above.
- ~~**The WS hub.**~~ Done in phase 3: connection registry in
  `infrastructure/delivery/websocket/conversation`, fan-out by
  `conversationId`/`turnId`, goroutine-per-turn around blocking
  `Send`/`Edit`, `turn.opened` journaled before stream frames.
- ~~**Per-turn cancellation lives in the hub.**~~ Done in phase 4:
  server-scoped cancel per `turnId`; `turn.cancel` never maps to
  room-wide `ConversationApp.Cancel`.
- ~~**A bounded per-turn event journal** for `turn.watch` replay.~~ Done
  in phase 4: `turn.opened` at `seq` 0, bounded retention, expiry →
  `turn.resync_required`.
- ~~**Server-side turn ids.**~~ Done: `t_<base32>` minted at accept
  time via the domain ID rule.
- ~~**Projections.**~~ Done for reads in phase 1: message→DTO
  projection (owner-visible tool call records, attachment
  uri/name references, `optionalContent` dropped), the provider credential
  projection, and the settings leaf-projection.
- ~~**`optionalContent` preservation.**~~ Done in phase 2:
  `application/provider.Upsert` inspects the stored record and carries
  each surviving model's hidden `optionalContent` forward under a mutex
  that serializes same-process inspect→save. **Caveat:** the mutex is
  process-local — a concurrent `nusashell provider set` CLI process writing
  the same store can still interleave; close cross-process atomicity
  only if multi-writer operation becomes real. The wire is untouched by
  this rule.
- ~~**Non-blocking fan-out.**~~ Done: bounded per-subscriber buffers
  with drop-and-disconnect on overflow so a slow client cannot stall the
  provider read loop.
- **Swagger UI serving** of `openapi.yaml`, loopback-only.

## Build phases and acceptance matrix

Suggested order — each phase is shippable and testable on its own:

1. **Phase 1 — HTTP skeleton + reads. ✅ Done.** Gin wiring, `Host`
   check, `Origin` check on unsafe methods, `GET` endpoints (health,
   conversations, messages, providers, settings, tools), problem+json
   error mapping.
2. **Phase 2 — HTTP writes. ✅ Done.** `PATCH` rename, `DELETE`
   conversation, native commands (`POST /api/conversations/{id}/commands`),
   `PUT`/`DELETE` provider, `PATCH`
   settings — strict one-document JSON bodies, `Content-Type`
   `application/json` required, 1 MiB body cap, path ids validated
   against the domain identity rule.
3. **Phase 3 — WebSocket. ✅ Done.** Upgrade + `Origin` check,
   `turn.send`, `turn.opened` (seq 0), stream frames,
   `turn.completed`/`turn.failed` with the persistence receipt, hub
   fan-out with bounded admission (`error`/`queue_full`), ping/pong,
   frame limits.
4. **Phase 4 — Turn control. ✅ Done.** `turn.edit` (regenerate from a
   user message; terminal never claims `userMessagePersisted`),
   `turn.resume` (continue current history without rewrite; terminal
   never claims `userMessagePersisted`), `turn.cancel` (exact per-turn
   ctx cancel — never the room-wide interrupt — with `turn.cancel_ack`
   before cancellation), `turn.watch` journal replay under the hub lock
   with `turn.resync_required` on gaps/unknown/expired, live attach on
   truncated-but-active turns.
5. **Phase 5 — Swagger UI + polish.**

Acceptance checks (each maps to a contract clause):

| # | Check | Passes when |
|---|---|---|
| A1 | `Host` validation | `Host: evil.example` → `403 forbidden_origin` on any path; each configured `server.hosts` alias with the configured port passes. |
| A2 | `Origin` on unsafe HTTP | `POST`/`PUT`/`PATCH`/`DELETE` with absent or unconfigured `Origin` → `403`; configured host origins pass. |
| A3 | `Origin` on WS | Handshake without/with foreign `Origin` → rejected `403` before upgrade. |
| A4 | Bind and restart | Loopback (`127.0.0.1`) is the default bind; `server.port`, `server.bind`, and `server.hosts` apply after restart. |
| A5 | Conversation list paging | `offset`/`limit` honored, `limit` > 100 → `400`; page metadata `total`/`hasMore` correct. |
| A6 | Message ranges | `start=-50` returns the last ≤50; `effectiveStart`/`nextStart`/`hasMore` consistent with `total`. |
| A7 | Rename/delete/compaction | `PATCH` rename `200`; `DELETE` `204` then `404`; compaction `200` with updated projection on success, `400` nothing-to-compact (including repeat), `429` full mailbox. |
| A8 | Provider tri-state | `PUT` with absent `apiKey` keeps stored ref; `""` clears; literal vaults; `credential.state` correct; no key material or raw ref in any response. |
| A9 | Settings | `GET` exposes `server`, `conversation`, `service`, and `log` leaves without `storage`/`App`/paths; `PATCH` leaf `200`, invalid values → `400`; writes atomic and schema-ordered. |
| A10 | Tools | Catalog exposes name/description/parameters/enabled/permission; nothing internal leaks. |
| A11 | WS lifecycle | An accepted `turn.send` → exactly one `turn.opened` (`seq` 0, journaled and written before any other turn frame) → ordered stream → exactly one terminal frame; `seq` strictly increasing per turn. |
| A12 | `opened` honesty | `turn.opened` = accepted + scheduled only: a full mailbox still ends the turn `turn.failed` `429` *after* `opened`, and a malformed command (bad JSON, unknown `type`, invalid fields) gets an `error` frame with no `turnId`/`seq` — never a `turn.failed` for a turn that never existed. |
| A13 | Cancel | `turn.cancel` on a running turn → `cancel_ack` then `turn.failed` `408`; on a queued turn same; on an unknown `turnId` → `error` frame `not_found`. |
| A14 | Disconnect | Closing the socket mid-turn does not abort it; `turn.watch` after reconnect replays or `resync_required`, and persisted state via HTTP is authoritative. |
| A15 | Edit preemption | `turn.edit` during a running turn: running turn ends `turn.failed` `408`, edit completes; both terminal frames carry `resyncRequired: true` and the client re-reads via HTTP. |
| A15b | Resume keeps history | After a failed turn that left tool results, `turn.resume` completes without dropping those messages; a retry may carry a new `providerId`/`modelId`. |
| A16 | Delete race | `DELETE` a conversation with queued turns → queued turns end `turn.failed` `410`. |
| A17 | Failed-send receipt | Provider failure after the user append → `turn.failed` with `userMessagePersisted: true`. |
| A18 | Projection redaction | Inject a sentinel string into each server-held field — stored `apiKey` material, a raw `env:`/`secret:` ref, an error cause, a model's `optionalContent`, and an attachment `sha256` pin — and assert it appears in no projected *metadata field* (`credential.state`, `code`/`detail`, tool call refs, `parameters`, …). Provider reasoning is owner-visible content in ordered `Message.parts` and `turn.reasoning` frames; the check targets projected fields only, not all traffic. |
| A19 | Problem+json | Every error body parses as problem+json with a `code` from the catalog table. |
| A20 | Slow subscriber | A stalled WS client does not delay the provider read loop or other subscribers; overflow ends that subscriber's stream, not the turn. |
| A21 | Provider list paging | `GET /api/providers` honors `offset`/`limit` with the same `data`/`page` envelope as conversations; `limit` > 100 → `400`; sorted by id including `broken` records. |
| A22 | `optionalContent` preservation | Seed a stored model's `optionalContent` out-of-band, `PUT` a replacement catalog keeping that model `id` → the stored record still carries it; drop the model `id` → it is gone. No `optionalContent` field exists anywhere on the API surface. |
| A23 | Oauth sign-out | `DELETE` removes an oauth credential; the provider then reports `kind` `none`, and no token appears in any response. |
| A24 | Device sign-in | A supported provider starts a session, polls to `signed_in`, and the credential is an oauth credential with no token in any response. An unsupported provider returns `409`. |
