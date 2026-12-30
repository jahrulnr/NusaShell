# AGENTS.md — infrastructure/domain

Provider-agnostic LLM domain layer. **Thin and pure**: business rules and
normalized state only — no I/O, no wire formats, no provider vocabulary in
field names.

## Rule ownership

Put a provider-independent invariant on the aggregate, entity, value object,
or domain service that owns the state. Callers must use that decision rather
than reimplementing it in application jobs, repositories, or adapters. For
example, `Conversation.RewriteFrom` decides whether a message may be edited;
`ToolSchema.CallableByAgent` decides permission; `Usage.Add` defines
accounting. Keep ordering, retries, persistence, and event delivery in the
application layer; keep transport and storage constraints in their adapters.
Do not move a rule into domain merely because several lines mention it: it
must describe the model regardless of use case or provider.

Keep a coherent invariant in its owning method. Do not split it into
single-call helpers just to shorten a method; extract only for reuse, a
distinct invariant, or a meaningful interface boundary.

## Layout

The table names what each package is for, not every type in it — the
package listing is the inventory. A new type goes where its role matches;
if no row fits, the type is probably not domain.

| Package | Role | Representative members |
|---|---|---|
| `aggregate/` | Consistency boundaries: one root per stored record whose invariants must hold together | `Conversation` (dialogue **and** the room's binding/configuration — provider/model/agent, persona, fusion, project, workspace/environment, outcome records), `Provider`, `Agent`, `Project`, `Ticket`, `Automation`, `Watcher`, `Persona`, `Fusion`, `Plugin`, `MCPServer`, `Memory` |
| `entity/` | Identity-bearing parts owned by an aggregate | `Message` (+ `MessagePart`), `ToolCall`, `Model`, ticket comment/file/activity, `AutomationRun` |
| `valueobject/` | Immutable facts compared by value | `Usage`, `Pricing`, `ToolSchema`, `Attachment`, `TurnOrigin`, `TurnFact`, `TurnFailure`, `TurnInterruption`, `Schedule`, `SystemEvent`, `RoomLabel`, `RoomMarks`, `UserInput`, relay/handoff/event payloads |
| `enum/` | Closed string sets with `String()`; `Parse*()` only where the set is read from input | `Runtime`, `RoomRole`, `Role`, `LLMUserType`, `FinishReason`, `TurnOriginKind`, `InterruptCause`, `AutoContinue`, `TurnFactResolution` |
| `event/` | `TurnEvent` + `TurnEventHandler` — the per-turn streaming contract between runtimes and subscribers, one payload per kind | — |
| `repository/` | Storage **ports** only. Consumers declare the narrow interface they use; these are the shared contracts and secret-key namespaces | `Conversation`, `Provider`, `SecretStore`, `Logger`, `Board`, `Skills`, `Memories`, … |
| `service/` | External-capability **ports**: model services, agent runtime, tools, channels, browser, terminal | `TextModelService` (one `Send` attempt — fallback/routing is application work), `AgentRuntime`, `Tool`, `Channel` |
| `migration/` | Migration semantics and ports (surfaces, records, ledger, verification) for importing another installation — no I/O, no file format | `SurfaceID`, `RunState`, `Receipt`, `IDMap` |

## Hard rules

1. **No I/O in domain.** File reads, HTTP, stat — all adapter work.
2. **Strict aggregate references.** `Conversation` holds `providerId`/`modelID`
   strings, never embedded `Provider`/`Model`. Resolve via the `Provider`
   repository — keeps credentials out of conversation records.
3. **Provider artifacts go to `optionalContent`.** Adapter-namespaced keys
   (`gemini.thought_signature`, `deepseek.reasoning_content`). Never add a
   dedicated field for one provider's replay artifact; domain never
   interprets values.
4. **`Usage.inputTokens` is UNCACHED input.** Disjoint counters → `NewUsage`;
   inclusive total + cached subset → `NewUsageFromTotal`. Never map an
   inclusive total into `inputTokens` — it double-counts.
5. **Tool outputs are untrusted evidence.** `SetOutput` stores raw text and
   fixed latency; `NeedTruncate` and the head/tail/middle getters own the
   context budget. `OutputWithUntrustedTag` adds a bounded evidence envelope
   only for provider replay. Hydration restores raw output and latency via
   `SetStoredOutput`. Tool-produced media ride as `outputAttachments` — stored
   references resolved at send time, gated per-request by the bound
   model's `AcceptsInput` (non-support degrades to a text placeholder).
6. **Unset ≠ zero.** Generation params are `*T`; `enum.Effort` uses
   `IsUnset()` — absent means "don't send", not 0.
7. **Fail-closed vs fail-open is deliberate.** `ToolSchema.CallableBy*`
   fails closed; `Model.Accepts*` fails open (provider validates).
   `Model.ServesChat` is strict on every declaration (type must be text,
   declared modality lists must include text) and open only when the
   catalog declared nothing.
8. **Secrets are references, never plaintext.** Persisted values are
   `"env:NAME"` or `"secret:<key>"`, resolved via `SecretStore` at load.
9. **One error contract, mapped at the edge.** A domain rule reports failure
   as a plain sentinel error with a stable identity, so callers decide with
   `errors.Is` and no aggregate, entity, value object, or domain service
   imports the transport error type. Mapping to `apperror` — public `Message`,
   internal `Cause`, routing `StatusCode` (413 = context overflow → compact,
   429 = rate-limited → fallback, 401/403 = dead credential) — belongs to the
   boundary that speaks a protocol: the HTTP/MCP delivery layer, or an adapter
   translating its own failure for its port. Never the rule that decided the
   failure — a domain that returns `apperror` has acquired an HTTP vocabulary
   it must not have.
10. **Diagnostics via `Logger`** — verbose JSONL sink; entries are scrubbed
    by `infrastructure/redact` before write.
11. **Execution environment is a room binding.** `Conversation.Environment()`
    identifies the workspace/command driver selected for this room. The
    application resolves the registered driver per turn; an unavailable
    environment must never silently fall back to local.
12. **A turn's outcome is a record, not a message.** `Fail(TurnFailure)` and
    `Interrupt(TurnInterruption)` store the outcome beside the terminal word;
    neither appends an assistant line, and each clears the other. What the
    outcome means is decided here once — `AnsweredSinceInput` (did the turn
    write text before failing), `ContinueEligibility` (may the harness
    continue an interrupted turn by itself, ADR-0005) — and callers read the
    verdict instead of re-deriving it from message position.
13. **Provenance decides who wrote a user line.** `LLMUserType` separates
    owner input (`""`/`origin`) from relay, event, system, compaction and
    `harness` lines. Owner-only predicates (editable, title source, memory
    consolidation) ask `OwnerInput()`, never "not system", so a new
    provenance is excluded by construction.
14. **The aggregate has one writer per turn** (ADR-0008). Domain methods are
    not safe for concurrent use and take no locks; callers on other
    goroutines pass values to the turn's owner, never the aggregate.
15. **What a room is for is derived, never stored twice.** `RoomMarks` holds
    the stored links and marks, and `RoomMarks.Role` is the only derivation.
    A policy is a method on `RoomRole`, or on `RoomMarks` when the sandbox
    mark changes the answer. A stored record that carries two roles opens as
    the most confined one.

## Conventions

- Style lives on `Provider` as the default — one model id may be spoken
  through multiple paradigms depending on the provider, and `Model.style` may pin
  an override (`WireStyle` owns the resolution).
- Hydration = `New*` + setters (`SetCallAt`, `SetStoredOutput`, …). No
  reconstitute constructors.
- Two read paths by consumer: `Load` = live context (what the model sees);
  `Info`/`List`/`LoadAt` = projections and ranged history for UIs.
- Compaction seals history into numbered segments; never split a
  tool-call/result pair at the boundary.
- Editing is `RewriteFrom`: user messages only, content patched and every
  message after it dropped (the caller regenerates the turn). A target in
  a sealed segment repromotes that era — earlier segments merge back into
  the live tail, later segments and stale summaries are discarded.
- Stored attachments are references (`file://`, `https://`) — `data:` URIs
  are wire-time, adapters materialize at send. Existence is checked at
  resolve time, never in domain. An attachment may carry a `sha256`
  content pin recorded by its producer; adapters verify resolved bytes
  against it and degrade on mismatch — pins bind local references only.
- `EstimatedTokens` is a budgeting heuristic; `NeedCompaction(budget)` takes
  the budget as an argument — model switches must apply immediately.
- Slice/map getters share internals by design — no defensive copies; re-
  fetch `Conversation.Last()` after `Append`.
- English for code, comments, and docs.

## Verify

```sh
make check
```

Media fixtures live in `test/media/` — pinned by `TestMediaFixtures`.
