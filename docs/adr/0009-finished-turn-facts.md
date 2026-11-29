# ADR-0009: A finished turn is a frozen fact

## Status

**Revision 3 — 2026-11-29 — this is the revision in force.** Revision 1 was the
original decision, revision 2 the staged plan, revision 3 the attach identity,
stored/override/effective, and the deferred finalizer. The blocks below are
history.

Proposed — 2026-11-29. Decision for B-151, issued by the SA room against base
`de6b5aa` (working tree dirty). Not implemented. It changes no wire surface and
no endpoint, and it does **not** alter the conversation store's lock protocol:
that stays exactly as it is.

**Revision 2** — after @lynx's review. Three things in revision 1 were wrong, and
they were wrong about the code, not about taste:

1. the fact had no production path — the hub seals with a five-field value
   (`hub.go:857-858`) and the job-owned seal is still `(persisted, err)`
   (`live.go:103-109`), so "the values the turn had when it sealed" was a
   promise, not an architecture;
2. "the listener reads no store" was false even after removing its `Info` call,
   because the incident path it triggers reads the store itself
   (`boss.go:717`, `:769-774`, `:376-400`);
3. the fact would have lost a class of failures that is recorded today — a turn
   that failed *after* its room was loaded but before any runtime ran
   (`agent_unavailable`, a refused preflight).

So this revision is a **staged plan**, not a single change: the target is
unchanged, the path to it is explicit, and every phase carries its own
acceptance instead of "phase 2 later".

**Revision 3** — delta review on the staged plan: the attach is identified by
**the turn**, never by a room lookup; the fact distinguishes **stored / override
/ effective** so a per-turn pick is not blamed on the room's binding; and the
"forgot to refine" hole is closed **structurally** by a finalizer deferred at the
job's entry rather than by tests over today's early returns. The loss semantics
(`factsLost`, counter, one harness incident) are part of this revision too.

## Context

### The ordered finish hook

Every sealed turn is posted to the finished hooks under the hub lock, in seal
order (`hub.go:855-860`, `type finish` at `:863`, `post` at `:886`,
`drain` at `:903`). An *ordered* hook hears its calls one at a time, in that
order; the queue exists because NusaBoss counts failures in a row and a success
must be seen after the failures that sealed before it (`hub.go:870-878`,
`application/boss/boss.go:892-897`).

There is exactly one ordered listener: `boss.TurnFinished`, registered by
`startBoss` (`cmd/nusashell/boss.go:57`).

### What the listener does with the call

`TurnFinished` (`boss.go:898`) branches on the room:

- **Any other room** → `threadFinished` → `a.rooms.Info(ctx, convID)`
  (`application/boss/failure.go:167-171`), for *every* finished turn. It needs
  the agent id, the provider id, the model id and the room title — to key the
  failure streak and to describe it.
- **The resident room's event turn** → `a.rooms.Load(ctx, convID)`
  (`boss.go:908`) and then scans the whole message tail for the event line and
  the reply.

Both are conversation-store reads, inside the one serialization point that every
finished turn passes through. `ctx` is `context.Background()` (`boss.go:899`) —
no deadline, because a deadline could not help: the wait is a blocking `flock`
plus a Go mutex, and neither is context-aware.

### The incident path reads the store too

This is the part revision 1 got wrong. Even after `threadFinished` stops calling
`Info`, the work it can trigger still does:

- `streakFailed` (`failure.go:263-286`) calls `a.Emit` at the threshold, which
  calls `a.Deliver` (`boss.go:696`);
- `Deliver` reads `Info` for the routing decision (`boss.go:717`), calls
  `boundOrDefault` which reads `Info` again (`:769-774`), calls `syncWorkspace`
  which reads `Info`, `Load`s the room and `Save`s it (`:376-400`), then writes
  through the inbox (`AcceptEvent`/`Enqueue`) and may start a turn;
- the resident room's success/failure report goes through `eventSucceeded` /
  `eventFailed` → `a.report` (`failure.go:136-162`), which calls
  `a.chats.ListByConversation` — another repository read.

So "no store in the hook" is not a fact about one call site; it is a property the
hook does not have today at all, on the one path that matters most (an incident).

### The turn surface has no fact to carry

The hub's turn record holds *request arguments* — `providerID, modelID` are the
caller's, and both are routinely empty because "" means "use the stored binding"
(`hub.go:139-142`). For a turn the hub admitted, it calls
`h.sender.Send/Edit/Resume` and seals immediately after it returns
(`hub.go:726-745`). For a turn no socket admitted, the job opens a surface turn
and its seal is `func(persisted bool, err error)` (`live.go:103-109`).

