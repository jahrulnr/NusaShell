# ADR-0006: Durable Input Acceptance

## Status

Accepted — 2026-11-29, from PA decisions D-42 and D-43. It records the acceptance and recovery rules for BL-30. It depends on ADR-0005 for interrupted-turn recovery and does not replace or expand that decision.

## Context

NusaShell currently has two queue surfaces with different owners: a per-room worker queue in server memory and a browser-side queue in JavaScript memory. A server admission response says a job was accepted, not that the process will survive long enough to run it. An owner steer can be acknowledged while its receipt is still pending in an in-memory mailbox; the transcript line is appended later. A reboot can therefore lose input after the owner has already handed it over.

Some accepted records already have durable provenance before delivery: relay and system-event lines are written before they are buffered. Draft views are stored in SQLite, and pending runtime/model/session selections use an atomic per-room file. These do not provide a durable FIFO for owner inputs. The input record must become authoritative at acceptance, while interrupted-turn continuation remains governed by ADR-0005.

The owner accepted a durable contract: accepted means written to SQLite (D-42). Inputs younger than 12 hours may drain automatically; inputs at least 12 hours old are held. Draining must wait until the room is idle and no turn recovery is pending, so it cannot race ADR-0005 (D-43).

## Decision

### 1. Durable acceptance

- A user input is accepted only after its input record commits to the server's SQLite store.
- The queued status means that durable record is waiting behind other work. It is not a browser-only state or an in-memory admission.
- The Web UI submits the item to the server queue when the owner queues it. The browser no longer owns the queued body. Persistence failure leaves the body in the draft and returns a visible error; it must never return or render a successful queued acknowledgement.
- Ordinary server/API/relay inputs use the same acceptance record in the next delivery slice. Owner steer uses that record before turn.steer_ack.
- A record accepted while a room is idle follows the same commit-before-ack boundary. It may be claimed immediately after commit; the durable acceptance guarantee does not depend on whether the response is called turn or queued.

### 2. Record shape

One durable record represents one accepted owner input:

| Field | Meaning |
|---|---|
| inputId | Stable caller request identity and dedupe key. A retry reuses this value. For steer it is the ID acknowledged by turn.steer_ack. |
| sequence | Monotonic FIFO position within a room generation, assigned in the same transaction as acceptance. |
| roomId | Target room. |
| roomGeneration | Identity of this room incarnation, so an old input cannot run if a deleted room ID is reused. |
| origin | Source channel/type, such as Web UI, API, linked channel, or relay. |
| targetTurnId | Present for a steer that names an active turn; absent for ordinary next-turn input. |
| body | Owner-authored text and any accepted per-turn options needed to preserve the original submission. |
| attachmentRefs | Existing upload and pick IDs only; queue records do not duplicate attachment bytes. |
| acceptedAt | UTC acceptance time, used for age policy and audit/recovery display. |
| status | One of waiting, claimed, persisted, recalled, or held. |
| claim | Claim/worker identity and timestamp sufficient to resolve an interrupted claim idempotently. |

This ADR fixes the record's meaning and required fields; exact SQL columns, indexes, and implementation packages remain with BE.

### 3. State transitions

A successful SQLite insert is the acceptance event and creates waiting:

- waiting → claimed: one worker atomically claims the next eligible sequence. Only one claim may be active for an input.
- claimed → persisted: the canonical user line is committed to room history with the same inputId. Once this transition is durable, BL-30 does not schedule the input again; ADR-0005 decides whether the interrupted turn continues.
- waiting → recalled: the owner recalls/cancels an item before claim. The claim transaction and recall transaction serialize; whichever commits first decides whether recall succeeds.
- waiting → held: boot or delivery evaluation finds the input is at least 12 hours old.
- held → waiting: the owner explicitly resumes a held item. It returns to its original sequence position relative to other still-waiting records, then waits for the normal drain gate.
- claimed → waiting: recovery may release a claim only when no canonical history line with that inputId exists and no interrupted execution is owned by ADR-0005. If the line exists, recovery marks/recognizes it as persisted; it does not append or execute it a second time.
- persisted and recalled are terminal queue states. Their payload can be removed under the retention rule below.

The transcript row and queue record are distinct durable facts during handoff. A transcript row proves the input was recorded; it does not prove a provider/ACP turn consumed it. Turn execution or continuation is outside this ADR.

### 4. Ordering, dedupe, and room operations

