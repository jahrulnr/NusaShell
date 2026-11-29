# ADR-0008: Concurrency of the Conversation aggregate

## Status

**Revision 3 — 2026-11-29 — this is the revision in force.** Revision 1 was the
original decision, revision 2 the session-lifecycle and test-tripwire revision,
revision 3 the four test-spec corrections. The blocks below are history.

Proposed — 2026-11-29. Decision for B-148, issued by the SA room against base
`de6b5aa` (working tree dirty). Not implemented. It binds the BE room that
implements B-148; it decides nothing about B-151, changes no wire surface, and
adds no endpoint. B-148 is **not** closed as "no change needed": the path is
reachable, and the change it asks for is confined to `application/job`, one
removed mutation in the runtime, and one guard in the domain.

**Revision 2** — after @lynx's review: the session lifecycle is modelled
explicitly (High 1) — which moves the invalidation from the runtime to the
owner and adds a domain guard — the tripwire moved to the package that owns the
regression (High 2), replay is required on every `Prompt` return including the
rate-limit retry, the race test is stated as statistical rather than
deterministic, and two overclaims are corrected.

## Context

### The aggregate

`aggregate.Conversation` (`infrastructure/domain/aggregate/conversation.go:26`)
is 424 bytes — 53 machine words — on amd64 (measured, see *Cost*). It carries 28
methods with a value receiver: `Fork` (`:104`), `TitleIsDefault` (`:334`),
`AgentTitle` (`:365`), `AgentOptions` (`:536`), `RoutingOr` (`:577`),
`Resident` (`:599`), `AgentContext` (`:629`), `ModelReplay` (`:634`),
`Runtime` (`:644`), and the getter block at `:739-763`. Its doc comment states
the policy this ADR has to live with: "Slice and map getters share internal
storage by design — this is an internal domain, not a defensive boundary"
(`:24`).

The aggregate is not cached. Every `Load` builds a new one
(`infrastructure/repository/conversation/load.go:15`). Each room has one worker
goroutine that runs one job at a time (`infrastructure/worker/worker.go:1-3`),
so two jobs of the same room never overlap.

That leaves one place where a single aggregate is touched by two goroutines: an
agent turn.

### The two goroutines

On the turn goroutine, `Runtime.Prompt` builds a `turnSink` (`runtime.go:687`),
**publishes it** as `s.turn` (`:702`), and only then renders the prompt
(`:712`). The render reads the aggregate at `:993`, and it does so only when the
session is new: `preamble.recap` is set from `!restored` (`:528`), and
`transcriptRecap` walks the history to build the recap (`:1142-1166`).

On the ACP client's own goroutine — `go p.readStdout()`
(`infrastructure/service/agent/acp/process.go:221`) — every `session/update` is
routed to `s.activeTurn()` (`runtime.go:1674`), i.e. to that already-published
sink, which calls the job's `onEvent` while holding its own mutex.

The job's callback writes the aggregate (`application/job/agent.go:45-56`):

- `TurnEventFinished` → `conv.AddUsage` (`:50`)
- `TurnEventContext` → `conv.ReportAgentContext` (`:52`)
- `TurnEventTitle` → `conv.AdoptAgentTitle` (`:56`)

So from the moment `s.turn` is set until the sink finishes, a second goroutine
may write `usage`, `agentContext`, `agentTitle` and `title` while the turn
goroutine is still rendering the prompt.

### Why the race is real, not theoretical

A value receiver copies the receiver. Under `-race` that copy is a read of all
53 words, so a concurrent write to a field the method never uses is still
reported. Copy semantics read every field; a build may elide a read it cannot
observe, but nothing in the language promises that, and this project judges
concurrency with `-race`. Reproduced outside the tree against the real aggregate
(probe in *Proving it red before it is green*): one goroutine calls `Messages()`
in a loop while another calls `ReportAgentContext`, `AdoptAgentTitle` and
`AddUsage`. `go run -race` reports

- a read — the receiver copy at the `Messages()` call — against a write in
  `(*Conversation).AdoptAgentTitle` (`conversation.go:360`);
