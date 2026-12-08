# AGENTS.md — application

This layer coordinates use cases through domain objects and ports. Read the
root and `infrastructure/domain/AGENTS.md` before changing behavior here.

## Ownership

The turn path:

- `conversation/` brokers calls to per-room workers. Queue order,
  preemption, cancellation, worker lifecycle, accepted-input recording
  (`persistAcceptedLine` is the one writer of relay/event/handoff/steer
  lines, and refuses a room whose effective agent is gone), completion
  wakes, and the auto-continue engine (ADR-0005) belong here with
  `infrastructure/worker`.
- `job/` runs the turn jobs — Send, Edit, Resume, Wake, Compact, Delete,
  Fork — and the turn/compaction flows. It chooses routes, calls ports,
  persists each result and outcome (`failConversation`, the interruption
  cause), executes tools, emits events, and produces the finished-turn fact
  (`turnfact.go`, ADR-0009) every listener reads.

Every other package is a use case of its own; its package comment says what
it owns. By plane:

| Plane | Packages |
|---|---|
| Rooms working together | `control` (thread tools), `fusion` (lead + sidekick), `board` (project tickets and watches), `project` |
| Resident and background work | `boss` (NusaBoss: heartbeats, incidents, finished-turn listener with its own FIFO delivery worker), `automation`, `notify`, `channel` (WhatsApp/Telegram links) |
| Runtimes and capabilities | `provider`, `agent`, `mcp`, `plugin`, `media`, `websearch`, `browser`, `planusage`, `skill`, `memory` |
| Owner and installation | `auth`, `profile`, `persona`, `setting`, `setup`, `update`, `migration`, `transcript` |

A finished-turn listener runs on the ordered hook and must not touch
storage or the network: it decides from the `TurnFact` it is handed and
queues I/O to a worker (`boss/deliver.go` is the pattern).

Keep domain invariants in the domain: for example, whether a message is
editable, whether a tool schema permits an agent call, or how usage adds up.
Application code may call those decisions and map failures to use-case
errors; it must not duplicate them with independent conditions. If the same
rule must hold outside a specific use case, move the decision to a domain
method and update the callers.

Existing code is not proof of correct ownership. For example,
`provider/buildModel` checks negative model parameters at the input boundary;
if those limits become model-wide rules, define them on `entity.Model` and
have every caller use the same decision.

Use application policy for order and coordination: when to compact, which
provider/model to use, when to persist, how to handle a canceled turn, and
which events to emit. Keep provider request/response fields and filesystem
format out of this layer. Dependencies should be domain ports or explicit
use-case collaborators; do not add interfaces just to enable a one-use
helper.

The execution environment is bound per conversation. `job.Deps.Environments`
selects one driver bundle for its workspace, tool executors, and text adapters
on every Send/Edit/Compact; never combine components from different entries
or fall back to local when the room's selected driver is unavailable.

For the duration of a turn, the room's aggregate belongs to the goroutine
that runs the job — the single-writer rule the worker already keeps, carried
through the turn's own callbacks. An agent runtime calls back from its own
goroutines, so the turn's event handler only records the events that would
write the room (usage, agent context, agent title) and forwards every event;
`applyTurnReturn` replays the records in arrival order when `Prompt`
returns, then applies the session outcome. Nothing on a callback path may
call a `Conversation` method; the runtime establishes a session on the
caller's goroutine but never invalidates one — a lost session arrives as
`dservice.ErrAgentSessionLost` and the job drops the stored handle.

## Method shape

Preserve the readable sequence in `Execute`, `runTurn`, and management
methods. Do not split a single-use phase solely because the method grows.
Extract when the operation is shared (for example, turn execution across
Send and Edit), needs its own testable contract, or is a real dependency
boundary. Prefer a small local block when no independent contract exists.

When changing a use case, check the domain rule, relevant port, adapter,
and tests for the same behavior. Test observable ordering and state, not
the presence of a helper.