- Sequence is assigned transactionally per room generation and drained FIFO. Retries with the same inputId and same payload return the existing acceptance/result without creating another sequence. Reuse of an ID with a different payload is a conflict and is rejected.
- Keep a dedupe tombstone for 24 hours after recall or durable handoff, then remove it. The input body is not retained in a terminal tombstone.
- Steer is persisted before turn.steer_ack. Recall remains valid only before claim; once claimed or persisted it answers as already consumed. A claimed-but-unwritten steer is recovered as described above, not silently dropped.
- Edit remains ahead of waiting sends, matching the current worker behavior: queued inputs run FIFO against the rewritten history after the edit completes. An edit does not silently erase accepted inputs.
- Delete cancels and purges waiting/held inputs for that room generation before the room is removed. A boot drain must verify both room existence and generation before claim; a stale input for a deleted room is never run against a newly created room with the same ID.

### 5. Drain gate and stale input policy

- On startup and when the room becomes ready, drain only when the room is idle and has no pending or active interrupted-turn recovery under ADR-0005. Queue drain and turn recovery are mutually exclusive for a room.
- Inputs younger than 12 hours remain waiting and drain automatically in sequence when that gate opens.
- Inputs aged 12 hours or more become held; they are not auto-run and are never auto-deleted. The owner can resume or cancel them from the recovery surface.
- FIFO is strict and scoped per room generation: the drain does not skip an earlier held input to run later inputs in that room. Resuming or cancelling that head item unblocks the following sequence; this preserves order at the cost of head-of-line blocking until owner action. Other rooms drain independently.
- While a held head blocks the room, the room must expose the reason and the available owner choices (for example, “1 pesan menunggu keputusanmu” with resume/cancel). The room must not appear merely stuck; the barrier ends when the owner chooses.
- A full queue is refused before acceptance: maximum 128 waiting/held items and 8 MiB of combined body plus metadata per room generation. Both caps apply; reaching either rejects the new input and preserves the client's draft. Attachment bytes are excluded; only their refs count against the queue record.

### 6. State deliberately not replayed

Approvals, elicitation requests/answers, microphone dictation buffers, and exec_session processes/output are not accepted input queue records. They remain ephemeral and are marked interrupted/unavailable after restart; none is replayed as an owner instruction or rerun as a command. A non-blocking `ask_owner` resolution already settled in memory — parked in the turn's injection inbox — is likewise ephemeral across restart, while the elicitation record and any harness line already written remain in persisted history. Browser session recordings and pending selections keep their separate existing persistence/recovery behavior.

## Consequences

- The owner can trust queued across process restart, and the same body/ID is available for recovery in every input surface.
- The server performs a durable write before acknowledgement and must bound queue count and bytes. SQLite/storage failure becomes a visible refusal with the draft retained.
- A 24-hour tombstone bounds dedupe state; old inputs remain held until owner action rather than being silently discarded.
- This is at-most-once input admission and transcript insertion, not an exactly-once guarantee for model/tool execution. A durable transcript line or interrupted running turn must be reconciled by ADR-0005; it must not be blindly submitted as a new turn.
- Wire DTOs, OpenAPI, and UI visuals are deliberately not specified here. BL-32 global instructions-in-system-prompt is a separate item.

## References

- ADR-0005, docs/adr/0005-resuming-interrupted-turns.md: interrupted-turn eligibility and recovery.
- Current acceptance evidence: application/conversation/queue.go, application/conversation/steer.go, application/job/steer.go, application/job/turn.go, web/lib/chat.js, and infrastructure/repository/conversation/pending.go.


## Amendment — 2026-12-08

A turn that ends failed, or that the owner stopped, holds the room's waiting inputs with reason `failed`, so a queued message never fires into a room the owner is still looking at. An owner send releases `failed` holds in sequence, then queues behind them; `aged` holds still wait for an explicit resume or cancel. A new input never overtakes an older waiting or held one. The browser no longer keeps a queue of its own: it submits queued input with `POST /api/conversations/{id}/inputs` and renders the server's list.

## Amendment — 2026-12-19 — Failure before dispatch

A queued send that fails before its claim — a provider or model that no longer resolves, a contact grant refused, or a storage error while the room is read — holds its acceptance with reason `failed`, as a turn that ended failed does. A cancellation before claim (restart, caller gone, or stop) keeps it waiting for the boot or idle drain (ADR-0005). The queue never retries a held record on its own; an owner send or an explicit resume does.

## Amendment — 2026-12-27 — A sender no longer admitted

One failure before the claim does not hold: when a queued chat message's sender is no longer admitted (turned Off, blocked, or removed, or their group is; ADR-0015 §1), the acceptance moves to `recalled` and the next one runs. A hold would let a person the owner just turned off block the room, the owner's own web messages included, and the owner has nothing to decide: turning the person back on does not bring the message back. Every other refusal, a contact grant that no longer covers the room included, still holds.