- the same read against a write in `(*Conversation).ReportAgentContext`
  (`conversation.go:621`).

The pair is reported the same way when the reader sits behind a
`//go:noinline` wrapper, so it is not an artifact of one call shape.

This is the mechanism B-147 already paid for: its flake was `Conversation.ID()`'s
value receiver copying `agentSession` while `SetAgentSession` wrote it from the
`Prompt` goroutine. B-147 fixed the test by hoisting the id; the product path
described here was never touched.

### Why the existing `-race` runs are not evidence

`go test -race ./infrastructure/service/agent` and `./application/job` pass, but
no test makes an agent push `usage_update` or `session_info_update` before the
prompt is sent. The fake agent emits them only after `session/prompt`
(`cmd/fake-acp-agent/main.go:762` and `:776`), i.e. after the window has closed.
Green there means the window was never entered, not that the path is safe.

### How wide the window is

The read happens on the first prompt of a fresh agent session — a new session,
an agent switch, or an edit that drops the session — not on every turn. The
receiver copy itself costs about 5 ns; `transcriptRecap` walks the whole history
and keeps the last 40 messages (`runtime.go:48-50`, `:1165`), so a long room
widens the window to something a test can hit.

### The session lifecycle, and the ordering this creates

`agentContext` is explicitly a fact about `agentSession`: the field says so
(`conversation.go:39`), and `ReportAgentContext` keeps "the latest account the
bound agent gave of **its session's** context" (`:618-624`). `SetAgentSession`
drops the context whenever the handle changes (`:611-616`), and `forgetSession`
drops both (`:293-296`).

Inside `Prompt` there are exactly two session transitions:

1. `SetAgentSession(s.acpID)` at `:603`, when the session is established — this
   runs **before** the sink is published at `:702`, so every report that arrives
   through the sink belongs to that session;
2. `SetAgentSession("")` at `:770`, when the agent answers `unknown session` —
   this runs **after** `sink.finish`, i.e. after every report of that attempt has
   already been written.

Today that second transition is what makes the outcome correct: the reports land
during the turn, then the clear wipes the context, so a dead session leaves no
context behind (usage and the title survive, because they are facts about the
room, not about the session).

The model this decision relies on, stated so it can be checked rather than
assumed: **one establishment before the sink, at most one invalidation after the
finish, and never a live-to-live replacement inside one `Prompt`.** The third
clause is what makes "replay, then clear" equivalent to today, and it is the
clause that would force session-stamped reports if a runtime ever broke it.

A naive mailbox replay reverses exactly this: the clear happens inside `Prompt`,
the reports are replayed after `Prompt` returns, and `agentContext` ends up
holding a report for a session the room no longer has. That is a regression this
revision removes by ordering, not by a lock, and it is reachable on the ordinary
`unknown session` path — not only after a crash.

## Decision

**The turn owns the aggregate, and the agent callback reports values instead of
writing it.**

1. **Single owner.** For the duration of a turn the aggregate belongs to the
   goroutine that runs the job. No other goroutine reads or writes it. This is
   not a new mechanism: it is the worker's existing single-writer rule
   (`worker.go:1-3`) extended over the turn's own callbacks, which are the one
   place the rule was not carried through.

2. **The callback records; it does not mutate.** `emit` in
   `application/job/agent.go` stops calling `AddUsage`, `ReportAgentContext` and
   `AdoptAgentTitle`. It appends the three aggregate-affecting events, in arrival
   order, to a turn-local list guarded by the `mu` it already takes, and forwards
   every event to `onEvent` exactly as today.

3. **Replay happens on every `Prompt` return, before any branch that can skip
   the turn's end.** Immediately after `stopLive`/`steering.Wait`
   (`agent.go:200-202`) — before the model-not-offered handling, before the
   rate-limit branch whose `continue` at `:236` never reaches `SetTerminal` or
   the persist block at `:241-253` — the job drains the list on its own goroutine
   and applies each report in arrival order. Replaying "before persist" is not
   enough: an attempt that is retried for a rate limit would strand its reports
   until some later attempt persisted, and would drop them entirely if the loop
   ended first.

