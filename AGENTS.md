# AGENTS.md - NusaShell

## Architecture and ownership

Before changing behavior, identify the rule's owner and inspect that layer's
`AGENTS.md`. The package's location does not make a new rule appropriate there.

- `infrastructure/domain`: provider-independent state, invariants, and
  decisions about what a Conversation, Provider, Message, Model, or ToolCall
  means. A rule that should hold for every caller belongs here.
- `application`: use cases and their sequencing: select a provider, run a turn,
  compact, execute a permitted tool, coordinate persistence and events.
  It may enforce domain decisions, but must not invent a second definition
  of them.
- `infrastructure/repository`: storage format, hydration, atomic writes,
  projections, and other persistence mechanics.
- `infrastructure/service`: provider protocol translation, network/process
  I/O, and tool execution. Storage I/O goes through repository ports.
- `infrastructure/delivery`: transport boundaries — HTTP, the conversation
  WebSocket hub, the MCP tool servers, admin CLI. Parse, call the
  application, render; no policy.
- `infrastructure/config`, `infrastructure/worker`, `infrastructure/prompt`,
  `infrastructure/error`, `infrastructure/redact`, `infrastructure/system`,
  `cmd`: supporting mechanisms and composition, not homes for conversation
  or provider policy.
- `web/`: the embedded browser client. It renders what the server's
  contract says (`docs/api/`); it never infers a state the server did not
  send. See `web/AGENTS.md`.
- `migration/`: the application database's SQL schema, applied in order by
  `infrastructure/repository/store`.

Accepted design decisions live in `docs/adr/`. An ADR whose status says it
is in force binds the code it names; read it before changing that
behavior, and when the code and the ADR disagree, report the drift instead
of silently following either.

When a change spans layers, put each decision at its owner and update its
callers. If ownership is unclear, trace the behavior from use case through
domain port to adapter before editing. Do not place a rule in an outer layer
merely because that is where the current call site happens to be.

## Adding an agent kind

A new workflow fills in an existing policy. It does not bring a mechanism of
its own for listing, prompts, tools, memory, or delivery. First decide what
it is:

| It is | When | Add it to |
|---|---|---|
| A room role | It needs a thread that exists for one job, such as NusaBoss, its heartbeat, or a fusion's sidekick | `enum.RoomRole` and `valueobject.RoomMarks`. Every policy is a method there |
| A turn origin | Something other than the owner starts a turn in a room that already exists, such as a chat channel, an automation, or a system event | `enum.TurnOriginKind` and its predicates |
| A one-shot text task | One model call with no thread, such as a title, a commit message, or a prompt rewrite | A value of `enum.TextTask` (its purpose, prompt, and time limit), run through `ConversationApp.RunText`, with its prompt in `infrastructure/prompt` and its purpose in a numbered `migration/`. A direct `OneShot` or `GenerateText` call fails a source test |

Which program runs the turn (`enum.Runtime`), leading a fusion, and the
sandbox mark are not roles. A room has one role at most, and
`Conversation.ClaimMarks` refuses a second.

Outside the domain and the conversation store, ask the role or the marks for
the decision. Never read a raw mark such as `Marks.SidekickOf` to decide
something: a source test fails on it. When no method answers your question,
add one in the domain.

## Method boundaries

Keep a coherent single-use flow in its calling method, even when the method
is long. Length alone is not a reason to extract a helper. A helper called
once that is not an injected dependency should normally stay inline,
especially if it passes much of the caller's state through parameters or
forces the reader to jump files to follow one flow.

Extract only when the new boundary has an independent reason: a reused
operation, an interface/DI seam, a separately testable algorithm or
invariant, or a named phase whose isolation materially clarifies the flow.
Do not create a helper solely to make a method shorter. Before extracting,
state the reason in the change description; if there is none, keep it inline.

## UI/UX Feedback

- Treat user feedback such as "bad experience" or "bad UI" as a request to overhaul or restyle the affected screen or flow as a whole—not just fix the specific UI issue they mentioned. Address the broader experience while keeping the redesign within the affected scope.

## Breaking Changes Policy

This project does not maintain backward compatibility with previous implementations.
- Treat the current codebase, schema, API, and behavior as the single source of truth.
- When refactoring, prefer a clean breaking change over compatibility layers, adapters, shims, fallbacks, migrations, or deprecated APIs.
- Do not preserve old behavior solely for compatibility with previous versions or implementations.
- Do not introduce versioned APIs, schemas, formats, or code paths such as v1, v2, legacy, or for compatibility unless explicitly required by the current design.
- Do not add compatibility code for historical data, old schemas, old APIs, or previous implementations.
- When a design change makes existing callers, data, or interfaces incompatible, update the affected code and tests to the new design instead of supporting both versions.
- Remove obsolete code rather than keeping it as a fallback or compatibility path.
- Prefer one clean implementation over multiple code paths supporting old and new behavior simultaneously.
- Tests should validate the current intended behavior, not preserve historical behavior that is no longer part of the design.

## Refactoring Principle

When changing an existing implementation:
> Break old contracts when necessary. Update consumers to the new contract. Do not preserve the old contract for compatibility.

Unless explicitly instructed otherwise, assume that backward compatibility is not a requirement.

### Released data is migrated, not dropped