Neither path carries the binding that ran the turn. A naive implementation would
fill the fact from the request arguments and name an empty or wrong runtime
exactly when a streak fires.

### The store read, measured

B-149's verification (`~/.memory/…/b149/VERIFICATION.md`), on ext4 outside the
tree, one room, 1000 sequential `Info` calls:

| Case | Result |
|---|---|
| Normal | `avg=10.379 µs`, `100 calls = 1.0379 ms` |
| Store lock held 300 ms, `Info` with an 80 ms context deadline | `direct_info_wait=300.933 ms`, `err=<nil>` — the deadline did not interrupt anything |
| Same lock held 3 s during shutdown | `stopturns_returned_after=2.001154 s` (the whole 2 s `turnGrace`), `info_blocked_in_hook=3.000532 s` |

Any store operation that holds that lock — a compaction rewriting a segment, a
save of a big room — stalls the entire ordered queue for as long as it holds it.
At shutdown the queue is then dropped with `shutdown left finished-turn calls
unheard` (`hub.go:1297`), because `settle` decides only whether to keep waiting —
it cannot cancel the wait (`hub.go:921-933`).

### The second defect: the fact drifts

The hook re-reads mutable state to interpret an event that happened earlier.
`Info` returns the room's **current** meta; `Load` returns the **current**
message tail. If the queue lags — by 10 µs normally, by 300 ms under a held lock,
by however long a large segment rewrite takes — a finished turn is described with
state from after it ended:

- a room rebound between the turn and its hook credits the outcome to the **new**
  binding, so the streak that fires names a runtime that never failed;
- two resident event turns sealing back to back can make the first hook report
  the **second** turn's reply and event line.

Ordering of delivery is preserved, but the content of each fact is not. That is
the part a deadline cannot fix at all, and it is why the fact is still needed
even after the store reads are gone.

### What is recorded today that must not be lost

`threadFinished` keys a streak from the room's stored binding for *every*
finished turn. That includes turns that failed after the room was loaded but
before a runtime ran: a stored agent that was deleted (`agent_unavailable`,
`application/job/agent.go:29-33`), a preflight the agent runtime refused, a
binding that no longer resolves. Those failures are evidence about the binding —
the owner's next turn will hit the same wall — and they are counted today. A fact
that only carries "what started" would silently drop them.

## Decision

**The target is unchanged and non-negotiable: the ordered listener performs no
repository access and no network. It decides in memory, and one boss-owned
worker performs the I/O in FIFO order. It lands in three phases.**

Each phase below states its own contract, its own ordering guarantee and its own
acceptance. A phase is done when its acceptance passes; "phase 2 will fix it" is
not an acceptance.

### Phase 1 — the fact and its producer

**Contract.** A finished turn carries a value object, defined once in
`infrastructure/domain/valueobject` like `TurnOrigin`, with:

| Field | Meaning |
|---|---|
| `resolution` | `none-before-load` · `intended` · `resolved` · `fallback` (below) |
| `agentID`, `providerID`, `modelID` | the **intended** binding — the room's binding with any per-turn override applied. Never the fallback that actually answered |
| `fallbackProviderID`, `fallbackModelID` | only for `resolution=fallback`: the provider and model that actually answered. Separate fields, so one `modelID` never carries two meanings |
| `bindingSource` | `stored` · `override` — whether that binding came from the room or from this turn's pick |
| `title` | the room's title as loaded |
| `event`, `reply` | only when the turn answered an event; the event's name, severity and line id, and the reply's id and text |

`resolution` is the enum the review asked for, and it replaces the boolean:

| Value | When | What the listener may conclude |
|---|---|---|
| `none-before-load` | the turn failed before its room was read (a canceled context before load, a load error) | nothing — the only silent case |
| `intended` | the room was read; the turn ended before a runtime ran (stored agent deleted, preflight refused, binding unresolved) | the binding is broken or unreachable — count it |
| `resolved` | a runtime was resolved and the turn ran | the runtime that ran — count it |
| `fallback` | a fallback model answered instead of the room's binding (BL-35) | the room's intended binding — count it; the sample may name `fallbackModelID` as what answered, never in place of the intended one |

**Stored, override, effective.** A turn does not always run the room's binding:
the request can carry `opts.Agent` or a provider/model payload, and the owner can
pick another runtime for one turn (`application/job/send.go:120-124`,
`SendOptions.Agent`). Three values stay distinct:

- **stored** — what the room holds, and what the next turn uses if nothing
  changes;