4. **The owner clears an invalidated session, after the replay.** The runtime
   stops mutating `agentSession` on `unknown session` (`runtime.go:770`). It
   releases its own session state and returns the failure with a **private typed
   sentinel** wrapped into the chain — placed where `acp.IsUnknownSession` is
   detected today. The contract is mechanical, not narrative:

   - `Prompt` returns through `defer func() { err = classifyPromptError(err) }()`
     (`runtime.go:589`), and `classifyPromptError` re-wraps a lost session as
     `502 "the agent lost this session"` with the original error as its cause
     (`honesty.go:19-31`). The sentinel must therefore be **reachable through
     `errors.Is` after that re-wrap**; `apperror.New(..., err)` keeps the cause,
     so it is.
   - the job tests only `errors.Is(err, dservice.ErrAgentSessionLost)`. It never
     inspects an ACP type, a status code or a message.
   - nothing on the wire changes: the terminal `turn.failed` keeps the same
     status, `code` and message, because the app error is the one
     `classifyPromptError` already produced. No new `code` value, no new frame.

   After the replay, and before `SetTerminal`/persist, the job clears the session
   when that sentinel is present. Two statements at the call site would let a
   later edit swap them — and a test that called them in its own order would
   still pass — so the sequence is owned by **one production function**, not by
   the caller: `applyTurnReturn(conv, reports, err)` replays the recorded reports
   in arrival order, applies the session outcome, and returns **what it applied**
   — the context that stood after the replay, and whether it invalidated.
   `runAgentTurn` calls it once on every `Prompt` return and logs the result; it
   has no other way to invalidate a session on a turn's return (an edit's
   `ForgetAgentSession` is a different path). The order lives inside one owner,
   and the return value makes the intermediate state observable without a test
   hook.

   The end state is exactly today's: context empty, usage and title kept.
   Acceptance 3a drives that function; 3b proves the wire is unchanged by
   comparing the terminal frame before and after.

5. **The domain refuses a context report for a room with no session.**
   `ReportAgentContext` (`:621-625`) gains one condition next to its existing
   "the room must be an agent room": if `agentSession` is empty, the report is
   ignored. The invariant stays where it belongs — a context belongs to a
   session — and it becomes true for every caller, not only this one.

6. **Nothing else moves.** No mutex in the aggregate, no snapshot type, no new
   port, no receiver changes, no event-shape change, no session id stamped on
   the event. The runtime loses one line and gains one sentinel; the domain
   gains one condition; the job gains the recorder and one settle function
   (`applyTurnReturn`) that owns the replay-then-invalidate order.