NusaShell has real installs. The policy above is about code — no shims, no
dual paths — not about the owner's data. When a change breaks the shape of
data that a **released** version wrote (a tagged schema, a `channel_settings`
document, a file format), the same change ships a migration that carries
that data forward into the new shape. Data in `nusashell.db` migrates by a
numbered SQL file in `migration/` — a stored JSON document is rewritten there
too, with SQLite's `json_each` / `json_extract` / `json_set`. Data stored as
files outside the database (conversation `meta.json` and `.jsonl` records)
migrates by a numbered file step in Go, recorded in the ledger table that a
`migration/` SQL file creates, run once at `serve` startup after the storage
lease is held and before any request is served: back up each file, write it
atomically, and keep the step idempotent so a crash resumes on the next boot.
Never convert old shapes in Go code at load (on the read path). The migration must
exist before the next version bump, and the CHANGELOG names it. A breaking
change to something that only exists in `[Unreleased]` needs no migration.
To tell which is which, check `git tag` and whether the old shape is in the
last tag.

For bugs and other issues, identify the root cause before choosing a fix. If
the cause is a flawed design, contract, or ownership boundary, prefer a clean
breaking refactor and update its consumers over adding a patch that merely
hides the symptom. If the design is sound and the issue is genuinely missing
handling (for example, an unhandled error), add the necessary targeted handling
without forcing a broader refactor.

## Prompt cache is a hard rule

Every provider caches by prefix: one changed byte makes everything after it
full price, on every step, in every room. A request must therefore begin with
exactly what the previous request of that conversation sent. The same rule is
in `assets/skills/ai-provider-integration/SKILL.md` for the apps we help build.

- **History only grows.** Append; never edit, reorder, trim, or re-render a
  message, tool result, image, or reasoning block that was already sent.
  Something new to say about old content is a new message at the end.
- **The front is frozen while the server runs.** The system prompt and the
  tools list are committed once per conversation and serialized the same way
  every time. A change reaches the model as an appended reminder. Nothing that
  varies (time, ids, counters, map order) goes in front. Neither is stored: the
  first turn after a start builds them again, so a new version's rules apply at
  once, and the same bytes come out when nothing changed (ADR-0032).
- **What history points at must not move.** Anything replayed from disk is the
  conversation's own copy (`ToolOutput.Keep`, `ToolOutput.KeepRead`).
- **A side request reuses the parent's prefix.** Compaction and keep-alive send
  the same prompt, tools, and messages, with their instruction appended as a
  user message.
- **Only a fold or a start may break the prefix, and it breaks it once.**
  Whatever has to change (a new head, stripped reasoning) changes there. A limit
  that forces old content out drops it in large steps, never one item per
  request.
- **Ask for the cache where the wire makes it opt-in.** On such a wire it is
  on by default, not a setting the owner has to find.

A change that touches what a request carries runs
`TestEveryWireKeepsTheSentPrefix` (`infrastructure/service/core/text`) and
extends it when it adds a new kind of content. A deliberate exception is
written down with its cost before it is merged; saving a few tokens per request
is not a reason.

## Board tickets in this project

A ticket is the work agreement another room executes cold, so it carries the
impact, not only the surface. Every feature or bug ticket names both of these
before it is worked:

- **Blast radius** — what the change makes stale: every consumer that reads the
  field, type, port, or record it touches (symbol or path); the `docs/api`
  contract and OpenAPI, `docs/cli-guide.md`, the tutorial, and the shipped skill
  under `assets/skills/` that must change in the same commit; whether a released
  version wrote the data whose shape changes, and therefore whether a numbered
  `migration/` entry is owed; and the runtime paths whose behavior differs
  afterwards.
- **Done means** — the whole set the ticket owes: code, focused tests, `docs/api`
  + OpenAPI, the CLI or user guide, the shipped skill, one CHANGELOG bullet, a
  migration when released data changes shape, and the end-to-end evidence. A
  surface left unmentioned is a surface nobody completes.

A change to a shared contract — a config type, a port, a schema, how a capability
reaches a model — records its design decision on the ticket (options,
recommendation, decision, reason) before implementation. An implementer who finds
the design wrong comments and stops rather than improvising a second contract.

`done` belongs to the reviewer: a bug or feature moves to `review` with its
evidence, and the reviewer runs the checks itself before closing it or sending it
back with every finding in one comment. A ticket with no reviewer — no behavior,
or closed directly by the owner — says so.

## Git

Do not commit, amend, push, tag, or cut a release. Leave the change in the
working tree and report it instead. The owner commits when the batch is clean;
a release follows only once every finding in that batch is closed or deferred
with a written reason.

The tree is shared: never run `git checkout`, `git restore`, `git stash`, or
`git reset` — another room's uncommitted work lives in the same tree, and
those commands delete it.

## Artifacts

A build output, dump, recording, coverage file, or any other generated file is
**never created inside the tree**. The only place for one is `bin/` (ignored
once, for every `cmd`) or outside the repository — `/tmp`, a data directory,
`web/test-results/`. Build with an explicit output path:
`go build -o bin/<name> ./cmd/<name>`. Bare `go build ./cmd/<name>` drops the
binary at the repo root and is a defect even when nothing commits it.

Never solve an artifact with a new `.gitignore` line. A rule per file is a list
that grows with every `cmd`, and a listed artifact is an ignored one — which is
how a 7.2 MB `fake-acp-agent` binary was committed and left to history
rewriting. The tree stays clean by never putting the file there, not by
teaching git to look away.

`make artifacts` enforces it: it fails when any tracked or untracked-unignored
file in the tree is a binary, and it runs as part of `make check`.