- **override** — the per-turn pick the request carried, if any;
- **effective** — stored with the override applied. **This is what the fact
  carries and what the streak keys on**, with `bindingSource` telling the sample
  whether the runtime was the room's or picked for this turn.

Keying on stored while the owner picked another runtime blames the wrong agent —
drift of *intent*, the same wrong-classification class this ADR exists to remove.
Acceptance 1.9 covers an override turn that fails.

**Producer.** The turn job, from the aggregate it already owns. The fact is
created with the turn at admission as `none-before-load`, and the job refines it
through a ladder: `intended` the moment the room is loaded, `resolved` or
`fallback` when a runtime is chosen. A **finalizer deferred at the job's entry,
before its first return**, closes it on every exit — including a panic — so a new
early return cannot skip it. The only exits that cannot install it are the ones
that never enter the job at all (a send refused at admission); those keep the
admission default, which acceptance 1.7 pins. The early-return tests are then a
demonstration, not the guard.

**Attach identity is the turn, not the room.** The job already holds one:
`opts.LiveTurn` for a turn the hub admitted (`runner.go:69`, `hub.go:676`,
`application/job/send.go:120-124`), and the handle `Open` returns for a turn the
job opened itself. The hub attaches by that id. "Find the room's entry" is the
wrong identity even where it appears to work: `h.turns` is a journal of turns and
can still hold a terminal turn that has not been evicted, so the entry for a room
is not unique without an active predicate and a tie-breaker — and attaching a
fact to a terminal turn or the next one is worse than losing it. A room index may
exist inside the hub as an optimisation; it is never the identity the contract
depends on.

The hub then posts the fact in `finish` (`hub.go:857-858`), for both seal paths,
so a turn the hub admitted and a turn no socket admitted produce the same value.

**Consumer.** `threadFinished` builds the streak key and the sample line from the
fact and stops calling `Info`. `none-before-load` returns without counting
anything; every other value counts, which is what closes the regression the
review found.

**When the attach misses.** The fact is created with the turn at admission, as
`none-before-load`, and the job refines that same entry when the room loads and
when the runtime resolves. So "no refine ever ran" and the deliberate silence are
the same value: a nil fact never reaches the listener by accident.

A refine reports whether it found its turn **by id**. A miss is a defect — the id
is wrong, or the turn was sealed and evicted before the job finished — and it must
not turn into silence:

- the job logs it at error level with the room, the kind and the phase it was in,
  and increments a counter;
- the hub marks the sealed fact as lost (`factsLost`) and still posts the value
  the turn holds, so the listener never receives nothing;
- the listener counts nothing for it — there is no binding to count — and, from
  phase 2, raises exactly one harness incident through the worker naming the room
  and kind. In phase 1 it is logged and counted only;
- no retry, no second attach, no fallback read. A lost fact is a bug to surface,
  not a case to paper over.

Why not fall back to `Info` when the fact is lost: that fallback would live in
the hook, run almost never, and bring back the exact lock wait this ADR removes —
a rarely-exercised path that is also the only one allowed to stall. The honest
cost of a defect is a notice, not a hidden read.

**Ordering.** Classification is per fact, in seal order — the property the queue
already guarantees. Because the fact is frozen, what the listener classifies no
longer depends on when it runs.

**Acceptance (phase 1).**

1. Two turns on one room with a rebind in between: each is keyed to its own
   binding.
2. A stored agent deleted before the turn (`agent_unavailable`) still counts as a
   failure for that agent — `intended`, not silence. The same holds for a failure
   between loading the room and dispatching the turn, which is the band the
   ladder exists for.
3. A turn that never loaded its room (a canceled context before load, a load
   error) produces no streak entry and no sample.
4. A recording `rooms` fake: `threadFinished` makes **zero** `Info` calls.
   (Proof, not a promise — this is the one claim phase 1 can make.)
5. **Not claimed by phase 1:** the incident path still reads the store. It is
   `Deliver` that does it, and phase 2 removes it. Say so in the report; do not
   cite phase 1 as "the listener reads nothing".
6. A refine that misses its turn produces an error log and a counter, the sealed
   fact carries `factsLost`, and the listener makes **zero** repository calls for
   it.
7. A turn refused before its job ran — no refine was ever called — is
   `none-before-load` with `factsLost=false`: silence by design, and
   distinguishable from 1.6.
8. (From phase 2) a `factsLost` fact raises exactly one harness incident; a
   normal `none-before-load` raises none.
9. A turn carrying a per-turn override (`opts.Agent` or a provider/model payload)
   that fails keys the failure on the **override**, with `bindingSource=override`,
   and not on the room's stored binding.

### Phase 2 — decide in the hook, deliver in a worker