7. **The rule is written where the next author reads it.** A paragraph under
   *Ownership* in `application/AGENTS.md` (the `job/` bullet already describes
   that package as the turn's owner), and one sentence in `Prompt`'s doc comment
   in `runtime.go`: a callback that runs on a non-turn goroutine may pass a
   value, never touch the aggregate; `Prompt` may call `Conversation` methods on
   its caller's goroutine only, and it may **establish** a session but not
   invalidate one.

8. **The regression test is part of the decision.** It is specified below, and
   the deterministic part of it is the guard.

### Why this session ordering, and what it rejects

The reviewer offered three directions; this takes the third and keeps the first
as a guard.

- **`ReportAgentContext` ignores a report while the session is empty** — kept as
  rule 5, rejected as the mechanism. On its own it cannot tell a dead session
  from a *different live* one: if a future runtime path replaced a live session
  with another live session mid-turn, the guard would pass and the old report
  would land on the new session. It is an invariant, not an ordering.
- **The runtime returns a session-invalidated fact and the replay discards that
  session's reports** — rejected. Discarding is too wide: usage and the title
  from that attempt are facts about the room and are kept today; throwing them
  away would be a new behaviour regression introduced by the fix. Discarding only
  the context reports would be equivalent to the clear, just earlier and in a
  second place that has to remember the rule.
- **Reports of the dead session are dropped before the clear** — chosen, in the
  form "the owner clears after it has absorbed the reports". It preserves
  today's end state exactly, keeps the invalidation decision with the aggregate's
  owner, and needs no session id on the event or in the aggregate's API.

Why not stamp each report with the session id: it would buy identity for a
transition that cannot currently happen (no live-to-live replacement inside one
`Prompt`), at the cost of a domain-event field and a domain method signature. If
a future runtime ever replaces a live session mid-turn — or an agent reuses a
session id for a different session, which the codebase already notes can happen —
the stamp becomes necessary, and this ADR says so in *Non-goals*.

### What happens to the 28 value receivers

None becomes a pointer receiver, none disappears, and this ADR refuses to make
the receiver kind the fix.

- **Keep value because the copy is the operation:** `Fork` (`:104`). It copies a
  room on purpose, and its internal `copyBinding(src Conversation)` depends on
  that.
- **Keep value because they are pure reads:** the getter block
  (`:739-763` — `ID`, `ProviderID`, `ModelID`, `Effort`, `Upstream`, `Workspace`,
  `Environment`, `AgentID`, `AgentSession`, `ProjectID`, `Pinned`, `MemoryOff`,
  `Label`, `Routing`, `SystemPrompt`, `Title`, `Messages`, `Tools`, `Usage`) and
  `TitleIsDefault`, `AgentTitle`, `AgentOptions`, `RoutingOr`, `Resident`,
  `AgentContext`, `ModelReplay`, `Runtime`. Read-only is the truth about them,
  and a value receiver is how the language says so. At 424 bytes and ~5 ns per
  copy, the cost is not a reason to change 27 signatures in a shared tree.
- **The sharpest ownership leak:** `Last()` (`:301`) returns a pointer into the
  live slice, and production code mutates through it
  (`application/job/turn.go:416` `SetParts`, `:420` `stampInterrupted`;
  `infrastructure/service/tool/file/media_route.go:375` reads). It is not the
  only leak — `Messages()`, `Tools()` and `Routing()` hand out internal storage
  by design (`:24`) — but it is the only one that hands out a **mutable
  pointer**, which is why it must not be "fixed" into a value return here (three
  call sites write through it). Any future snapshot or locking design has to
  freeze those three getters and this pointer; that is the concrete reason a
  lock alone would not make this aggregate thread-safe.

Why not pointer receivers as the fix: they would narrow each call to the fields
it actually reads, and so silence this pair (and the B-147 class), but they
change nothing about who may write. The next read of a field the callback writes
— `Usage()`, `AgentContext()`, `Title()` — would reopen the same race, and the
reader would have no rule to check itself against. A pointer receiver is a
smaller copy, not an ownership statement.

### Cost

- **Added by this decision:** one mutex acquisition per recorded report (inside a
  `mu` the callback already takes), one drain and at most three applies per
  `Prompt` return. No lock on any read path, no copy added or removed on the hot
  path, no new field on any event.
- **Measured, for the record:** `sizeof(aggregate.Conversation)` = 424 bytes /
  53 words; copying 424 bytes = 5 ns; `sync.Mutex` lock/unlock = 51 ns/op in the
  same parallel benchmark. An agent turn makes about 15 value-receiver calls in
  `application/job/agent.go` (`Messages` 4, `ModelID` 5, `AgentID` 2, `Upstream`
  2, `AgentSession` 1, `AgentOptions` 1) and 4 in `runtime.go` (`ID` 3,
  `Messages` 1) — roughly 100 ns per turn against a turn measured in seconds. The
  lock is affordable and so is the copy; neither number is why this decision
  goes the way it does.
- **Behaviour:** the in-memory aggregate learns usage, context and title at each
  `Prompt` return instead of mid-turn. Nothing observable changes, and after
  rule 4 that is exact rather than approximate: on the `unknown session` path the
  context ends empty and usage/title are kept, which is what the live writes
  produced before — the reports land during the turn, and `runtime.go:770`
  clears the context afterwards.
  The UI never read these fields: it is fed by `turn.step_finished` and
  `turn.context` frames built from the event, and the title was never live.
- **Durability:** nothing new is durable and nothing new is lost. The reports
  live in memory until the same `Save` at `agent.go:253` that persists them
  today; a crash before that point loses them exactly as it does now. This
  decision moves *when* they are applied, not whether they survive.

### Proving it red before it is green

The guard and the reproduction are different tests in different packages, and the
ADR does not pretend otherwise.

**Test 1 — the deterministic guard (package `application/job`, no goroutines).**
It tests the invariant the decision creates, and it fails the moment someone
moves a write back into the callback:

- Build an agent-bound aggregate with a live session and a context report.
- Record a finished-usage event, a context event and a title event through the
  recorder. Assert the aggregate is **unchanged** — title, context, usage.
- Replay on the owner goroutine. Assert it changed in arrival order: usage
  summed, context last-wins, and the title the agent reported **last** is the one
  the room keeps. `AdoptAgentTitle` refuses only a title someone else set — a
  non-default title that is not the agent's own (`conversation.go:347-361`); two
  agent titles in one turn end with the second, not the first. Do not write a
  first-wins assertion here: it would fail on correct code, and first-wins is a
  separate behaviour decision, never an implication of this ADR.

Session ordering is a separate property with its own test (3a); this guard is
about the callback not writing, and about the replay applying in order.

**Test 2 — the four return paths (package `application/job`, deterministic).**
Drive `runAgentTurn` with a stub runtime that returns success, a plain failure, a
canceled context, and a rate-limit error followed by a success. Assert that in
all four the recorded reports reached the aggregate exactly once, and that the
retried attempt did not lose the first attempt's usage/context/title. This is the
test that would have caught reading "before persist" literally.

**Test 3a — the ordering, through the production seam (deterministic).** It calls
`applyTurnReturn` — the one function every `Prompt` return goes through — not the
replay and the invalidation separately, and not in an order the test chooses.
Feed it a recorded context report and the session-lost error; assert the value it
returns reports the context it applied, **and** that `AgentContext()` is zero
afterwards. The returned context is the intermediate state: an implementation that
invalidated first would have had the report refused by rule 5's guard, and would
return a zero context — so the test fails on exactly the swap it exists to catch.
Rule 5 is an invariant, not evidence of ordering; this function is the evidence,
and the job has no second path that could invalidate a session outside it.

**Test 3b — unknown session, end to end (deterministic).** Seed the room with a
pre-existing `usage` and a title. The fake-agent scenario sends
`session_info_update`, then answers `session/prompt` with a resource-not-found
error. Assert: `agentContext` empty, `agentSession` empty, the **seeded usage
unchanged**, and the title the agent reported still in place (the clear drops the
session's context, not the room's title).

Two things this test must not pretend. `usage_update` is a **context** report,
not token accounting (`turn.go:266-277`); token usage rides only
`TurnEventFinished` (`turn.go:935`), and a prompt that ends in an error produces
no new usage. So "usage kept" can only mean "the seeded value was not wiped" — a
test that expects new usage from a failed prompt proves nothing. And the terminal
frame for this failure must be captured before and after the change: identical
status, `code` and message is what proves the sentinel stayed internal (rule 4).
No race, no timing in either test.

**Test 4 — the mechanism, statistical (package `application/job`, `-race`).**
This one exercises the real window: the real `Runtime`, the fake binary, and
`runAgentTurn` (the pattern in `application/job/elicitation_live_test.go:25-28,
67-95`), with a fake-agent scenario that emits `usage_update` and
`session_info_update` continuously from the moment `session/new` is answered,
and a room with a long history so `transcriptRecap` iterates for a millisecond.

It is **statistical, not deterministic**: two goroutines with no happens-before
edge still need the detector to observe overlapping accesses, and a longer
history only widens the window. A handshake proving "an update was applied while
the sink was live" is not proof of overlap either, so it is not offered as one. A
test-only hook in the runtime (fire a synthetic update between publishing the
sink and rendering) would make it deterministic, but it puts a seam in production
code that exactly one test uses; this ADR prefers a deterministic unit guard plus
a labelled statistical reproduction.
The test states its measured red rate (target: red on every one of 10 separate
`-count=1` runs before the fix, green 10/10 after) and is labelled a **mechanism
reproduction**. It is not the guard; Test 1 is. If the red rate is not 10/10,
the report says what it was — the test is not softened into a second copy of
Test 1.

**Test 5 — nothing is lost.** A turn whose agent reports usage, context and title
persists all three. It passes today too; it exists so the fix cannot pass by
dropping the reports.

### Migration of callers

| Caller | Change |
|---|---|
| `application/job/agent.go` | The recorder, and `applyTurnReturn` called on every `Prompt` return (after `:202`, before the branch at `:225`): it replays, applies the session outcome, and returns what it applied. It is the only place a *turn's return* invalidates a session (an edit's `ForgetAgentSession` is a different path), so the call site cannot reorder the two steps. `retireAgentSession` already reads `AgentID()`/`AgentSession()` before it starts its goroutine (`:438-451`) and needs nothing. |
| `infrastructure/service/agent/runtime.go` | Remove `in.Conversation.SetAgentSession("")` at `:770`; keep `r.Release(...)`; return the internal sentinel in the error chain. No other change — `:603`, `:659`, `:757`, `:993` all run on the caller's goroutine, and the early-notification replay at `:546` runs before `s.turn` is published, so `:1674` drops it. |
| `infrastructure/domain/aggregate/conversation.go` | `ReportAgentContext` ignores a report when `agentSession` is empty. One condition; the doc comment already claims the invariant. |
| `application/conversation/*` | No change. It never holds a turn's aggregate: `Info` is a projection (`query.go:26-49`), `CanCompact` loads fresh (`:93-99`), `SetAgentOption` parks while a turn runs or annotates through the worker (`:469-481`). |
| `infrastructure/delivery/websocket/conversation/hub.go` | No change. Finish hooks carry ids and metadata (`finishHook` at `:876`), not aggregates. |
| `application/boss/*`, `application/automation/*` | No change. They act on projections or on their own hydrated copies. |
| Tests | Tests 1–3 added as above. Test 4 lives in `application/job`, not in `infrastructure/service/agent`: a runtime-level test cannot guard a regression that lives in the job — after the fix, restoring `ReportAgentContext` in the job would leave it green. |

## Consequences

**Positive.** The race is removed at its cause instead of hidden; the session
lifecycle keeps the meaning it has today by construction rather than by the order
two statements happen to run in; the domain keeps no concurrency machinery; the
change is small and local; and the guard is deterministic, so it can fail.

**Negative.** The aggregate's in-memory state lags the agent's reports until each
`Prompt` return — invisible today, but it is a real ordering choice, not a
no-op. Replay has to preserve arrival order; a "last value wins" implementation
would silently change title behaviour. The runtime loses a mutation it used to
perform, so "who invalidates a session" is now a rule someone has to know; it is
written in `Prompt`'s doc and in `application/AGENTS.md`. And the guard against a
future second writer is a doc note plus Test 1, not a compile-time rule.

**Risk.** If some agent-runtime path reads or appends to the aggregate from a
non-turn goroutine that this assessment did not find, the rule is broken again.
The evidence that none exists is the caller inventory in the triage plus the
greps behind the table above. The guard against a write coming back is Test 1,
which is deterministic; Test 4 exercises the one production path that does exist,
and it is statistical by nature.

## Non-goals

- **B-151** — `application/boss` calling `rooms.Info` from the ordered finish
  hook, taking `r.mu` and the store's advisory lock with no deadline
  (`infrastructure/repository/conversation/info.go:13-26`). This decision does
  not touch the read-through-store-lock path, adds no snapshot at that layer,
  and fixes no deadline. B-151 is a separate item with its own measurements and
  its own ADR.