**Contract.** The hook keeps the streak accounting in memory and, when the streak
crosses its threshold or escalates, enqueues one delivery instruction to a
boss-owned FIFO worker. The worker calls `Emit`/`Deliver` unchanged — every
`Info`, `boundOrDefault`, `syncWorkspace`, inbox write and turn start stays
there. The hook never waits for it.

Only *news* is enqueued: `streakFailed` already gates on the threshold and `Emit`
coalesces repeats, so the queue holds incidents, not turns — a handful per hour,
not one per finished turn.

**Ordering.** The hook is the single producer for turn-driven instructions and
enqueues in seal order; the worker is a single consumer and drains FIFO. A
delivery may lag; it cannot overtake another from the hook. `AutomationRan` also
enqueues (from the automation goroutine) — different streak keys, so no ordering
requirement between the two sources, and the worker serialises them anyway.

**Shutdown.** The worker starts with `boss.Start` and drains in `boss.Close`,
which the shutdown path already calls (`cmd/nusashell/serve.go:518`); it gets its
own bound there, not the hub's. An instruction still queued at process exit is
lost — the same class as `shutdown left finished-turn calls unheard` today — and
must be logged with the same honesty.

**Acceptance (phase 2).**

1. With the store lock held for 3 s, `TurnFinished` returns in **< 5 ms**: it
   never waits on the lock. Measured with B-149's harness.
2. `StopTurns` with the same lock held and one incident queued returns well
   inside `turnGrace` (target ≤ 300 ms) and does not consume the budget waiting
   for the store.
3. The queued incident is delivered after the lock is released — once, in order,
   with the sample from the fact (not from a re-read).
4. Two incidents from one hook keep FIFO order; the worker is proven single.
5. The hook's path contains no repository call: a recording `rooms` fake sees
   zero calls from `TurnFinished`, incident included. This is the phase that
   makes the ADR's headline claim true.

### Phase 3 — the last report leaves the hook

**Contract.** The resident-room branch (`eventSucceeded`, `eventFailed`,
`report`) stops running in the hook. The hook enqueues "an event turn succeeded /
failed" with the fact's event and reply; the worker calls `report`, which reads
`a.chats.ListByConversation` (`failure.go:143`), writes the delivery records and
raises the desktop alert. The alert itself is in-memory and stays wherever it
is — the point is that the repository read leaves the hook.

**Ordering.** Same queue, same FIFO. A success and a failure of two event turns
cannot be reported out of seal order.

**Acceptance (phase 3).**

1. A `chats` fake that records every call: `TurnFinished` makes **zero**
   `ListByConversation` calls, and the worker makes exactly one per reportable
   event turn.
2. The alert still fires and the delivery record is still written, once.
3. A failure report still names the event line the fact carries, not the one a
   later `Load` would find — the fact's reply/event id is asserted.

### Final acceptance — all phases

With recording fakes for `rooms` and `chats`, `TurnFinished`, including the
incident it triggers, makes **zero repository calls**, and the B-149 harness
shows it never waits on the store. That is the claim the ADR is allowed to make,
and only at this point.

### The watchdog: a timer, not a post-hoc log

`drain` arms a timer **before** the listener call, warns once when the threshold
passes (listener identity, convID, kind, elapsed) while the call is still
running, stops the timer after the call returns, and never cancels the call. A
post-hoc log fires exactly when the queue has already recovered and says nothing
about a wedged listener; the timer says it while it is happening.

The threshold is a hub field, default 50 ms; the warn sink is injectable so a
test can observe it. The test blocks a listener on a channel the test controls,
waits for the warn callback, then releases — a controlled duration, not a
wall-clock hope. A fast listener must not warn.

### What this changes in behaviour

- **Attribution.** An outcome is credited to the binding the turn intended or
  ran, not to whatever the room is bound to when the hook happens to run. For a
  room rebound after a turn, those differ, and the new answer is the true one.
  This belongs in the changelog.
- **Silence, narrowed.** Revision 1 would have gone silent for every turn without
  a started runtime. Phase 1 makes deliberate silence exactly one case: the room
  was never read. `intended` failures still count — that is the regression this
  review caught, and acceptance 1.2 pins it.
- **A lost fact is loud.** If the attach misses its turn, the turn is still
  classified as "nothing known" *and* the loss is logged, counted, flagged and —
  from phase 2 — reported as one harness incident. It is the one case that is
  silent by value and loud by signal, and that asymmetry is deliberate.
- **Delivery may lag.** After phase 2 the decision is immediate and the delivery
  is asynchronous; an incident can arrive milliseconds later, and a shutdown can
  drop an undelivered one. The alternative — delivering inside the hook — is
  what stalls the queue.