- Making `Conversation` thread-safe in general: no `sync.Mutex`, no `atomic`
  fields, no immutable snapshot type.
- Changing the 28 receivers, `Fork`'s copy, or the "getters share internal
  storage" contract.
- Stamping a session id (or a generation) on every context report. It is the
  right upgrade if a runtime ever replaces a live session mid-turn, or if an
  agent is proven to reuse a session id for a different session; neither is true
  today, and the ordering rule covers the transitions that exist.
- Provider turns. Their callbacks run inline on the job goroutine
  (`infrastructure/service/core/text/*` starts no goroutine), so the rule
  already holds and nothing changes there.

## Alternatives considered

1. **Pointer receivers plus a mutex in the aggregate.** Rejected. `go vet`'s
   copylocks turns all 28 into pointers and forces `Fork` to be rewritten; the
   mutex cannot cover `Messages`, `Tools` or `Routing`, which hand out internal
   storage, so the guarantee would be partial exactly where it matters; and it
   puts concurrency machinery in the domain to protect against a second writer
   the design says should not exist. The price (~51 ns per lock) is affordable —
   it is the guarantee that fails.
2. **Immutable snapshots.** Rejected. The history is mutated in place
   (`RewriteFrom` clears the dropped region, `conversation.go:236`; `Compact`
   rewrites the slice; `Last` hands out a pointer into it), so a snapshot is only
   immutable if every mutation deep-copies the history — O(N) per provider
   message in `runTurn`. It also leaves "which snapshot does `Save` write"
   unanswered.