- **Durability.** Nothing new is durable. The streak state is saved by the worker
  (`a.save` moves with `Emit`), so a crash between decision and save loses the
  same information a crash before `Save` loses today.

## Consequences

**Positive.** The queue stops depending on the store; the classifier stops
depending on when it runs; the incident path stops being the one path exempt from
the rule; and the classification gap the review found is closed by an enum rather
than by a boolean that cannot express it.

**Negative.** Three changes instead of one, and the intermediate states are
honest but incomplete — phase 1 still reads the store on the incident path, and
the report must say so. A new worker is a new lifecycle (start, drain, bound,
logs). Delivery becomes eventually consistent by design, which is a real
behaviour change and must be documented for the owner and in the changelog.

**Risk.** The finalizer makes "forgot to refine" impossible **inside** the job:
it is deferred at entry, before any return, so a return added later cannot skip
it. What remains is the one exit that never enters the job — a send refused at
admission — which keeps `none-before-load` and is indistinguishable at runtime
from a legitimate pre-load failure; acceptance 1.7 pins it. A refine that cannot
find its turn is **loud**: error log, counter, `factsLost`, and one harness
incident from phase 2.
The worker's queue is bounded by incident rate, not by turns, but a wedged worker
still grows it — log depth at a threshold rather than dropping incidents.

## Non-goals

- Changing the conversation store's lock protocol, `Info`'s locking, the repair
  path, or the 10.4 µs cost of a projection read.
- Changing `turnGrace` (2 s), `settle`, or the ordered semantics.
- A cancelable lock (a deadline here trades a stall for a lost observation) or a
  split store lock (a storage contract change with its own cross-process proof,
  and `Load` in the resident branch would still need it).
- Any wire, API, or Settings surface. No endpoint, no `openapi.yaml` change.
- The delivery ladder and the `deliveryMaxAge`/retry policy.

## Alternatives considered

1. **The fact alone, no worker** (revision 1). Rejected by the review, correctly:
   it removes one `Info` and leaves `Deliver`'s reads in the same drain, so the
   headline claim stays false.
2. **The worker alone, no fact.** Rejected: it fixes the stall but keeps the
   drift — an incident would still name the room's binding at delivery time, and
   a rebound room would be blamed for a runtime that never failed.
3. **Move `Info` to seal time.** Rejected: it pays a store read on the turn's
   goroutine for data the turn already holds, and still reads current state.
4. **A deadline that truly cancels.** Rejected: it changes every store
   operation's acquisition policy to fix one caller, and a deadline turns a stall
   into a lost observation — which breaks "N in a row".
5. **Split the store lock.** Rejected for this item; see *Non-goals*.
6. **Derive streaks from stored terminal state instead of a hook.** Rejected: it
   turns an event into polling, widens incident latency, and moves the same read
   to a different place.
7. **Cap the hook's duration and drop the call.** Rejected: dropping a finished
   turn breaks the streak silently. The timer warns; it does not drop.
8. **Close B-151 as "the numbers are fine"** (10.4 µs average). Rejected: the
   average is not the defect. The defect is that the wait has no bound and the
   content has no freeze.

## References

- B-149 verification: `~/.memory/media-jahrulnr-storage-workspace-nusashell/b149/VERIFICATION.md`
  (baseline, four mutations as assertion failures, the `Info` benchmark and the
  worst-case harness).
- `infrastructure/delivery/websocket/conversation/hub.go` — `finish` (`:863`),
  `finishHook` (`:876`), `post`/`drain`/`settle` (`:886`–`:933`), `StopTurns`
  (`:1262`), `shutdownTurnGrace = 2 * time.Second` (`:57`), the turn record's
  request arguments (`:139-142`), the seal call sites (`:726-745`, `:855-860`).
- `infrastructure/delivery/websocket/conversation/live.go:103-109` — the
  job-owned seal.
- `application/job/job.go:40` (`TurnSurface`), `application/job/pending.go:242`
  (`liveTurn`).
- `application/boss/boss.go:376-400` (`syncWorkspace`), `:696-745` (`Deliver`),
  `:892-965` (`TurnFinished`), `:769-774` (`boundOrDefault`);
  `application/boss/failure.go:136-162` (`report`), `:167-246`
  (`threadFinished`), `:263-286` (`streakFailed`).
- `infrastructure/repository/conversation/info.go:13-55`,
  `conversation.go:70-100` (store lock), `:179-203` (`readMeta` repair and
  archive validation).
- ADR-0008 — the same rule one layer down: hand a caller a value, not a handle.