3. **Atomic fields for usage, context and title.** Rejected. A struct containing
   `atomic` values must not be copied, and the 28 value receivers copy it by
   design; `go vet` flags it, and the other 50 words would still be copied.
4. **Pointer receivers alone, with no lock and no ownership rule.** Rejected as
   the decision; see *What happens to the 28 value receivers*. It is a legitimate
   hygiene change later — it removes a 424-byte copy per call — but never as the
   race fix.
5. **Only move the read out of the window** — render the recap before publishing
   `s.turn`, or pass it in `AgentPrompt`. Rejected as the decision: it closes
   today's window and leaves a shared mutable aggregate, so the next field read
   added to the render path reopens it. It is compatible with this decision and a
   valid first step if the change has to be split.
6. **Serialise the callback through the room's worker queue.** Rejected. The
   worker runs one job at a time; a callback cannot wait for the job that is
   already running.
7. **Close B-148 as "no change needed — every writer is already serialised by
   the per-room worker".** Rejected, and this is the alternative worth stating
   plainly because it was the cheapest answer available. The worker serialises
   *jobs* (`worker.go:1-3`); the ACP callback is not a job. It runs on the
   client's stdout goroutine (`acp/process.go:221`) and reaches the aggregate
   through `s.activeTurn()` (`runtime.go:1674`) while the job that owns the turn
   is still inside `Prompt`. The single-writer rule is real, but it stops at the
   job boundary and the callback crosses it. Confirming that took the triage's
   path plus the reproduction above, not a reading of `worker.go` alone.
8. **Discard the failed attempt's reports on `unknown session`** (reviewer's
   second direction). Rejected: it also discards usage and title, which the live
   writes kept, so the fix would introduce the behaviour change it is meant to
   avoid.

## References

- Triage: `~/.memory/media-jahrulnr-storage-workspace-nusashell/b148/TRIAGE.md`.
- B-147 — same mechanism, test-side: `Conversation.ID()`'s value receiver
  copying `agentSession` while `SetAgentSession` wrote it; fixed by hoisting the
  id in the test.
- Probe: `/tmp/b148probe` (outside the tree; imports the real `aggregate` package
  through a `replace` directive).
- Session lifecycle: `infrastructure/domain/aggregate/conversation.go:39`,
  `:293-296` (`forgetSession`), `:611-616` (`SetAgentSession`), `:618-625`
  (`ReportAgentContext`); `infrastructure/service/agent/runtime.go:603`
  (establish), `:770` (invalidate).
